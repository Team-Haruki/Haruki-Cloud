package card

import (
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"haruki-cloud/internal/pjsk/filteralias"
	"haruki-cloud/internal/pjsk/render/common"
)

// Package-local aliases for readability at the many in-package call sites.
// The canonical definitions live in render/common; defaultNicknames is this
// package's private copy of the built-in table and is never modified.
var (
	defaultNicknames       = common.DefaultNicknames()
	cloneNicknames         = common.CloneNicknames
	normalizeNicknameQuery = common.NormalizeNicknameQuery
)

// nicknameTable is the character nickname map a Controller and its
// per-request WithContext clones share. Writers build a new map and swap it
// in, so a reader holding a loaded map never sees it change.
type nicknameTable struct {
	writeMu sync.Mutex
	current atomic.Pointer[map[string]int]
}

func newNicknameTable(items map[string]int) *nicknameTable {
	table := &nicknameTable{}
	snapshot := cloneNicknames(items)
	table.current.Store(&snapshot)
	return table
}

// load returns the current map; callers must not modify it. A nil table
// reads as the default nicknames.
func (t *nicknameTable) load() map[string]int {
	if t == nil {
		return defaultNicknames
	}
	if current := t.current.Load(); current != nil {
		return *current
	}
	return defaultNicknames
}

// merge adds items over the current map; see mergeNicknamesInto.
func (t *nicknameTable) merge(items map[string]int) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	next := cloneNicknames(t.load())
	mergeNicknamesInto(next, items)
	t.current.Store(&next)
}

// replace rebuilds the map as the defaults plus items, dropping every
// nickname an earlier merge or replace added.
func (t *nicknameTable) replace(items map[string]int) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	next := cloneNicknames(defaultNicknames)
	mergeNicknamesInto(next, items)
	t.current.Store(&next)
}

// mergeNicknamesInto adds each usable nickname of items to dst. A nickname
// dst already maps to another character keeps its existing owner.
func mergeNicknamesInto(dst map[string]int, items map[string]int) {
	for nickname, characterID := range items {
		key := normalizeNicknameQuery(nickname)
		if key == "" || characterID <= 0 {
			continue
		}
		if existing, ok := dst[key]; ok && existing != characterID {
			continue
		}
		dst[key] = characterID
	}
}

func sanitizeCharacterNicknames(items map[string]int) map[string]int {
	result := make(map[string]int, len(items))
	for key, value := range items {
		normalized := normalizeNicknameQuery(key)
		if normalized == "" || value <= 0 {
			continue
		}
		if isAllDigits(normalized) {
			continue
		}
		if isReservedCardAttributeAlias(normalized) {
			continue
		}
		if isReservedCardAttributeFragmentAlias(normalized) {
			continue
		}
		result[normalized] = value
	}
	return result
}

var reservedCardAttributeAliases = filteralias.AttributeAliasSet()

func isReservedCardAttributeAlias(text string) bool {
	_, ok := reservedCardAttributeAliases[text]
	return ok
}

var reservedCardAttributeFragmentAliases = buildReservedCardAttributeFragmentAliases()

func buildReservedCardAttributeFragmentAliases() map[string]struct{} {
	result := make(map[string]struct{})
	for alias := range reservedCardAttributeAliases {
		if utf8.RuneCountInString(alias) <= 1 || isASCIIOnly(alias) {
			continue
		}
		for _, r := range alias {
			result[string(r)] = struct{}{}
		}
	}
	return result
}

func isReservedCardAttributeFragmentAlias(text string) bool {
	if utf8.RuneCountInString(text) != 1 || isASCIIOnly(text) {
		return false
	}
	_, ok := reservedCardAttributeFragmentAliases[text]
	return ok
}

func DefaultCharacterNicknames() map[string]int {
	return cloneNicknames(defaultNicknames)
}

// ResolveDefaultCharacterNickname resolves query against the built-in
// nicknames only; approved aliases are not consulted.
func ResolveDefaultCharacterNickname(query string) (int, bool) {
	return common.LookupDefaultNickname(query)
}

func isAllDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func isASCIIOnly(text string) bool {
	for _, ch := range text {
		if ch > 127 {
			return false
		}
	}
	return text != ""
}
