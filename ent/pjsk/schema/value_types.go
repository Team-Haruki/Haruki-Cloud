package schema

// Persistence-owned value types for JSON columns in the pjsk database.
//
// These types deliberately mirror (but do not import) the Drawing-API and
// Sekai client types they correspond to, so the storage format is owned by
// the schema package and the generated database/pjsk client does not depend on
// transport packages. Their JSON encoding (field names, tags, omitempty,
// enum string values) is part of the stored data contract: changing it
// requires a data migration. Conversion to and from domain types happens at
// the service boundary (internal/pjsk/accountdata).

// MusicDifficulty is the stored name of a PJSK music difficulty.
type MusicDifficulty string

const (
	MusicDifficultyEasy   MusicDifficulty = "easy"
	MusicDifficultyNormal MusicDifficulty = "normal"
	MusicDifficultyHard   MusicDifficulty = "hard"
	MusicDifficultyExpert MusicDifficulty = "expert"
	MusicDifficultyMaster MusicDifficulty = "master"
	MusicDifficultyAppend MusicDifficulty = "append"
)

// ProfileBG is the stored profile card background setting of a game account
// (game_accounts.bg JSONB column).
type ProfileBG struct {
	ImgPath  *string `json:"img_path,omitempty"`
	Blur     int     `json:"blur"`
	Alpha    int     `json:"alpha"`
	Vertical bool    `json:"vertical"`
}
