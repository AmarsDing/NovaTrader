package ashare

import "time"

// 法定税费按生效日分段。2023-08-28 前的卖出印花税是现在的两倍，用现行税率回测会低估换手成本。
var (
	stampHalvedFrom    = cstDay(2023, 8, 28) // 财政部 税务总局公告 2023 年第 39 号：0.1% → 0.05%
	transferHalvedFrom = cstDay(2022, 4, 29) // 中国结算：0.02‰ → 0.01‰
)

// On 返回某个交易日适用的费率。只有当印花税、过户费等于现行法定值时才按历史还原；
// 调用方改过的费率视为有意设定，原样保留。
func (f Fee) On(day time.Time) Fee {
	d := DefaultFee()
	if f.StampTaxRate == d.StampTaxRate && day.Before(stampHalvedFrom) {
		f.StampTaxRate = 0.001
	}
	if f.TransferRate == d.TransferRate && day.Before(transferHalvedFrom) {
		f.TransferRate = 0.00002
	}
	return f
}
