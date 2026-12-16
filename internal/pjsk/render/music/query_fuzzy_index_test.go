package music

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode"

	"golang.org/x/text/width"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/releasecheck"
	"haruki-cloud/internal/testutil"
)

// fuzzyIndexSource counts the list and per-music title reads a fuzzy query
// makes, and serves a shared localized title index when indexed is set.
type fuzzyIndexSource struct {
	*lookupTestSource
	titles      map[int][]string
	indexed     bool
	listCalls   int
	titleCalls  int
	indexCalled int
}

func (s *fuzzyIndexSource) GetMusics() []*masterdata.Music {
	s.listCalls++
	return s.lookupTestSource.GetMusics()
}

func (s *fuzzyIndexSource) GetMusicLocalizedTitles(musicID int) ([]string, error) {
	s.titleCalls++
	return append([]string(nil), s.titles[musicID]...), nil
}

func (s *fuzzyIndexSource) GetMusicLocalizedTitleIndex() (map[int][]string, bool) {
	s.indexCalled++
	return s.titles, s.indexed
}

func newFuzzyIndexSource(count int, indexed bool) *fuzzyIndexSource {
	source := &fuzzyIndexSource{
		lookupTestSource: &lookupTestSource{
			region:       renderregion.JP,
			musics:       make(map[int]*masterdata.Music, count),
			difficulties: make(map[int][]*masterdata.MusicDifficulty),
		},
		titles:  make(map[int][]string, count),
		indexed: indexed,
	}
	for id := 1; id <= count; id++ {
		source.musics[id] = &masterdata.Music{ID: id, Title: fmt.Sprintf("Song Number %04d", id), Pronunciation: fmt.Sprintf("そんぐ%04d", id), PublishedAt: 1}
		source.titles[id] = []string{fmt.Sprintf("Localized Melody %04d", id), fmt.Sprintf("本地化歌曲%04d", id)}
	}
	return source
}

func TestFuzzyMusicQueryUsesSharedTitleIndex(t *testing.T) {
	indexed := newFuzzyIndexSource(50, true)
	got, err := resolveFuzzyMusicQuery(indexed, "Localized Melody 0042", false)
	testutil.Require(t, err == nil && got != nil && got.ID == 42, "indexed fuzzy match = %+v, %v", got, err)
	testutil.Require(t, indexed.titleCalls == 0, "indexed query asked per music %d times", indexed.titleCalls)
	testutil.Require(t, indexed.listCalls == 1 && indexed.indexCalled == 1, "list=%d index=%d, want 1 each", indexed.listCalls, indexed.indexCalled)

	perMusic := newFuzzyIndexSource(50, false)
	got, err = resolveFuzzyMusicQuery(perMusic, "Localized Melody 0042", false)
	testutil.Require(t, err == nil && got != nil && got.ID == 42, "per-music fuzzy match = %+v, %v", got, err)
	testutil.Require(t, perMusic.titleCalls == 50, "unindexed query asked per music %d times, want 50", perMusic.titleCalls)
}

func TestFuzzyMusicQueryReadsTheListOnceWhenNothingIsVisible(t *testing.T) {
	source := newFuzzyIndexSource(3, true)
	future := time.Now().Add(time.Hour).UnixMilli()
	source.musics[2].PublishedAt = future
	source.titles[2] = []string{"Unreleased Overture"}

	_, err := resolveFuzzyMusicQuery(source, "Unreleased Overture", false)
	var unreleased *releasecheck.UnreleasedError
	testutil.Require(t, errors.As(err, &unreleased), "unreleased match error = %T %v", err, err)
	testutil.Require(t, source.listCalls == 1, "unreleased probe re-read the list: %d reads", source.listCalls)

	_, err = resolveFuzzyMusicQuery(source, "nothing like it", false)
	testutil.Require(t, testutil.MessageID(err) == "music.not_found", "missing error = %v", err)
	testutil.Require(t, source.listCalls == 2, "list reads = %d, want one per query", source.listCalls)
}

func BenchmarkFuzzyMusicQuery(b *testing.B) {
	for _, indexed := range []bool{false, true} {
		b.Run(fmt.Sprintf("indexed=%v", indexed), func(b *testing.B) {
			source := newFuzzyIndexSource(600, indexed)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := resolveFuzzyMusicQuery(source, "Localized Melody 0420", false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// referenceNormalizeMusicFuzzyText is the string-transformer form the
// rune-wise normalization replaced.
func referenceNormalizeMusicFuzzyText(value string, hanOnly bool) string {
	var builder strings.Builder
	for _, r := range normalizeMusicFuzzyWidth(strings.ToLower(strings.TrimSpace(value))) {
		if hanOnly {
			if !unicode.Is(unicode.Han, r) {
				continue
			}
		} else if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		builder.WriteRune(normalizeMusicFuzzyVariantRune(r))
	}
	return builder.String()
}

func TestRuneWiseWidthFoldMatchesTransformer(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		want := width.Fold.String(string(r))
		if got := string(foldMusicFuzzyWidthRune(r)); got != want {
			t.Fatalf("fold(%U) = %q, want %q", r, got, want)
		}
	}
	samples := []string{
		"", "  ", "　Ａｂｃ１２３！　", "ｶﾞｷﾞｸﾞ ﾊﾟﾋﾟ", "ﾡﾢﾣ", "￠￡￥", "達戀體 驗華離",
		"Hello, World!", "  セカイ  ", "ＴＥＬＬ ＹＯＵＲ ＷＯＲＬＤ", "\xff\xfeinvalid", "Ǆǅǆ İı ẞß",
		"初音ミク　の　消失", "ﾎﾟｯﾋﾟﾝｸﾞ", "＃１ｓｏｎｇ♪",
	}
	for _, sample := range samples {
		if got, want := normalizeMusicFuzzyText(sample), referenceNormalizeMusicFuzzyText(sample, false); got != want {
			t.Errorf("normalize(%q) = %q, want %q", sample, got, want)
		}
		if got, want := normalizeMusicFuzzyHanText(sample), referenceNormalizeMusicFuzzyText(sample, true); got != want {
			t.Errorf("normalizeHan(%q) = %q, want %q", sample, got, want)
		}
	}
}
