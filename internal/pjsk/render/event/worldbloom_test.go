package event

import (
	"strings"
	"testing"
	"time"

	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/testutil"
)

func worldBloomTestCharacter(id int) *int { return &id }

func TestDefaultChapterSelection(t *testing.T) {
	now := time.Now().UnixMilli()
	testutil.Require(t, DefaultChapter(nil, nil, now) == nil, "nil input resolved")
	testutil.Require(t, DefaultChapter(nil, []*masterdata.WorldBloom{{}}, now) == nil, "nil event resolved")

	one := &masterdata.WorldBloom{GameCharacterID: worldBloomTestCharacter(1)}
	testutil.Require(t, DefaultChapter(&masterdata.Event{}, []*masterdata.WorldBloom{one}, now) == one, "single chapter not selected")

	first := &masterdata.WorldBloom{GameCharacterID: worldBloomTestCharacter(1), ChapterStartAt: now + 1_000, AggregateAt: now + 2_000}
	last := &masterdata.WorldBloom{GameCharacterID: worldBloomTestCharacter(2), ChapterStartAt: now + 3_000, AggregateAt: now + 4_000}
	futureEvent := &masterdata.Event{StartAt: now + 500, AggregateAt: now + 10_000}
	testutil.Require(t, DefaultChapter(futureEvent, []*masterdata.WorldBloom{last, nil, first}, now) == first, "future event should pick the first chapter")

	finishedEvent := &masterdata.Event{StartAt: now - 10_000, AggregateAt: now - 500}
	testutil.Require(t, DefaultChapter(finishedEvent, []*masterdata.WorldBloom{first, nil, last}, now) == last, "finished event should pick the last chapter")

	current := &masterdata.WorldBloom{GameCharacterID: worldBloomTestCharacter(3), ChapterStartAt: now - 500, AggregateAt: now + 500}
	currentEvent := &masterdata.Event{StartAt: now - 1_000, AggregateAt: now + 10_000}
	testutil.Require(t, DefaultChapter(currentEvent, []*masterdata.WorldBloom{first, nil, current}, now) == current, "running event should pick the running chapter")
	gap := &masterdata.WorldBloom{ChapterStartAt: now - 5_000, AggregateAt: now - 3_000}
	testutil.Require(t, DefaultChapter(currentEvent, []*masterdata.WorldBloom{first, gap}, now) == nil, "no running chapter should resolve nil")
}

func TestWorldBloomChapterLookups(t *testing.T) {
	now := time.Now().UnixMilli()
	started := &masterdata.WorldBloom{ChapterNo: 1, ChapterStartAt: now - 2_000, GameCharacterID: worldBloomTestCharacter(21)}
	latest := &masterdata.WorldBloom{ChapterNo: 2, ChapterStartAt: now - 1_000, GameCharacterID: worldBloomTestCharacter(22), ChapterType: " Finale "}
	future := &masterdata.WorldBloom{ChapterNo: 3, ChapterStartAt: now + 1_000}
	chapters := []*masterdata.WorldBloom{nil, started, latest, future}

	testutil.Require(t, LatestStartedChapter(chapters, now) == latest, "latest started chapter mismatch")
	testutil.Require(t, LatestStartedChapter([]*masterdata.WorldBloom{future}, now) == nil, "future chapter counted as started")
	testutil.Require(t, FindChapterByNo(chapters, 1) == started && FindChapterByNo(chapters, 9) == nil, "chapter by number mismatch")
	testutil.Require(t, FindChapterByCharacter(chapters, 22) == latest && FindChapterByCharacter(chapters, 0) == nil, "chapter by character mismatch")
	testutil.Require(t, HasChapterCharacter(chapters, 21) && !HasChapterCharacter(chapters, 5), "chapter character membership mismatch")
	testutil.Require(t, ChapterCharacterID(nil) == 0 && ChapterCharacterID(future) == 0 && ChapterCharacterID(started) == 21, "chapter character ID mismatch")
	testutil.Require(t, HasFinaleChapter(chapters) && !HasFinaleChapter([]*masterdata.WorldBloom{started, nil}), "finale classification mismatch")
	testutil.Require(t, IsWorldBloom(&masterdata.Event{EventType: "World_Bloom"}) && !IsWorldBloom(nil) && !IsWorldBloom(&masterdata.Event{EventType: "marathon"}), "world bloom event classification mismatch")
}

func TestParseChapterNoAndLabel(t *testing.T) {
	for query, want := range map[string]int{"wl2": 2, " WL 3 ": 3} {
		got, ok := ParseChapterNo(query)
		testutil.Check(t, ok && got == want, "ParseChapterNo(%q) = %d, %v", query, got, ok)
	}
	for _, query := range []string{"", "wl", "wl0", "wlx", "miku"} {
		_, ok := ParseChapterNo(query)
		testutil.Check(t, !ok, "ParseChapterNo(%q) accepted", query)
	}
	label := Label(" JP ", 170).String()
	testutil.Require(t, strings.Contains(label, "170"), "event label = %q", label)
}
