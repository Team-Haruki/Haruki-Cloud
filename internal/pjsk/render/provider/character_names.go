package provider

import (
	"context"
	"sort"
	"strings"

	"haruki-cloud/internal/pjsk/render/masterdata"
)

// CharacterFullNames returns the full-name forms of a character in display
// preference order: the native name without and with a space, then the
// English name without and with a space. Blank forms are kept as "" so the
// order is stable; callers skip them.
func CharacterFullNames(ch *masterdata.Character) []string {
	if ch == nil {
		return nil
	}
	return []string{
		strings.TrimSpace(ch.FirstName + ch.GivenName),
		strings.TrimSpace(strings.TrimSpace(ch.FirstName) + " " + strings.TrimSpace(ch.GivenName)),
		strings.TrimSpace(ch.FirstNameEnglish + ch.GivenNameEnglish),
		strings.TrimSpace(strings.TrimSpace(ch.FirstNameEnglish) + " " + strings.TrimSpace(ch.GivenNameEnglish)),
	}
}

// CharacterNames returns every name a character query may use: the full
// names of CharacterFullNames and each name part, trimmed, without blanks
// and without case-insensitive duplicates.
func CharacterNames(ch *masterdata.Character) []string {
	if ch == nil {
		return nil
	}
	candidates := append(CharacterFullNames(ch), ch.FirstName, ch.GivenName, ch.FirstNameEnglish, ch.GivenNameEnglish)
	values := make([]string, 0, len(candidates))
	for _, value := range candidates {
		value = strings.TrimSpace(value)
		if value == "" || containsFold(values, value) {
			continue
		}
		values = append(values, value)
	}
	return values
}

func containsFold(values []string, value string) bool {
	for _, existing := range values {
		if strings.EqualFold(existing, value) {
			return true
		}
	}
	return false
}

// NormalizeCharacterName lowercases text and drops all whitespace, the form
// character names are compared in.
func NormalizeCharacterName(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(text)), ""))
}

// MatchCharacterIDs returns the sorted, distinct IDs of the characters with a
// name equal to query after NormalizeCharacterName.
func MatchCharacterIDs(characters []*masterdata.Character, query string) []int {
	target := NormalizeCharacterName(query)
	if target == "" {
		return nil
	}
	matched := make(map[int]struct{})
	for _, ch := range characters {
		if ch == nil || ch.ID <= 0 {
			continue
		}
		for _, name := range CharacterNames(ch) {
			if NormalizeCharacterName(name) == target {
				matched[ch.ID] = struct{}{}
				break
			}
		}
	}
	if len(matched) == 0 {
		return nil
	}
	ids := make([]int, 0, len(matched))
	for id := range matched {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// LookupCharacterIDs matches query against the characters of primary (the
// requested region) first and, when none match there, against the
// characters of every provider in all. A nil primary skips the first step.
// A provider that fails to list its characters fails the lookup.
func LookupCharacterIDs(ctx context.Context, primary MasterDataProvider, all []MasterDataProvider, query string) ([]int, error) {
	if primary != nil && primary.Characters() != nil {
		characters, err := primary.Characters().List(ctx)
		if err != nil {
			return nil, err
		}
		if ids := MatchCharacterIDs(characters, query); len(ids) > 0 {
			return ids, nil
		}
	}
	var characters []*masterdata.Character
	for _, src := range all {
		if src == nil || src.Characters() == nil {
			continue
		}
		items, err := src.Characters().List(ctx)
		if err != nil {
			return nil, err
		}
		characters = append(characters, items...)
	}
	return MatchCharacterIDs(characters, query), nil
}
