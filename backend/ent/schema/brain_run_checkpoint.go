package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// BrainRunCheckpoint SSE 研判断点续传与缺数自愈检查点（综合升级总方案 §3.1.2）。
// 唯一写权限归属 brain 服务。支持独立 SSE 思维链的暂停/恢复/停止（Abort）、
// 断连续跑、缺失取数任务（missing_tasks）一键补跑与 Dexter 确定性数字自验证记录。
type BrainRunCheckpoint struct {
	ent.Schema
}

func (BrainRunCheckpoint) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "brain_run_checkpoint"}}
}

func (BrainRunCheckpoint) Fields() []ent.Field {
	return []ent.Field{
		field.String("thread_id").MaxLen(64).NotEmpty().Unique().Comment("SSE 研判任务全局唯一线程 ID"),
		field.String("symbol").MaxLen(16).Default("").Comment("关联标的，通用宏观/市场问答可为空"),
		field.String("mode").MaxLen(16).Default("std").Comment("算力档位：fast / std / deep"),
		field.String("status").MaxLen(16).Default("running").Comment("运行状态：running / paused / done / aborted"),
		field.JSON("completed_stages", []map[string]any{}).Optional().Comment("已完成阶段检查点及中间结构化产物"),
		field.JSON("missing_tasks", []map[string]any{}).Optional().Comment("缺失取数任务清单，供一键自愈重跑"),
		field.JSON("validator_checks", []map[string]any{}).Optional().Comment("Dexter 确定性数字自验证核验记录"),
		field.JSON("token_usage", map[string]any{}).Optional().Comment("各阶段 Token 消耗与耗时统计"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (BrainRunCheckpoint) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("symbol", "updated_at"),
		index.Fields("status", "updated_at"),
	}
}
