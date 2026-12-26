// 实盘多通道服务端观测与路由接线：MiniQMT（主通道，qmt）+ 东方财富文件单（备通道，emfile）。
//
// 纪律（与决策 3、qmt/remote 包 doc 一致）：
//   - QMT 主通道与 emfile 备通道各自拥有独立的状态机 Tracker，统一经 biz.LiveBroker
//     抽象装配进引擎（彻底消除对 eastmoney-file 的硬编码锁死）；
//   - 两路均未配置：提供者返回 nil，实盘通道在状态面如实缺席；
//   - 配置存在但材料/格式不合法：对应通道返回状态已为 down 的半件实例并大声告警，
//     绝不报虚假 idle（「没取到≠0」同口径：状态未知如实表达，不粉饰）。
package core

import (
	"context"
	"os"
	"strings"
	"time"

	"server/app/trade/internal/biz"
	"server/conf"
	"server/pkg/brokerif"
	"server/pkg/brokerif/qmt"
	"server/pkg/brokerif/remote"

	"github.com/go-kratos/kratos/v2/log"
)

const (
	defaultLiveTimeout = 10 * time.Second
	defaultLiveProbe   = 10 * time.Second
	minLiveProbe       = 2 * time.Second
	maxLiveProbe       = 60 * time.Second
)

// LiveChannel 持有实盘多通道（MiniQMT 主 + emfile 备）客户端与各自的状态机单例。
// Client / QMTClient 可能为 nil（未配置或配置不合法的起不来情形），配置不合法时对应 Tracker 如实停在 down。
type LiveChannel struct {
	// QMT 主通道（MiniQMT xtquant 边车）
	QMTClient  *qmt.Client
	QMTTracker *brokerif.Tracker
	// EMFile 降级备通道（东方财富文件单 broker-gw；字段名保持兼容既有测试）
	Client   *remote.Client
	Tracker  *brokerif.Tracker
	interval time.Duration
	// blocked 非空表示配置了通道但准入声明不满足：不建客户端、不发任何请求，状态停在 down。
	blocked string
}

// NewLiveChannel 是 wire 提供者：
//   - 同时读取 MiniQMT 环境变量（NT_QMT_URL / NT_QMT_ACCOUNT_ID）与 conf.Trade.BrokerFile；
//   - 若两路均未配置则返回 nil（读面如实缺席）；
//   - 任一路配置在但起不来，则对应 Tracker 如实停在 down；
//   - 准入声明（LiveAccess）不满足时一律不建客户端，见 blockedLiveChannel。
func NewLiveChannel(c *conf.Trade, logger log.Logger) *LiveChannel {
	hasQMT := strings.TrimSpace(os.Getenv("NT_QMT_URL")) != ""
	hasFile := strings.TrimSpace(c.GetBrokerFile().GetUrl()) != ""
	if access := LiveAccessFromEnv(); !access.Allowed {
		return blockedLiveChannel(hasQMT, hasFile, access, logger)
	}
	var qmtCfg *qmt.Config
	if rawURL := strings.TrimSpace(os.Getenv("NT_QMT_URL")); rawURL != "" {
		cfg := qmt.Config{
			URL:           rawURL,
			AccountID:     strings.TrimSpace(os.Getenv("NT_QMT_ACCOUNT_ID")),
			Token:         strings.TrimSpace(os.Getenv("NT_QMT_TOKEN")),
			AllowLoopback: strings.EqualFold(strings.TrimSpace(os.Getenv("NT_QMT_ALLOW_LOOPBACK")), "true"),
			Timeout:       defaultLiveTimeout,
		}
		if p := strings.TrimSpace(os.Getenv("NT_QMT_CA_FILE")); p != "" {
			cfg.CAPEM, _ = os.ReadFile(p)
		}
		if p := strings.TrimSpace(os.Getenv("NT_QMT_CERT_FILE")); p != "" {
			cfg.CertificatePEM, _ = os.ReadFile(p)
		}
		if p := strings.TrimSpace(os.Getenv("NT_QMT_KEY_FILE")); p != "" {
			cfg.PrivateKeyPEM, _ = os.ReadFile(p)
		}
		qmtCfg = &cfg
	}
	var emCfg *conf.BrokerFile
	if c != nil && c.GetBrokerFile() != nil && strings.TrimSpace(c.GetBrokerFile().GetUrl()) != "" {
		emCfg = c.GetBrokerFile()
	}
	return NewDualLiveChannel(qmtCfg, emCfg, logger)
}

// blockedLiveChannel 在准入声明不满足时代替真实装配：配置过的通道以 down 现身，
// 让界面看得见「配了但停用」，而不是悄悄消失。
func blockedLiveChannel(hasQMT, hasFile bool, access LiveAccess, logger log.Logger) *LiveChannel {
	if !hasQMT && !hasFile {
		return nil
	}
	log.NewHelper(log.With(logger, "module", "trade/live-channel")).Errorf("live channel not assembled: %s。%s", access.Reason, access.Notice)
	down := func() *brokerif.Tracker {
		t := brokerif.NewTracker(time.Now())
		_ = t.Transition(brokerif.Down, time.Now())
		return t
	}
	lc := &LiveChannel{interval: defaultLiveProbe, blocked: access.Reason}
	if hasQMT {
		lc.QMTTracker = down()
	}
	if hasFile {
		lc.Tracker = down()
	}
	return lc
}

