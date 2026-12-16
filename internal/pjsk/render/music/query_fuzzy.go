package music

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"

	"haruki-cloud/internal/pjsk/notfound"
	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/pjsk/render/releasecheck"
)

type musicFuzzyScore struct {
	matchType int
	distance  int
	lengthGap int
	textLen   int
}

func resolveFuzzyMusicQuery(source DataSource, query string, allowUnreleased bool) (*masterdata.Music, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, notfound.Music("")
	}
	normalizedQuery := normalizeMusicFuzzyText(query)
	if normalizedQuery == "" {
		return nil, notfound.Music(query)
	}

	now := currentMusicVisibilityTime()
	// One list and one title lookup serve both passes below.
	musics := source.GetMusics()
	titles := musicFuzzyTitleLookup(source)
	matches, bestScores := collectFuzzyMusicMatches(musics, titles, normalizedQuery, now, allowUnreleased)
	if len(matches) > 0 {
		return selectUniqueMusicMatch(musicMatchSourceFuzzy, bestFuzzyMusicMatches(matches, bestScores))
	}
	if !allowUnreleased && hasUnreleasedFuzzyMusicMatch(musics, titles, normalizedQuery, now) {
		return nil, releasecheck.New(releasecheck.KindMusic, query, 0)
	}
	return nil, notfound.Music(query)
}

// musicLocalizedTitleIndexSource is implemented by data sources that can
// serve every music's localized titles from one shared, read-only index.
type musicLocalizedTitleIndexSource interface {
	GetMusicLocalizedTitleIndex() (map[int][]string, bool)
}

// musicFuzzyTitleLookup returns the localized titles of a music for fuzzy
// matching. It reads the source's shared index when there is one, so a scan
// of the whole list does not clone every music's titles; the returned
// slices must not be modified.
func musicFuzzyTitleLookup(source DataSource) func(musicID int) []string {
	if indexed, ok := source.(musicLocalizedTitleIndexSource); ok {
		if index, ok := indexed.GetMusicLocalizedTitleIndex(); ok {
			return func(musicID int) []string { return index[musicID] }
		}
	}
	return func(musicID int) []string {
		titles, err := source.GetMusicLocalizedTitles(musicID)
		if err != nil {
			return nil
		}
		return titles
	}
}

func collectFuzzyMusicMatches(musics []*masterdata.Music, titles func(int) []string, normalizedQuery string, now int64, allowUnreleased bool) ([]*masterdata.Music, map[int]musicFuzzyScore) {
	matches := make([]*masterdata.Music, 0)
	bestScores := make(map[int]musicFuzzyScore)
	for _, musicInfo := range musics {
		if !isMusicAccessibleAt(musicInfo, now, allowUnreleased) {
			continue
		}
		score, ok := scoreMusicFuzzyMatch(titles, musicInfo, normalizedQuery)
		if !ok {
			continue
		}
		matches = append(matches, musicInfo)
		bestScores[musicInfo.ID] = score
	}
	return matches, bestScores
}

func hasUnreleasedFuzzyMusicMatch(musics []*masterdata.Music, titles func(int) []string, normalizedQuery string, now int64) bool {
	for _, musicInfo := range musics {
		if musicInfo == nil || isMusicVisibleAt(musicInfo, now) {
			continue
		}
		if _, ok := scoreMusicFuzzyMatch(titles, musicInfo, normalizedQuery); ok {
			return true
		}
	}
	return false
}

func bestFuzzyMusicMatches(matches []*masterdata.Music, bestScores map[int]musicFuzzyScore) []*masterdata.Music {
	if len(matches) == 0 {
		return nil
	}
	best := bestScores[matches[0].ID]
	topMatches := make([]*masterdata.Music, 0, len(matches))
	for _, match := range matches {
		score := bestScores[match.ID]
		compared := compareMusicFuzzyScore(score, best)
		if compared < 0 {
			best = score
			topMatches = topMatches[:0]
		}
		if compared <= 0 {
			topMatches = append(topMatches, match)
		}
	}
	slices.SortFunc(topMatches, func(a, b *masterdata.Music) int { return a.ID - b.ID })
	return topMatches
}

func scoreMusicFuzzyMatch(titles func(int) []string, musicInfo *masterdata.Music, normalizedQuery string) (musicFuzzyScore, bool) {
	if musicInfo == nil {
		return musicFuzzyScore{}, false
	}
	best := musicFuzzyScore{}
	found := false
	consider := func(candidate string) {
		score, ok := scoreMusicFuzzyCandidate(normalizedQuery, candidate)
		if !ok {
			return
		}
		if !found || compareMusicFuzzyScore(score, best) < 0 {
			best = score
			found = true
		}
	}
	consider(musicInfo.Title)
	consider(musicInfo.Pronunciation)
	for _, title := range titles(musicInfo.ID) {
		consider(title)
	}
	return best, found
}

