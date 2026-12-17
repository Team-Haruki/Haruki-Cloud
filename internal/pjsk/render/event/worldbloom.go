package event

import (
	"strconv"
	"strings"

	"haruki-cloud/internal/i18n"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

// WorldBloomEventType is the event type of World Link events.
const WorldBloomEventType = "world_bloom"

// IsWorldBloom reports whether the event is a World Link event.
func IsWorldBloom(eventInfo *masterdata.Event) bool {
	return eventInfo != nil && strings.EqualFold(eventInfo.EventType, WorldBloomEventType)
}

// Label names an event in replies, e.g. "JP event #170".
func Label(region string, eventID int) i18n.Message {
	return i18n.M("common.event_label", i18n.Data{"Region": i18n.RegionLabel(strings.ToLower(strings.TrimSpace(region))), "UserID": i18n.UserNumber(eventID)})
}

// ChapterCharacterID is the chapter's character, or 0 when it has none.
func ChapterCharacterID(chapter *masterdata.WorldBloom) int {
	if chapter == nil || chapter.GameCharacterID == nil || *chapter.GameCharacterID <= 0 {
		return 0
	}
	return *chapter.GameCharacterID
}

// IsFinaleChapter reports whether the chapter is a World Link finale.
func IsFinaleChapter(chapter *masterdata.WorldBloom) bool {
	return chapter != nil && strings.EqualFold(strings.TrimSpace(chapter.ChapterType), "finale")
}

// HasFinaleChapter reports whether any chapter is a World Link finale.
func HasFinaleChapter(chapters []*masterdata.WorldBloom) bool {
	for _, chapter := range chapters {
		if IsFinaleChapter(chapter) {
			return true
		}
	}
	return false
}

// LatestStartedChapter is the chapter that started last at or before now,
// or nil when none has started.
func LatestStartedChapter(chapters []*masterdata.WorldBloom, now int64) *masterdata.WorldBloom {
	var selected *masterdata.WorldBloom
	for _, chapter := range chapters {
		if chapter == nil || chapter.ChapterStartAt > now {
			continue
		}
		if selected == nil || chapter.ChapterStartAt > selected.ChapterStartAt {
			selected = chapter
		}
	}
	return selected
}

// FindChapterByNo returns the chapter with the given number.
func FindChapterByNo(chapters []*masterdata.WorldBloom, chapterNo int) *masterdata.WorldBloom {
	for _, chapter := range chapters {
		if chapter != nil && chapter.ChapterNo == chapterNo {
			return chapter
		}
	}
	return nil
}

// FindChapterByCharacter returns the chapter of the given character.
func FindChapterByCharacter(chapters []*masterdata.WorldBloom, characterID int) *masterdata.WorldBloom {
	for _, chapter := range chapters {
		if id := ChapterCharacterID(chapter); id > 0 && id == characterID {
			return chapter
		}
	}
	return nil
}

// HasChapterCharacter reports whether a chapter belongs to the character.
func HasChapterCharacter(chapters []*masterdata.WorldBloom, characterID int) bool {
	return FindChapterByCharacter(chapters, characterID) != nil
}

// ParseChapterNo parses a "wl<N>" chapter selector; N must be positive.
func ParseChapterNo(query string) (int, bool) {
	query = strings.ToLower(strings.TrimSpace(query))
	if !strings.HasPrefix(query, "wl") || len(query) <= 2 {
		return 0, false
	}
	chapterNo, err := strconv.Atoi(strings.TrimSpace(query[2:]))
	if err != nil || chapterNo <= 0 {
		return 0, false
	}
	return chapterNo, true
}

// DefaultChapter picks the chapter a World Link query means when it names
// none: the only chapter, else the latest chapter once the event has ended,
// the earliest before it starts, and otherwise the chapter running now.
func DefaultChapter(eventInfo *masterdata.Event, chapters []*masterdata.WorldBloom, now int64) *masterdata.WorldBloom {
	if len(chapters) == 0 || eventInfo == nil {
		return nil
	}
	if len(chapters) == 1 {
		return chapters[0]
	}
	if now > eventInfo.AggregateAt {
		return latestChapter(chapters)
	}
	if now < eventInfo.StartAt {
		return earliestChapter(chapters)
	}
	return activeChapter(chapters, now)
}

func latestChapter(chapters []*masterdata.WorldBloom) *masterdata.WorldBloom {
	var latest *masterdata.WorldBloom
	for _, chapter := range chapters {
		if chapter != nil && (latest == nil || chapter.ChapterStartAt > latest.ChapterStartAt) {
			latest = chapter
		}
	}
	return latest
}

func earliestChapter(chapters []*masterdata.WorldBloom) *masterdata.WorldBloom {
	var earliest *masterdata.WorldBloom
	for _, chapter := range chapters {
		if chapter != nil && (earliest == nil || chapter.ChapterStartAt < earliest.ChapterStartAt) {
			earliest = chapter
		}
	}
	return earliest
}

func activeChapter(chapters []*masterdata.WorldBloom, now int64) *masterdata.WorldBloom {
	var selected *masterdata.WorldBloom
	for _, chapter := range chapters {
		if chapter == nil {
			continue
		}
		chapterEnd := chapter.AggregateAt + 1000
		if chapter.ChapterStartAt <= now && now <= chapterEnd {
			if selected == nil || chapter.ChapterStartAt > selected.ChapterStartAt {
				selected = chapter
			}
		}
	}
	return selected
}
