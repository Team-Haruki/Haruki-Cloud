package region

import "strings"

// masterdataRepoDirs names the haruki-sekai masterdata repository checked
// out for each game region, as laid out under a local masterdata root
// (<root>/<repo>/master/*.json).
var masterdataRepoDirs = map[Value]string{
	JP: "haruki-sekai-master",
	CN: "haruki-sekai-sc-master",
	TW: "haruki-sekai-tc-master",
	KR: "haruki-sekai-kr-master",
	EN: "haruki-sekai-en-master",
}

// GameRegions returns every game region, in the order Parse lists them.
func GameRegions() []Value {
	return append([]Value(nil), gameRegions[:]...)
}

// IsGame reports whether v is one of the game regions. v must already be
// normalized.
func (v Value) IsGame() bool {
	_, ok := masterdataRepoDirs[v]
	return ok
}

// MasterdataRepoDir returns the directory name of v's masterdata repository
// ("haruki-sekai-sc-master" for cn), or "" when v is not a game region. v is
// normalized first; no default region is applied.
func MasterdataRepoDir(v Value) string {
	return masterdataRepoDirs[Normalize(v.String())]
}

// ForMasterdataRepoDir is the inverse of MasterdataRepoDir: it returns the
// region whose repository directory is name, ignoring case and surrounding
// space.
func ForMasterdataRepoDir(name string) (Value, bool) {
	name = strings.TrimSpace(name)
	for region, repoDir := range masterdataRepoDirs {
		if strings.EqualFold(name, repoDir) {
			return region, true
		}
	}
	return Unknown, false
}
