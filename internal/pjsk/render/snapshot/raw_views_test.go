package snapshot

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unsafe"

	json "haruki-cloud/internal/jsonutil"
	"haruki-cloud/internal/pjsk/drawing"
)

func TestIndexJSONObjectMatchesRawMessageDecode(t *testing.T) {
	for _, doc := range []string{
		`{}`,
		` { "a" : 1 , "b":[1, 2 ,{"c":null}],"s":"x\"y" } `,
		"{\n\t\"nested\": {\"deep\": [true, false]},\r\n\t\"n\": -1.5e3\n}",
		`{"dup":1,"dup":{"later":true}}`,
		`{"userCards":[1],"café":"v"}`,
	} {
		t.Run(doc, func(t *testing.T) {
			got, err := IndexJSONObject([]byte(doc))
			if err != nil {
				t.Fatalf("IndexJSONObject() error = %v", err)
			}
			var want map[string]json.RawMessage
			if err := json.Unmarshal([]byte(doc), &want); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			if len(got) != len(want) {
				t.Fatalf("index keys = %d, want %d (%v)", len(got), len(want), got)
			}
			for key, value := range want {
				if !bytes.Equal(got[key], bytes.TrimSpace(value)) {
					t.Fatalf("index[%q] = %q, want %q", key, got[key], value)
				}
			}
		})
	}

	if index, err := IndexJSONObject([]byte(" null ")); err != nil || index != nil {
		t.Fatalf("null document = %v, %v", index, err)
	}
	for _, doc := range []string{``, `{`, `[1]`, `"x"`, `{"a":1} {"b":2}`, `{"a":1}x`, `{"a":}`} {
		if index, err := IndexJSONObject([]byte(doc)); err == nil {
			t.Fatalf("IndexJSONObject(%q) = %v, want error", doc, index)
		}
	}
}

func TestIndexJSONObjectAliasesWithoutGrowingIntoSource(t *testing.T) {
	data := []byte(`{"a":[1,2],"b":3}`)
	index, err := IndexJSONObject(data)
	if err != nil {
		t.Fatal(err)
	}
	value := index["a"]
	if unsafe.SliceData(value) != &data[5] {
		t.Fatal("index value does not alias the source document")
	}
	if cap(value) != len(value) {
		t.Fatalf("index value cap = %d, want %d", cap(value), len(value))
	}
	_ = append(value, 'x')
	if string(data) != `{"a":[1,2],"b":3}` {
		t.Fatalf("append on an index value wrote into the source: %s", data)
	}
}

func TestServiceRawViewsAreMemoizedAndShared(t *testing.T) {
	service := &Service{
		rawJSON:     []byte(`{"userCards":[{"cardId":1}],"other":{"k":"v"}}`),
		views:       newRawViews(),
		baseProfile: &drawing.DetailedProfileCardRequest{},
		rawData:     &RawUserData{},
	}
	before := bytes.Clone(service.rawJSON)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			value, err := service.RawValue("other")
			if err != nil || string(value) != `{"k":"v"}` {
				t.Errorf("RawValue() = %q, %v", value, err)
				return
			}
			// The caller owns its copy.
			for i := range value {
				value[i] = 'x'
			}
		})
	}
	wg.Wait()
	if !bytes.Equal(before, service.rawJSON) {
		t.Fatalf("RawValue callers mutated the shared document: %s", service.rawJSON)
	}
	first, _ := service.topLevelValues()
	second, _ := service.topLevelValues()
	if reflect.ValueOf(first).UnsafePointer() != reflect.ValueOf(second).UnsafePointer() {
		t.Fatal("top-level index was rebuilt instead of memoized")
	}

	// Request-local copies share the memo instead of rebuilding it.
	copied := *service
	if copied.views != service.views {
		t.Fatal("service copy does not share its raw views")
	}

	view, err := service.RawBytesView()
	if err != nil || unsafe.SliceData(view) != unsafe.SliceData(service.rawJSON) {
		t.Fatalf("RawBytesView() copied the document: %v", err)
	}
	owned, err := service.RawBytes()
	if err != nil || unsafe.SliceData(owned) == unsafe.SliceData(service.rawJSON) || !bytes.Equal(owned, view) {
		t.Fatalf("RawBytes() did not return an owned copy: %v", err)
	}
}

