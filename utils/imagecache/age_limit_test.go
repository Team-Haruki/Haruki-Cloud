package imagecache

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/storage"
	"haruki-cloud/internal/storage/storagetest"
	"haruki-cloud/internal/testutil"
)

func TestAgeLimitNeedsLocksAndObjects(t *testing.T) {
	locked := &PGStore{}
	locked.lifecycle.Store(true)
	for name, build := range map[string]func() (*AgeLimit, error){
		"no index":   func() (*AgeLimit, error) { return NewAgeLimit("test", nil, storagetest.NewMemory(), nil) },
		"no objects": func() (*AgeLimit, error) { return NewAgeLimit("test", locked, storage.Disabled(), nil) },
		"no locks":   func() (*AgeLimit, error) { return NewAgeLimit("test", &PGStore{}, storagetest.NewMemory(), nil) },
	} {
		if limit, err := build(); err == nil || limit != nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if limit, err := NewAgeLimit("test", locked, storagetest.NewMemory(), nil); err != nil || limit == nil {
		t.Errorf("complete: %v", err)
	}
	var none *AgeLimit
	none.Start(t.Context())
	if _, err := none.RunOnce(t.Context()); err != nil {
		t.Errorf("nil: %v", err)
	}
}

func TestAgeLimitLeavesTimeBeforeThePromise(t *testing.T) {
	// The last cycle before the promise must still have two failed ones behind it.
	if spare := AgeLimitPromise - ageLimitMaxAge - 3*ageLimitInterval - ageLimitTimeout; spare <= 0 {
		t.Fatalf("no time left for failed cycles: %v", spare)
	}
}

// ageLimitFixture is a bucket with a used picture of each kind, seen from a
// moment when they are age old.
func ageLimitFixture(t *testing.T, age time.Duration) (*AgeLimit, *PGStore, *storagetest.Memory, *Client) {
	t.Helper()
	store := lifecyclePG(t)
	memory := storagetest.NewMemory()
	client := lifecycleClient(t, store, memory)
	limit, err := NewAgeLimit("test", store, memory, nil)
	if err != nil {
		t.Fatal(err)
	}
	limit.now = func() time.Time { return time.Now().Add(age) }
	return limit, store, memory, client
}

func addUsedPicture(t *testing.T, store *PGStore, client *Client, data string) ImageEntry {
	t.Helper()
	if _, err := client.StoreAndGetURL(t.Context(), []byte(data), "pjsk"); err != nil {
		t.Fatal(err)
	}
	hash := contentName([]byte(data), "")
	// Used just now and never expiring: GC would keep it forever.
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO render_cache_index (request_key, content_hash, api_path, user_id, last_used_at)
		VALUES ($1, $2, 'api/pjsk/card/list', '1234', NOW() + INTERVAL '10 days')`, "key-"+data, hash); err != nil {
		t.Fatal(err)
	}
	entry, found, err := store.Lookup(t.Context(), hash)
	if err != nil || !found {
		t.Fatalf("lookup: %v, %v", found, err)
	}
	return entry
}

func TestAgeLimitPGDeletesUsedPicturesAndUnindexedObjects(t *testing.T) {
	limit, store, memory, client := ageLimitFixture(t, ageLimitMaxAge+time.Minute)
	addUsedPicture(t, store, client, "used")
	unindexed := strings.Repeat("ab", 32) + "-NONCE.png"
	memory.Seed(map[string][]byte{"pjsk/" + unindexed: []byte("x")})

	report, err := limit.RunOnce(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if report.DeletedObjects != 2 || report.Oldest != 0 {
		t.Fatalf("report = %+v", report)
	}
	for _, table := range []string{"image_cache_entries", "render_cache_index", "image_cache_object_deletions"} {
		if n := lifecycleCount(t, store, table); n != 0 {
			t.Errorf("%s still has %d rows", table, n)
		}
	}
	if report, err = limit.RunOnce(t.Context()); err != nil || report.Objects != 0 {
		t.Fatalf("bucket is not empty: %+v, %v", report, err)
	}
}

func TestAgeLimitPGKeepsYoungPicturesAndForeignObjects(t *testing.T) {
	limit, store, memory, client := ageLimitFixture(t, ageLimitMaxAge-time.Minute)
	entry := addUsedPicture(t, store, client, "young")
	if report, err := limit.RunOnce(t.Context()); err != nil || report.DeletedObjects != 0 || report.DeletedRows != 0 || report.Oldest < ageLimitMaxAge-2*time.Minute {
		t.Fatalf("young: %+v, %v", report, err)
	}
	if _, err := memory.Stat(t.Context(), storage.Key(entry.CDNPath)); err != nil {
		t.Fatal(err)
	}

	// A file that is not a picture is reported, never deleted.
	memory.Seed(map[string][]byte{"backup/database.sql": []byte("x"), "card/1.png": []byte("x")})
	limit.now = func() time.Time { return time.Now().Add(AgeLimitPromise + time.Hour) }
	report, err := limit.RunOnce(t.Context())
	if err != nil || report.Unknown != 2 || report.Oldest < AgeLimitPromise {
		t.Fatalf("foreign: %+v, %v", report, err)
	}
	if _, err := memory.Stat(t.Context(), "backup/database.sql"); err != nil {
		t.Fatal("a file that is not a picture was deleted")
	}
}

func TestAgeLimitPGFailedDeleteIsFoundAgain(t *testing.T) {
	limit, store, memory, client := ageLimitFixture(t, ageLimitMaxAge+time.Minute)
	stuck := addUsedPicture(t, store, client, "stuck")
	addUsedPicture(t, store, client, "fine")
	broken := errors.New("store is down")
	memory.FailDelete = func(key storage.Key) error {
		if string(key) == stuck.CDNPath {
			return broken
		}
		return nil
	}
	report, err := limit.RunOnce(t.Context())
	testutil.Require(t, errors.Is(err, broken) && report.DeletedObjects == 1 && report.Oldest > ageLimitMaxAge, "report = %+v, %v", report, err)
	// Nobody is given the address any more, and the object is found without its row.
	if _, found, _ := store.Lookup(t.Context(), stuck.Hash); found {
		t.Fatal("the row of a picture past the limit is still served")
	}
	memory.FailDelete = nil
	if report, err = limit.RunOnce(t.Context()); err != nil || report.DeletedObjects != 1 {
		t.Fatalf("second cycle: %+v, %v", report, err)
	}
}

func TestAgeLimitPGDropsRowsWithoutObjects(t *testing.T) {
	limit, store, memory, client := ageLimitFixture(t, ageLimitMaxAge+time.Minute)
	entry := addUsedPicture(t, store, client, "gone")
	if err := memory.Delete(t.Context(), storage.Key(entry.CDNPath)); err != nil {
		t.Fatal(err)
	}
	if report, err := limit.RunOnce(t.Context()); err != nil || report.DeletedRows == 0 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if n := lifecycleCount(t, store, "render_cache_index") + lifecycleCount(t, store, "image_cache_entries"); n != 0 {
		t.Fatalf("%d rows are left", n)
	}
}

func TestAgeLimitPGPictureDrawnAgainGetsANewObject(t *testing.T) {
	limit, store, memory, client := ageLimitFixture(t, ageLimitMaxAge+time.Minute)
	old := addUsedPicture(t, store, client, "again")
	memory.FailDelete = func(storage.Key) error {
		// Drawn again after the rows went and before the object does.
		_, err := client.StoreAndGetURL(context.WithoutCancel(t.Context()), []byte("again"), "pjsk")
		return err
	}
	// Only the objects: to the clock of the test the new row is old as well.
	now := limit.now()
	if err := limit.deleteObjects(t.Context(), now, now.Add(-ageLimitMaxAge), &AgeLimitReport{}); err != nil {
		t.Fatal(err)
	}
	fresh, found, err := store.Lookup(t.Context(), old.Hash)
	if err != nil || !found || fresh.CDNPath == old.CDNPath {
		t.Fatalf("entry = %+v, %v, %v", fresh, found, err)
	}
	if _, err := memory.Stat(t.Context(), storage.Key(fresh.CDNPath)); err != nil {
		t.Fatalf("the new picture was deleted: %v", err)
	}
}
