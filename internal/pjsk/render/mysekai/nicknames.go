package mysekai

import (
	"strings"

	"haruki-cloud/internal/pjsk/render/common"
)

// ResolveNicknameCharacterID resolves query, or failing that its first
// whitespace-separated token that is a nickname, against the built-in
// nicknames.
func ResolveNicknameCharacterID(query string) (int, bool) {
	if characterID, ok := common.LookupDefaultNickname(query); ok {
		return characterID, true
	}
	for _, token := range strings.Fields(query) {
		if characterID, ok := common.LookupDefaultNickname(token); ok {
			return characterID, true
		}
	}
	return 0, false
}