func TestServiceRawValueWithoutMemoReportsDecodeErrors(t *testing.T) {
	service := &Service{rawJSON: []byte(`{"a":1`), views: newRawViews()}
	for range 2 {
		if _, err := service.RawValue("a"); err == nil || !strings.Contains(err.Error(), "decode raw user snapshot") {
			t.Fatalf("RawValue() error = %v", err)
		}
	}
}

type viewlessSnapshot struct {
	Snapshot
	data []byte
}

func (s viewlessSnapshot) RawBytes() ([]byte, error) { return bytes.Clone(s.data), nil }

func TestRawBytesViewFallsBackToRawBytes(t *testing.T) {
	if _, err := RawBytesView(nil); err == nil {
		t.Fatal("nil snapshot view unexpectedly succeeded")
	}
	var nilService *Service
	if _, err := nilService.RawBytesView(); err == nil {
		t.Fatal("nil service view unexpectedly succeeded")
	}
	if _, err := (&Service{}).RawBytesView(); err == nil {
		t.Fatal("empty service view unexpectedly succeeded")
	}
	fallback := viewlessSnapshot{data: []byte(`{"a":1}`)}
	got, err := RawBytesView(fallback)
	if err != nil || string(got) != `{"a":1}` {
		t.Fatalf("fallback view = %q, %v", got, err)
	}
	service := &Service{rawJSON: []byte(`{"b":2}`)}
	got, err = RawBytesView(service)
	if err != nil || unsafe.SliceData(got) != unsafe.SliceData(service.rawJSON) {
		t.Fatalf("service view = %q, %v", got, err)
	}
}

// fillReferences sets every slice, pointer and scalar reachable from v to a
// non-zero value so a deep copy has storage to (not) share.
func fillReferences(v reflect.Value, seed *int) {
	*seed++
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fillReferences(v.Field(i), seed)
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			v.SetBytes([]byte(`[1]`))
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range v.Len() {
			fillReferences(v.Index(i), seed)
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillReferences(v.Elem(), seed)
	case reflect.String:
		v.SetString(fmt.Sprintf("s%d", *seed))
	case reflect.Int, reflect.Int64, reflect.Int32:
		v.SetInt(int64(*seed))
	case reflect.Bool:
		v.SetBool(true)
	}
}

// assertNoSharedStorage fails if any non-empty slice or pointer reachable
// from got aliases the corresponding one in want.
func assertNoSharedStorage(t *testing.T, path string, got, want reflect.Value) {
	t.Helper()
	switch got.Kind() {
	case reflect.Struct:
		for i := range got.NumField() {
			if got.Type().Field(i).IsExported() {
				assertNoSharedStorage(t, path+"."+got.Type().Field(i).Name, got.Field(i), want.Field(i))
			}
		}
	case reflect.Slice:
		if got.Len() > 0 && got.UnsafePointer() == want.UnsafePointer() {
			t.Fatalf("%s shares slice storage", path)
		}
		for i := range got.Len() {
			assertNoSharedStorage(t, fmt.Sprintf("%s[%d]", path, i), got.Index(i), want.Index(i))
		}
	case reflect.Pointer:
		if !got.IsNil() {
			if got.UnsafePointer() == want.UnsafePointer() {
				t.Fatalf("%s shares pointer storage", path)
			}
			assertNoSharedStorage(t, path, got.Elem(), want.Elem())
		}
	}
}

func TestCloneRawUserDataSharesNoStorage(t *testing.T) {
	original := &RawUserData{}
	seed := 0
	fillReferences(reflect.ValueOf(original).Elem(), &seed)
	reference, err := cloneRawUserDataJSON(original)
	if err != nil {
		t.Fatal(err)
	}

	cloned, err := CloneRawUserData(original)
	if err != nil {
		t.Fatalf("CloneRawUserData() error = %v", err)
	}
	if !reflect.DeepEqual(cloned, original) {
		t.Fatal("clone differs from the original")
	}
	assertNoSharedStorage(t, "RawUserData", reflect.ValueOf(cloned).Elem(), reflect.ValueOf(original).Elem())

	cloned.UserCards[0].Episodes[0].CardEpisodeID = -1
	cloned.UserAreas[0].AreaItems = append(cloned.UserAreas[0].AreaItems, RawUserAreaItem{AreaItemID: -1})
	*cloned.UserProfileHonors[0].HonorWordID = -1
	cloned.UserMusics[0].UserMusicDifficultyStatuses[0].UserMusicResults[0].PlayResult = "mutated"
	cloned.UserFrames[0].PartsLayout[0].GameCharacterID = -1
	cloned.CompactUserMusicResults[0] = 'x'
	if !reflect.DeepEqual(reference, original) {
		t.Fatal("mutating the clone changed the original")
	}

	empty := &RawUserData{UserCards: []RawUserCard{}}
	if cloned, err := CloneRawUserData(empty); err != nil || cloned.UserCards == nil || cloned.UserDecks != nil {
		t.Fatalf("clone did not preserve nil versus empty: %#v, %v", cloned, err)
	}
}

