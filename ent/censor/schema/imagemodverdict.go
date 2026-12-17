package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ImageModVerdict caches Tencent IMS verdicts keyed by the SHA-256 of the exact
// image bytes that were submitted (and then stored). It replaces the legacy
// URL-keyed image_mod_cache table: a URL can serve different bytes to different
// fetchers or change after a pass, a content hash cannot.
type ImageModVerdict struct {
	ent.Schema
}

func (ImageModVerdict) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "image_mod_verdict"},
	}
}

func (ImageModVerdict) Fields() []ent.Field {
	return []ent.Field{
		field.Int("id").Unique().Immutable(),
		field.String("content_sha256").MaxLen(64).NotEmpty().Comment("Lowercase hex SHA-256 of the moderated image bytes"),
		field.Int("haruki_user_id").Optional().Nillable().Comment("Haruki user who last submitted the image"),
		field.String("result").MaxLen(20).NotEmpty().Comment("IMS suggestion: Pass/Review/Block"),
		field.Time("checked_at").Default(time.Now).Comment("When IMS returned this verdict; entries older than the service TTL are re-moderated"),
	}
}

func (ImageModVerdict) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("content_sha256").Unique(),
		index.Fields("haruki_user_id"),
	}
}