// NewDualLiveChannel 按显式配置装配 MiniQMT（主）与 emfile（备）双通道。
func NewDualLiveChannel(qmtCfg *qmt.Config, emCfg *conf.BrokerFile, logger log.Logger) *LiveChannel {
	if qmtCfg == nil && (emCfg == nil || strings.TrimSpace(emCfg.GetUrl()) == "") {
		return nil
	}
	helper := log.NewHelper(log.With(logger, "module", "trade/live-channel"))
	lc := &LiveChannel{interval: defaultLiveProbe}

	if qmtCfg != nil {
		qtr := brokerif.NewTracker(time.Now())
		cfgCopy := *qmtCfg
		cfgCopy.Track = qtr
		if cfgCopy.Timeout == 0 {
			cfgCopy.Timeout = defaultLiveTimeout
		}
		cli, err := qmt.New(cfgCopy)
		if err != nil {
			if terr := qtr.Transition(brokerif.Down, time.Now()); terr != nil {
				helper.Errorf("qmt channel: mark down: %v", terr)
			}
			helper.Errorf("qmt channel down at startup: %v", err)
			lc.QMTTracker = qtr
		} else {
			helper.Infof("qmt primary channel armed: url=%s account=%s", strings.TrimSpace(cfgCopy.URL), cfgCopy.AccountID)
			lc.QMTClient = cli
			lc.QMTTracker = qtr
		}
	}

	if emCfg != nil && strings.TrimSpace(emCfg.GetUrl()) != "" {
		lc.interval = liveProbeInterval(emCfg)
		tracker := brokerif.NewTracker(time.Now())
		failEM := func(reason string) {
			if err := tracker.Transition(brokerif.Down, time.Now()); err != nil {
				helper.Errorf("emfile channel: mark down: %v", err)
			}
			helper.Errorf("emfile channel down at startup: %s", reason)
			lc.Tracker = tracker
		}
		ca, err := os.ReadFile(emCfg.GetCaFile())
		if err != nil {
			failEM("read ca_file: " + err.Error())
		} else if cert, err := os.ReadFile(emCfg.GetCertFile()); err != nil {
			failEM("read cert_file: " + err.Error())
		} else if key, err := os.ReadFile(emCfg.GetKeyFile()); err != nil {
			failEM("read key_file: " + err.Error())
		} else if client, err := remote.New(remote.Config{
			URL:            strings.TrimSpace(emCfg.GetUrl()),
			AccountID:      emCfg.GetAccountId(),
			CAPEM:          ca,
			CertificatePEM: cert,
			PrivateKeyPEM:  key,
			Timeout:        liveCallTimeout(emCfg),
			Track:          tracker,
		}); err != nil {
			failEM("build client: " + err.Error())
		} else {
			helper.Infof("emfile fallback channel armed: url=%s account=%s", strings.TrimSpace(emCfg.GetUrl()), emCfg.GetAccountId())
			lc.Client = client
			lc.Tracker = tracker
		}
	}

	return lc
}

// ActiveBroker 返回统一 biz.LiveBroker：MiniQMT（主）优先，主通道不可用/未配置时降级至 emfile（备）。
func (lc *LiveChannel) ActiveBroker() biz.LiveBroker {
	if lc == nil {
		return nil
	}
	var primary, fallback biz.LiveBroker
	if lc.QMTClient != nil {
		primary = biz.NewQMTLiveBroker(lc.QMTClient)
	}
	if lc.Client != nil {
		fallback = biz.NewEMFileLiveBroker(lc.Client)
	}
	if primary == nil && fallback == nil {
		return nil
	}
	if primary == nil {
		return fallback
	}
	if fallback == nil {
		return primary
	}
	return &biz.FallbackLiveBroker{
		Primary:  primary,
		Fallback: fallback,
		PrimaryReady: func() bool {
			if lc.QMTTracker == nil {
				return true
			}
			st, _ := lc.QMTTracker.Current()
			return st == brokerif.Connected || st == brokerif.Degraded
		},
		FallbackReady: func() bool {
			if lc.Tracker == nil {
				return true
			}
			st, _ := lc.Tracker.Current()
			return st == brokerif.Connected || st == brokerif.Degraded
		},
	}
}

// HasAnyClient 报告是否至少有一条可用实盘通道客户端（MiniQMT 或 emfile）。
func (lc *LiveChannel) HasAnyClient() bool {
	return lc != nil && (lc.QMTClient != nil || lc.Client != nil)
}

// Interval 是健康探测节拍，Runner 的探测循环按它走。
func (lc *LiveChannel) Interval() time.Duration {
	if lc == nil || lc.interval <= 0 {
		return defaultLiveProbe
	}
	return lc.interval
}

// Probe 做一次 emfile 健康探测并返回健康载荷与错误。
func (lc *LiveChannel) Probe(ctx context.Context) (remote.Health, error) {
	if lc == nil || lc.Client == nil {
		return remote.Health{}, nil
	}
	return lc.Client.Health(ctx)
}

// ProbeQMT 做一次 MiniQMT 主通道健康探测并返回健康载荷与错误。
func (lc *LiveChannel) ProbeQMT(ctx context.Context) (qmt.Health, error) {
	if lc == nil || lc.QMTClient == nil {
		return qmt.Health{}, nil
	}
	return lc.QMTClient.Health(ctx)
}

func liveCallTimeout(bc *conf.BrokerFile) time.Duration {
	if d := bc.GetTimeout().AsDuration(); d >= time.Second && d <= 30*time.Second {
		return d
	}
	return defaultLiveTimeout
}

func liveProbeInterval(bc *conf.BrokerFile) time.Duration {
	d := bc.GetProbeInterval().AsDuration()
	if d < minLiveProbe {
		return defaultLiveProbe
	}
	if d > maxLiveProbe {
		return maxLiveProbe
	}
	return d
}
