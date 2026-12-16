package accountdata

import (
	pjskschema "haruki-cloud/ent/pjsk/schema"
	"haruki-cloud/internal/pjsk/drawing"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// Boundary conversions between the persistence-owned JSON column types in
// ent/pjsk/schema and the domain/transport types used by the rest of the
// service. The two sides share an identical JSON encoding; these helpers keep
// the generated database client free of transport-package dependencies.

// profileBGFromStored returns a deep copy of a stored background setting as
// the Drawing-API settings type.
func profileBGFromStored(bg *pjskschema.ProfileBG) *drawing.ProfileBgSettings {
	if bg == nil {
		return nil
	}
	out := &drawing.ProfileBgSettings{Blur: bg.Blur, Alpha: bg.Alpha, Vertical: bg.Vertical}
	if bg.ImgPath != nil {
		path := *bg.ImgPath
		out.ImgPath = &path
	}
	return out
}

// profileBGToStored returns a deep copy of a Drawing-API background setting
// as the persisted column type.
func profileBGToStored(bg *drawing.ProfileBgSettings) *pjskschema.ProfileBG {
	if bg == nil {
		return nil
	}
	out := &pjskschema.ProfileBG{Blur: bg.Blur, Alpha: bg.Alpha, Vertical: bg.Vertical}
	if bg.ImgPath != nil {
		path := *bg.ImgPath
		out.ImgPath = &path
	}
	return out
}

// EnabledDifficulties returns the user's enabled arrest/clear-stats
// difficulties as Sekai difficulty values. A nil settings value yields nil.
func EnabledDifficulties(settings *pjskschema.UserSettings) []sekaiapi.MusicDifficultyType {
	if settings == nil {
		return nil
	}
	return difficultiesFromStored(settings.PJSKEnabledDifficulties)
}

func difficultiesFromStored(values []pjskschema.MusicDifficulty) []sekaiapi.MusicDifficultyType {
	if values == nil {
		return nil
	}
	out := make([]sekaiapi.MusicDifficultyType, len(values))
	for i, value := range values {
		out[i] = sekaiapi.MusicDifficultyType(value)
	}
	return out
}

func difficultiesToStored(values []sekaiapi.MusicDifficultyType) []pjskschema.MusicDifficulty {
	if values == nil {
		return nil
	}
	out := make([]pjskschema.MusicDifficulty, len(values))
	for i, value := range values {
		out[i] = pjskschema.MusicDifficulty(value)
	}
	return out
}
