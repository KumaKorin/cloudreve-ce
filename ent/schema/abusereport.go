package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AbuseReport holds the schema definition for the AbuseReport entity.
// It is a standalone table with no foreign-key edges to upstream tables
// so switching back to upstream Cloudreve never breaks existing schema.
type AbuseReport struct {
	ent.Schema
}

// Fields of the AbuseReport.
func (AbuseReport) Fields() []ent.Field {
	return []ent.Field{
		field.Time("created_at").
			Immutable().
			Default(time.Now).
			SchemaType(map[string]string{
				dialect.MySQL: "datetime",
			}),
		field.Time("updated_at").
			Default(time.Now).
			UpdateDefault(time.Now).
			SchemaType(map[string]string{
				dialect.MySQL: "datetime",
			}),
		field.Text("file_uri").
			Optional(),
		field.Int("category").
			Default(0),
		field.Text("description").
			Optional(),
		field.Int("share_id").
			Optional().
			Nillable(),
		field.Int("reported_user_id").
			Optional().
			Nillable(),
		field.Int("reporter_id").
			Optional().
			Nillable(),
	}
}

// Indexes of the AbuseReport.
func (AbuseReport) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
		index.Fields("category"),
		index.Fields("share_id"),
		index.Fields("reported_user_id"),
		index.Fields("reporter_id"),
	}
}