// musicFuzzyCandidates lists the strings fuzzy search matches a music by:
// its title, its pronunciation and its localized titles.
func musicFuzzyCandidates(source DataSource, musicInfo *masterdata.Music) []string {
	if musicInfo == nil {
		return nil
	}
	result := []string{musicInfo.Title, musicInfo.Pronunciation}
	return append(result, musicFuzzyTitleLookup(source)(musicInfo.ID)...)
}

func scoreMusicFuzzyCandidate(normalizedQuery string, candidate string) (musicFuzzyScore, bool) {
	normalizedCandidate := normalizeMusicFuzzyText(candidate)
	if score, ok := scoreNormalizedMusicFuzzyCandidate(normalizedQuery, normalizedCandidate); ok {
		return score, true
	}

	queryHan := normalizeMusicFuzzyHanText(normalizedQuery)
	candidateHan := normalizeMusicFuzzyHanText(candidate)
	if queryHan != "" && candidateHan != "" && (queryHan != normalizedQuery || candidateHan != normalizedCandidate) {
		if score, ok := scoreNormalizedMusicFuzzyCandidate(queryHan, candidateHan); ok {
			score.matchType += 1
			if score.matchType >= 2 {
				score.matchType++
			}
			return score, true
		}
	}
	return musicFuzzyScore{}, false
}

func scoreNormalizedMusicFuzzyCandidate(normalizedQuery string, normalizedCandidate string) (musicFuzzyScore, bool) {
	if normalizedCandidate == "" || normalizedQuery == "" {
		return musicFuzzyScore{}, false
	}
	queryRunes := []rune(normalizedQuery)
	candidateRunes := []rune(normalizedCandidate)
	queryLen := len(queryRunes)
	candidateLen := len(candidateRunes)
	switch {
	case normalizedCandidate == normalizedQuery:
		return musicFuzzyScore{
			matchType: 0,
			textLen:   candidateLen,
		}, true
	case queryLen >= 3 && strings.Contains(normalizedCandidate, normalizedQuery):
		return musicFuzzyScore{
			matchType: 1,
			lengthGap: absInt(candidateLen - queryLen),
			textLen:   candidateLen,
		}, true
	}

	if score, ok := scoreMusicFuzzySubstring(queryRunes, candidateRunes); ok {
		score.textLen = candidateLen
		return score, true
	}

	limit := fuzzyDistanceLimit(queryLen)
	distance := boundedLevenshteinDistance(queryRunes, candidateRunes, limit)
	if distance > limit {
		return musicFuzzyScore{}, false
	}
	return musicFuzzyScore{
		matchType: 3,
		distance:  distance,
		lengthGap: absInt(candidateLen - queryLen),
		textLen:   candidateLen,
	}, true
}

func compareMusicFuzzyScore(a, b musicFuzzyScore) int {
	switch {
	case a.matchType != b.matchType:
		return a.matchType - b.matchType
	case a.distance != b.distance:
		return a.distance - b.distance
	case a.lengthGap != b.lengthGap:
		return a.lengthGap - b.lengthGap
	default:
		return a.textLen - b.textLen
	}
}

// normalizeMusicFuzzyText lowercases and width-folds value and drops
// spaces, punctuation and symbols. It folds rune by rune (the same table as
// width.Fold, which maps each rune independently) instead of running the
// string transformer, which allocated a buffer per candidate and dominated
// fuzzy search allocations.
func normalizeMusicFuzzyText(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		r = foldMusicFuzzyWidthRune(unicode.ToLower(r))
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		builder.WriteRune(normalizeMusicFuzzyVariantRune(r))
	}
	return builder.String()
}

func normalizeMusicFuzzyHanText(value string) string {
	var builder strings.Builder
	for _, r := range value {
		r = foldMusicFuzzyWidthRune(unicode.ToLower(r))
		if !unicode.Is(unicode.Han, r) {
			continue
		}
		builder.WriteRune(normalizeMusicFuzzyVariantRune(r))
	}
	return builder.String()
}

// foldMusicFuzzyWidthRune maps r to its canonical width (width.Fold).
func foldMusicFuzzyWidthRune(r rune) rune {
	if r < utf8.RuneSelf {
		return r
	}
	if folded := width.LookupRune(r).Folded(); folded != 0 {
		return folded
	}
	return r
}

func normalizeMusicFuzzyWidth(value string) string {
	return width.Fold.String(value)
}

