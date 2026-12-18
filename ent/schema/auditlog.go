package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
)

// AuditLog holds the schema definition for the AuditLog entity.
// It is a standalone table with no foreign-key edges to upstream tables
// so switching back to upstream Cloudreve never breaks existing schema.
type AuditLog struct {
	ent.Schema
}

// Fields of the AuditLog.
func (AuditLog) Fields() []ent.Field {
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
		field.Int("type"),
		field.String("correlation_id").
			Optional(),
		field.String("ip").
			Optional(),
		field.JSON("content", &types.AuditLogContent{}).
			Optional(),
		field.Int("user_id").
			Optional().
			Nillable(),
		field.Int("file_id").
			Optional().
			Nillable(),
		field.Int("entity_id").
			Optional().
			Nillable(),
		field.Int("share_id").
			Optional().
			Nillable(),
	}
}

// Indexes of the AuditLog.
func (AuditLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at"),
		index.Fields("type", "created_at"),
		index.Fields("user_id"),
		index.Fields("ip"),
		index.Fields("correlation_id"),
		index.Fields("file_id"),
	}
}
