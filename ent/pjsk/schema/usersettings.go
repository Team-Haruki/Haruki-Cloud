package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"

	"haruki-cloud/internal/pjsk/sekai"
)

// UserSettings holds all user-configurable preferences in a single JSONB value.
// Adding new settings is backward-compatible: existing rows will deserialize
// missing fields as zero values / Go defaults.
type UserSettings struct {
	// PJSKEnabledDifficulties controls which music difficulties are shown in
	// arrest/clear-stats output. Defaults to [expert, master].
	PJSKEnabledDifficulties []sekai.MusicDifficultyType `json:"pjsk_enabled_difficulties,omitempty"`

	// NoncompliantBGCount tracks how many times image moderation has rejected
	// a profile background upload for this user. Once it reaches 3, BG upload
	// is permanently disabled at the user level (across all bindings).
	NoncompliantBGCount int `json:"noncompliant_bg_count,omitempty"`

	// TimeZone is the user's preferred IANA time zone name for display,
	// for example "Asia/Shanghai". Empty = Asia/Shanghai.
	TimeZone string `json:"time_zone,omitempty"`

	// ChartStyle is the user's preferred chart preview style name.
	// Supported values: "black", "white". Empty = black.
	ChartStyle string `json:"chart_style,omitempty"`

	// SKLayout is the user's preferred layout of the ranking query,
	// check-room, check-water-meter and player-trace images. Supported
	// values: "classic", "rich". Empty = classic.
	SKLayout string `json:"sk_layout,omitempty"`
}

type UserPreference struct {
	ent.Schema
}

func (UserPreference) Fields() []ent.Field {
	return []ent.Field{
		field.Int("haruki_user_id").Unique().Comment("Reference to users table"),
		field.JSON("settings", &UserSettings{}).
			Default(func() *UserSettings {
				return &UserSettings{
					PJSKEnabledDifficulties: []sekai.MusicDifficultyType{
						sekai.MusicDifficultyExpert,
						sekai.MusicDifficultyMaster,
					},
				}
			}).
			Comment("User settings stored as JSONB"),
	}
}

func (UserPreference) Indexes() []ent.Index {
	return nil
}

func (UserPreference) Edges() []ent.Edge {
	return nil
}
