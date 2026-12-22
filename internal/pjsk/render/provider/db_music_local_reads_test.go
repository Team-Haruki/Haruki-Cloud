package provider

import (
	"context"
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/testutil"
)

func TestDBMusicLocalHitsDoNotWriteThroughTheDatabaseCaches(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeTestFile(t, root, "musics.json", `[{"id":1,"title":"a","publishedAt":1},{"id":2,"title":"b","publishedAt":2}]`)
	writeTestFile(t, root, "musicDifficulties.json", `[{"id":10,"musicId":1,"musicDifficulty":"master","playLevel":30,"isPlus":true}]`)
	writeTestFile(t, root, "outsideCharacters.json", `[{"id":3,"name":"Outside"}]`)

	p := &dbMusicProvider{region: renderregion.JP, local: &localMusicProvider{store: newLocalStore(root)}}
	all := p.GetAll(ctx)
	testutil.Require(t, len(all) == 2, "local list = %d", len(all))
	got, err := p.GetByID(ctx, 1)
	testutil.Require(t, err == nil && got.Title == "a", "local music = %+v, %v", got, err)
	diffs, err := p.GetDifficulties(ctx, 1)
	testutil.Require(t, err == nil && len(diffs) == 1 && diffs[0].PlayLevel == 30 && diffs[0].IsPlus, "local difficulties = %+v, %v", diffs, err)
	name, err := p.GetOutsideCharacterByID(ctx, 3)
	testutil.Require(t, err == nil && name == "Outside", "local outside character = %q, %v", name, err)

	// Every answer came from the local provider; none took the write lock
	// to copy it into the database-path caches.
	p.mu.RLock()
	defer p.mu.RUnlock()
	testutil.Require(t, p.musicList == nil && len(p.musicByID) == 0 && len(p.difficultiesByID) == 0 && len(p.outsideByID) == 0,
		"local hits were written through: list=%d byID=%d diffs=%d outside=%d",
		len(p.musicList), len(p.musicByID), len(p.difficultiesByID), len(p.outsideByID))

	// Callers own what GetAll returns.
	all[0].Title = "mutated"
	again := p.GetAll(ctx)
	testutil.Require(t, again[0].Title == "a", "GetAll returned shared models: %+v", again[0])
}

func TestDBMusicLocalizedTitleIndexIsOfferedOnlyWithoutLocalMasterdata(t *testing.T) {
	ctx := context.Background()
	provider := openProviderBehaviorDB(t, "music_title_index_offer")
	for _, region := range []string{"jp", "tw"} {
		title := "Song"
		if region == "tw" {
			title = "歌曲"
		}
		_, err := provider.client.Music.Create().SetGameID(1).SetTitle(title).SetPronunciation("song").SetServerRegion(region).Save(ctx)
		testutil.Require(t, err == nil, "create music: %v", err)
	}

	indexer, ok := provider.Musics().(MusicLocalizedTitleIndexer)
	testutil.Require(t, ok, "database music provider must offer the title index")
	index, ok := indexer.LocalizedTitleIndex(ctx)
	testutil.Require(t, ok, "database-only provider must serve the index")
	perMusic, err := provider.musics.GetLocalizedTitles(ctx, 1)
	testutil.Require(t, err == nil, "per-music titles: %v", err)
	testutil.Require(t, len(index[1]) == len(perMusic) && len(perMusic) == 2, "index %v != per-music %v", index[1], perMusic)
	for i := range perMusic {
		testutil.Require(t, index[1][i] == perMusic[i], "index %v != per-music %v", index[1], perMusic)
	}

	root := t.TempDir()
	writeTestFile(t, root, "musics.json", `[{"id":1,"title":"Song","publishedAt":1}]`)
	provider.musics.local = &localMusicProvider{store: newLocalStore(root)}
	_, ok = provider.musics.LocalizedTitleIndex(ctx)
	testutil.Require(t, !ok, "with local masterdata the per-music answer differs; the index must not be offered")

	var nilProvider *dbMusicProvider
	_, ok = nilProvider.LocalizedTitleIndex(ctx)
	testutil.Require(t, !ok, "nil provider offered an index")
}
