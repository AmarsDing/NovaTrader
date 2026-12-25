package core

import (
	"os"
	"strings"

	"server/pkg/productmode"
)

// 实盘通道的准入声明。MiniQMT 与文件单都属于「外部系统接入券商」：
// 2026-08-28 起施行的《证券公司交易信息系统接入管理规范（试行）》第六条列举了可接入的
// 客户，个人投资者与普通机构不在其中；第三十二条的文件交互同样限于机构。
// 软件无法替用户判断资格，所以要求使用者显式声明两件事，缺一不装配（默认停用）。
// 这只是防误用的闸门，不是合规结论；是否可接入以券商书面答复为准。
const (
	EnvLiveClientType      = "NT_LIVE_CLIENT_TYPE"
	EnvLiveBrokerConfirmed = "NT_LIVE_BROKER_CONFIRMED"
)

var liveClientTypes = map[string]string{
	"licensed_institution": "持牌金融机构",
	"private_fund":         "已登记的私募基金管理人",
	"qualified_foreign":    "合格境外投资者",
	"association_approved": "证券业协会认定的其他投资者",
}

// LiveAccess 是准入声明的判定结果。
type LiveAccess struct {
	Allowed         bool   `json:"allowed"`
	ClientType      string `json:"client_type"`
	ClientTypeLabel string `json:"client_type_label"`
	BrokerConfirmed bool   `json:"broker_confirmed"`
	// Reason 是停用原因，允许时为空。
	Reason string `json:"reason"`
	Notice string `json:"notice"`
}

const liveAccessNotice = "MiniQMT 与文件单属于外部系统接入。按 2026-08-28 起施行的券商接入管理规范，可接入的是持牌金融机构、私募基金管理人、合格境外投资者和协会认定的其他投资者，个人投资者不在列举范围。启用前请先取得券商书面确认。个人可用券商自有终端（如标准版 QMT、PTrade），或只用本软件的模拟盘与研究功能。"

// LiveAccessFromEnv 读两项声明。确认项只认 true，避免把「是」「待定」之类误当成已确认。
func LiveAccessFromEnv() LiveAccess {
	kind := strings.ToLower(strings.TrimSpace(os.Getenv(EnvLiveClientType)))
	label, listed := liveClientTypes[kind]
	out := LiveAccess{
		ClientType: kind, ClientTypeLabel: label,
		BrokerConfirmed: strings.EqualFold(strings.TrimSpace(os.Getenv(EnvLiveBrokerConfirmed)), "true"),
		Notice:          liveAccessNotice,
	}
	switch {
	case productmode.Current().Public():
		out.Reason = "实盘通道已停用：公开研究模式不提供交易"
	case kind == "":
		out.Reason = "实盘通道已停用：未声明客户类型（" + EnvLiveClientType + "）"
	case kind == "individual":
		out.Reason = "实盘通道已停用：个人投资者不在可接入客户之列"
	case !listed:
		out.Reason = "实盘通道已停用：客户类型无法识别（" + EnvLiveClientType + "）"
	case !out.BrokerConfirmed:
		out.Reason = "实盘通道已停用：未声明已取得券商书面确认（" + EnvLiveBrokerConfirmed + "）"
	default:
		out.Allowed = true
	}
	return out
}
