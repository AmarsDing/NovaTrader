package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

// NotifyTierPref 提醒分级的用户设定（M10）。每类提醒一行：用户确认过的级别、以及「不降级」的表态时刻。
// kind 为 "*" 的一行存全局每日上限（int_value）。唯一写权限归属 notify 服务。
type NotifyTierPref struct {
	ent.Schema
}

func (NotifyTierPref) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "notify_tier_pref"}}
}

func (NotifyTierPref) Fields() []ent.Field {
	return []ent.Field{
		field.String("kind").MaxLen(96).NotEmpty().Unique().Comment("提醒类别，如 market:surge；* 为全局"),
		field.String("tier").MaxLen(16).Default("").Comment("must / today / fyi / ledger，空=用默认"),
		field.Int("int_value").Optional().Nillable().Comment("全局行：普通提醒每日上限"),
		field.Time("dismissed_at").Optional().Nillable().SchemaType(pgTimestamptz).Comment("用户拒绝降级建议的时刻，忽略次数从此重新数"),
		field.String("updated_by").MaxLen(64).Default(""),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}
