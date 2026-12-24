package ashare

import (
	"math"
	"time"

	"server/pkg/symbol"
)

// 涨跌停制度按生效日分段。回测跨越改革日时，用今天的比例会把当年的一字板当成可买，成交凭空而来。
//
// 来源（2026-12 核对）：
//   - 科创板 20%、新股前 5 日不设限：2019-07-22 开市起。
//   - 创业板 10%→20%（存量股同步）、注册制新股前 5 日不设限：2020-08-24 起，
//     https://www.nbd.com.cn/articles/2020-08-14/1481924.html
//   - 北交所 30%、公开发行上市首日不设限（只有 1 日）：2021-11-15 起，
//     https://cs.com.cn/xwzx/hg/202111/t20211115_6220048.html ；此前精选层同为 30%。
//   - 主板注册制新股前 5 日不设限、第 6 日起 10%：2023-04-10 起，
//     https://www.nbd.com.cn/articles/2023-04-10/2751362.html
//   - 核准制新股上市首日 +44% / −36%（按发行价），次日起 10%：上证发〔2014〕37 号，
//     https://www.sse.com.cn/lawandrules/sselawsrules/repeal/rules/c/c_20230418_5720117.shtml
//   - 主板风险警示股票 5%→10%：2026-07-06 起，
//     https://www.csrc.gov.cn/shanghai/c105566/c7643909/content.shtml
//   - 退市整理期首日不设限：2020-12-31 退市新规起。
var (
	chiNext20From      = cstDay(2020, 8, 24)
	mainRegisteredFrom = cstDay(2023, 4, 10)
	mainBoardST10From  = cstDay(2026, 7, 6)
	delistFreeFrom     = cstDay(2020, 12, 31)
)

func cstDay(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
}

// NoLimitDays 是各板块里最长的不设涨跌幅天数，供只需要上界的场合使用。按个股判断请用 NoLimitDaysOn。
const NoLimitDays = 5

// RatioOn 返回某个交易日的涨跌停幅度（不含新股、退市整理首日的例外）。
func RatioOn(raw string, st bool, day time.Time) (float64, error) {
	sym, err := symbol.Parse(raw)
	if err != nil {
		return 0, err
	}
	switch {
	case sym.Market == "BJ":
		return 0.30, nil
	case isSTAR(sym.Code):
		return 0.20, nil
	case isChiNext(sym):
		if day.Before(chiNext20From) {
			return 0.10, nil
		}
		return 0.20, nil
	case st && day.Before(mainBoardST10From):
		return 0.05, nil
	default:
		return 0.10, nil
	}
}

// NoLimitDaysOn 返回一只股票上市后不设涨跌幅的交易日数，由上市日当时的制度决定。
// 注册制前的主板、创业板新股为 0：首日按发行价 +44%/−36%（见 FirstDayBand），次日起就是普通涨跌停。
func NoLimitDaysOn(raw string, listed time.Time) (int, error) {
	sym, err := symbol.Parse(raw)
	if err != nil {
		return 0, err
	}
	switch {
	case sym.Market == "BJ":
		return 1, nil
	case isSTAR(sym.Code):
		return 5, nil
	case isChiNext(sym):
		if listed.Before(chiNext20From) {
			return 0, nil
		}
		return 5, nil
	default:
		if listed.Before(mainRegisteredFrom) {
			return 0, nil
		}
		return 5, nil
	}
}

// FirstDayBand 返回核准制新股上市首日的价格边界。ok 为 false 表示首日适用不设限规则。
func FirstDayBand(raw string, issuePrice float64, listed time.Time) (up, down float64, ok bool) {
	n, err := NoLimitDaysOn(raw, listed)
	if err != nil || n > 0 || issuePrice <= 0 {
		return 0, 0, false
	}
	up, _ = Limit(issuePrice, 0.44)
	_, down = Limit(issuePrice, 0.36)
	return up, down, true
}

// DelistFirstDayFree 判断退市整理期首日是否不设涨跌幅。
func DelistFirstDayFree(day time.Time) bool { return !day.Before(delistFreeFrom) }

// Limit 按前收盘计算涨停价和跌停价，四舍五入到分。
// 用整数分计算：浮点乘法会把 1.15×1.1=1.265 算成 1.2649…，涨停价少一分。
// 四舍五入后与前收相差不足一个价位时，按交易规则取前收加减一个价位（跌停价不低于一个价位）。
func Limit(prev float64, ratio float64) (up, down float64) {
	cents := int64(math.Round(prev * 100))
	bp := int64(math.Round(ratio * 10000))
	upCents := (cents*(10000+bp) + 5000) / 10000
	downCents := (cents*(10000-bp) + 5000) / 10000
	if cents > 0 && bp > 0 {
		upCents = max(upCents, cents+1)
		downCents = max(min(downCents, cents-1), 1)
	}
	return float64(upCents) / 100, float64(downCents) / 100
}