func TestDeepCopyIntoRejectsUncopyableStorage(t *testing.T) {
	type hidden struct{ items []int }
	value := hidden{items: []int{1}}
	if err := deepCopyInto(reflect.ValueOf(&value).Elem()); err == nil {
		t.Fatal("unexported reference field unexpectedly copied")
	}
	channel := make(chan int)
	if err := deepCopyInto(reflect.ValueOf(&channel).Elem()); err == nil {
		t.Fatal("channel unexpectedly copied")
	}

	type nested struct {
		Map   map[string][]int
		Any   any
		Array [2][]int
	}
	source := nested{Map: map[string][]int{"a": {1}}, Any: []int{2}, Array: [2][]int{{3}, nil}}
	copied := source
	if err := deepCopyInto(reflect.ValueOf(&copied).Elem()); err != nil {
		t.Fatalf("deepCopyInto() error = %v", err)
	}
	copied.Map["a"][0] = -1
	copied.Any.([]int)[0] = -1
	copied.Array[0][0] = -1
	if source.Map["a"][0] != 1 || source.Any.([]int)[0] != 2 || source.Array[0][0] != 3 || copied.Array[1] != nil {
		t.Fatalf("deep copy shared storage: %#v", source)
	}
}

func BenchmarkCloneRawUserData(b *testing.B) {
	raw := &RawUserData{UserCards: make([]RawUserCard, 1500), UserMusics: make([]RawUserMusic, 600)}
	for i := range raw.UserCards {
		raw.UserCards[i] = RawUserCard{CardID: i + 1, Level: 50, SpecialTrainingStatus: "done", Episodes: []RawUserCardEpisode{{CardEpisodeID: i}, {CardEpisodeID: i + 1}}}
	}
	for i := range raw.UserMusics {
		raw.UserMusics[i] = RawUserMusic{MusicID: i + 1, UserMusicDifficultyStatuses: []RawUserMusicDifficultyStatus{{MusicDifficulty: "master", UserMusicResults: []RawMusicResult{{PlayResult: "full_combo"}}}}}
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := CloneRawUserData(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkServiceRawValue(b *testing.B) {
	var doc strings.Builder
	doc.WriteString(`{"userMusicAchievements":[{"musicId":1}],"userCards":[`)
	for i := range 3000 {
		if i > 0 {
			doc.WriteByte(',')
		}
		fmt.Fprintf(&doc, `{"cardId":%d,"level":50}`, i)
	}
	doc.WriteString(`]}`)
	service := &Service{rawJSON: []byte(doc.String()), views: newRawViews()}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := service.RawValue("userMusicAchievements"); err != nil {
			b.Fatal(err)
		}
	}
}

// RawTopLevelView shares the memoized index of a built Service, indexes any
// other snapshot from its raw bytes, and reports missing data.
func TestRawTopLevelViewSharesTheMemoizedIndex(t *testing.T) {
	service := &Service{rawJSON: []byte(`{"a":[1],"b":2}`), views: newRawViews()}
	first, err := RawTopLevelView(service)
	if err != nil || string(first["a"]) != "[1]" || string(first["b"]) != "2" {
		t.Fatalf("RawTopLevelView() = %v, %v", first, err)
	}
	second, err := service.RawTopLevelView()
	if err != nil || reflect.ValueOf(first).Pointer() != reflect.ValueOf(second).Pointer() {
		t.Fatal("RawTopLevelView rebuilt the memoized index")
	}
	if _, err := RawTopLevelView(nil); err == nil {
		t.Fatal("nil snapshot accepted")
	}
	if _, err := (&Service{}).RawTopLevelView(); err == nil {
		t.Fatal("empty snapshot accepted")
	}
	wrapped := struct{ Snapshot }{service}
	index, err := RawTopLevelView(wrapped)
	if err != nil || string(index["b"]) != "2" {
		t.Fatalf("fallback index = %v, %v", index, err)
	}
}
