// Package productmode 决定这套部署是给使用者自己用，还是向公众提供研究功能。
//
// 向公众提供具体证券的买卖点、目标价、涨跌预测属于证券投资咨询，须持牌；自用不受影响。
// 所以公开模式由服务端直接关掉这些能力，界面只负责按能力位显示。
package productmode

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"

	"github.com/go-kratos/kratos/v2/config"
)

type Mode string

const (
	SelfUse        Mode = "self_use"
	PublicResearch Mode = "public_research"

	// EnvMode 优先于配置文件的 product.mode。
	EnvMode = "NT_PRODUCT_MODE"

	// Notice 是被关闭的能力对用户的统一说明。
	Notice = "当前为公开研究模式：不提供个股买卖点、目标价、涨跌预测和自动交易。"
)

// Resolve 按「环境变量优先，其次配置文件」定模式。两处都没写才是默认的 self_use；
// 写了但不认识（拼错、旧值）一律按 public_research，宁可少开也不误开。ok=false 供启动时告警。
func Resolve(configured string) (mode Mode, ok bool) {
	v := strings.TrimSpace(os.Getenv(EnvMode))
	if v == "" {
		v = strings.TrimSpace(configured)
	}
	switch Mode(strings.ToLower(v)) {
	case "", SelfUse:
		return SelfUse, true
	case PublicResearch:
		return PublicResearch, true
	}
	return PublicResearch, false
}

// Public 报告是否要关闭受限能力。零值（未装配）按自用，与默认一致；其他未知值按公开。
func (m Mode) Public() bool { return m != "" && m != SelfUse }

var current atomic.Value

// Set 在进程启动时调用一次；Current 供没有配置入口的深层代码读取。
func Set(m Mode) { current.Store(m) }

func Current() Mode {
	if m, ok := current.Load().(Mode); ok {
		return m
	}
	return SelfUse
}

// FromConfig 读配置文件里的 product.mode。完全没有 product 段才算「没配」；
// 有 product 段却读不出 mode（写错层级、留空、类型不对）按未知值处理。
func FromConfig(c config.Config) (mode Mode, ok bool) {
	// kratos 读到「键在、值为空」时会直接 panic；这里同样按未知值处理。
	defer func() {
		if recover() != nil {
			mode, ok = Resolve("invalid")
		}
	}()
	v, err := c.Value("product.mode").String()
	if err == nil {
		return Resolve(v)
	}
	if _, sectionErr := c.Value("product").String(); errors.Is(err, config.ErrNotFound) && errors.Is(sectionErr, config.ErrNotFound) {
		return Resolve("")
	}
	return Resolve("invalid")
}
