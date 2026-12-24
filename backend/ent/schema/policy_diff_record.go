package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PolicyDiffRecord 政策与央行会议措辞语义 Diff 记录（综合升级总方案 §3.1.2）。
// 唯一写权限归属 intel 服务。对政治局会议、中央经济工作会议、央行例会、FOMC 通稿
// 与上期做逐句增删比对，捕捉前瞻指引预期差（Path Factor）。
type PolicyDiffRecord struct {
	ent.Schema
}

func (PolicyDiffRecord) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "policy_diff_record"}}
}

func (PolicyDiffRecord) Fields() []ent.Field {
	return []ent.Field{
		field.Int("source_doc_id").Comment("本期政策原文 kb_document.id"),
		field.Int("prev_doc_id").Optional().Nillable().Comment("上期对照文档 kb_document.id，首期为 NULL"),
		field.Float("hawkish_dovish_delta").Optional().Nillable().SchemaType(numericRatio).Comment("鹰鸽语义偏移差（正=偏鹰，负=偏鸽），NULL=未评分"),
		field.JSON("added_phrases", []string{}).Optional().Comment("本期新增关键措辞清单"),
		field.JSON("removed_phrases", []string{}).Optional().Comment("本期删去关键措辞清单"),
		field.Text("path_surprise_note").Default("").Comment("前瞻指引预期差（Path Factor）研判摘要"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
	}
}

func (PolicyDiffRecord) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("source_doc_id", "prev_doc_id").Unique(),
		index.Fields("created_at"),
	}
}
