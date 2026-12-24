package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// WorkspaceUserPref 桌面端工作区偏好云同步表（综合升级总方案 §3.1.2）。
// 唯一写权限归属 admin 服务。持久化用户的 Dockview 布局、K 线画线、高密度表格列配置与
// FreqUI 风格动态 plotConfig，支持多机与重装无缝恢复。
type WorkspaceUserPref struct {
	ent.Schema
}

func (WorkspaceUserPref) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "workspace_user_prefs"}}
}

func (WorkspaceUserPref) Fields() []ent.Field {
	return []ent.Field{
		field.String("user_id").MaxLen(64).NotEmpty().Unique().Comment("用户唯一标识"),
		field.JSON("dock_layouts", map[string]any{}).Optional().Comment("Dockview 航道与多屏布局配置"),
		field.JSON("kline_drawings", map[string]any{}).Optional().Comment("K 线画线与标注数据"),
		field.JSON("table_columns", map[string]any{}).Optional().Comment("高密度数据表列宽/显隐/排序偏好"),
		field.JSON("plot_configs", map[string]any{}).Optional().Comment("动态 plotConfig 指标渲染配置"),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (WorkspaceUserPref) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("updated_at"),
	}
}