func normalizeMusicFuzzyVariantRune(r rune) rune {
	switch r {
	case '達':
		return '达'
	case '戀':
		return '恋'
	case '體':
		return '体'
	case '驗':
		return '验'
	case '華':
		return '华'
	case '離':
		return '离'
	case '鈴':
		return '铃'
	case '臺':
		return '台'
	case '彈':
		return '弹'
	case '聲':
		return '声'
	case '夢':
		return '梦'
	case '愛':
		return '爱'
	case '類':
		return '类'
	case '寧':
		return '宁'
	case '遙':
		return '遥'
	case '穂':
		return '穗'
	case '絵':
		return '绘'
	case '鏡':
		return '镜'
	case '連':
		return '连'
	default:
		return r
	}
}

func fuzzyDistanceLimit(length int) int {
	switch {
	case length <= 2:
		return 0
	case length <= 5:
		return 1
	case length <= 10:
		return 2
	default:
		return 3
	}
}

func scoreMusicFuzzySubstring(queryRunes []rune, candidateRunes []rune) (musicFuzzyScore, bool) {
	queryLen := len(queryRunes)
	candidateLen := len(candidateRunes)
	if queryLen < 4 || candidateLen <= queryLen {
		return musicFuzzyScore{}, false
	}

	limit := fuzzyDistanceLimit(queryLen)
	minWindowLen := maxFuzzyInt(1, queryLen-limit)
	maxWindowLen := minFuzzyInt(candidateLen, queryLen+limit)
	var scratch [128]int
	rows := scratch[:]
	if needed := 2 * (maxWindowLen + 1); needed > len(rows) {
		rows = make([]int, needed)
	}
	best := musicFuzzyScore{}
	found := false
	for windowLen := minWindowLen; windowLen <= maxWindowLen; windowLen++ {
		for start := 0; start+windowLen <= candidateLen; start++ {
			distance := levenshteinDistanceWithin(queryRunes, candidateRunes[start:start+windowLen], limit, rows)
			if distance > limit {
				continue
			}
			score := musicFuzzyScore{
				matchType: 2,
				distance:  distance,
				lengthGap: absInt(windowLen - queryLen),
			}
			if !found || compareMusicFuzzyScore(score, best) < 0 {
				best = score
				found = true
			}
		}
	}
	return best, found
}

// Distances above limit are indistinguishable to fuzzy ranking.
func boundedLevenshteinDistance(left, right []rune, limit int) int {
	if absInt(len(left)-len(right)) > limit {
		return limit + 1
	}
	if len(right) > len(left) {
		left, right = right, left
	}
	var scratch [128]int
	rows := scratch[:]
	if needed := 2 * (len(right) + 1); needed > len(rows) {
		rows = make([]int, needed)
	}
	return levenshteinDistanceWithin(left, right, limit, rows)
}

func levenshteinDistanceWithin(left, right []rune, limit int, rows []int) int {
	if absInt(len(left)-len(right)) > limit {
		return limit + 1
	}
	if len(left) == 0 {
		return len(right)
	}
	if len(right) == 0 {
		return len(left)
	}
	width := len(right) + 1
	prev, curr := rows[:width], rows[width:2*width]
	for j := range prev {
		prev[j] = min(j, limit+1)
	}
	for i, leftRune := range left {
		row := i + 1
		from, to := max(1, row-limit), min(len(right), row+limit)
		curr[0] = min(row, limit+1)
		if from > 1 {
			curr[from-1] = limit + 1
		}
		rowMin := limit + 1
		for col := from; col <= to; col++ {
			cost := 0
			if leftRune != right[col-1] {
				cost = 1
			}
			curr[col] = min(curr[col-1]+1, prev[col]+1, prev[col-1]+cost)
			rowMin = min(rowMin, curr[col])
		}
		if rowMin > limit {
			return limit + 1
		}
		if to < len(right) {
			curr[to+1] = limit + 1
		}
		prev, curr = curr, prev
	}
	return min(prev[len(right)], limit+1)
}

func levenshteinDistance(left []rune, right []rune) int {
	if len(left) == 0 {
		return len(right)
	}
	if len(right) == 0 {
		return len(left)
	}

	prev := make([]int, len(right)+1)
	curr := make([]int, len(right)+1)
	for j := range prev {
		prev[j] = j
	}

	for i, leftRune := range left {
		curr[0] = i + 1
		for j, rightRune := range right {
			cost := 0
			if leftRune != rightRune {
				cost = 1
			}
			curr[j+1] = min3Int(
				curr[j]+1,
				prev[j+1]+1,
				prev[j]+cost,
			)
		}
		prev, curr = curr, prev
	}
	return prev[len(right)]
}

func min3Int(left, middle, right int) int {
	best := left
	if middle < best {
		best = middle
	}
	if right < best {
		best = right
	}
	return best
}

func minFuzzyInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func maxFuzzyInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
