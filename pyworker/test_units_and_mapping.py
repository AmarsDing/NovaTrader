"""各源单位、时间口径和列映射的离线校验：自造文件与假客户端，不联网。"""
import struct
import sys
import tempfile
import types
import unittest
from datetime import datetime
from pathlib import Path

import pandas as pd

import app


def day_record(date, o, h, l, c, amount, vol):
    return struct.pack("<IIIIIfII", date, *(int(round(x * 100)) for x in (o, h, l, c)), amount, vol, 0)


def lc_record(year, month, day, hour, minute, o, h, l, c, amount, vol):
    return struct.pack("<HHfffffII", (year - 2004) * 2048 + month * 100 + day, hour * 60 + minute, o, h, l, c, amount, vol, 0)


class VipdocTest(unittest.TestCase):
    def setUp(self):
        self._dir = app.TDX_DIR
        self._tmp = tempfile.TemporaryDirectory()
        app.TDX_DIR = Path(self._tmp.name)

    def tearDown(self):
        app.TDX_DIR = self._dir
        self._tmp.cleanup()

    def write(self, rel, data):
        p = app.TDX_DIR / "vipdoc" / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(data)

    def bars(self, **body):
        status, out = app.file_bars(body)
        self.assertEqual(status, 200)
        return out

    def test_day_volume_is_already_shares(self):
        # 100 万股、均价 10 元、成交额 1000 万元。旧实现会得到 1 亿股。
        self.write("sh/lday/sh600001.day", day_record(20261223, 10, 10.2, 9.8, 10.1, 1.0e7, 1_000_000))
        bar = self.bars(freq="1d", start="2026-12-23")["bars"][0]
        self.assertEqual(bar["volume"], 1_000_000)
        self.assertAlmostEqual(bar["amount"], 1.0e7)

    def test_full_market_skips_funds_and_keeps_core_index(self):
        rec = day_record(20261223, 10, 10.2, 9.8, 10.1, 1.0e7, 1_000_000)
        for name in ("sh/lday/sh600001", "sh/lday/sh510300", "sh/lday/sh000001", "sz/lday/sz128001", "sh/lday/sh880001"):
            self.write(name + ".day", rec)
        got = {b["symbol"] for b in self.bars(freq="1d", start="2026-12-23")["bars"]}
        self.assertEqual(got, {"600001.SH", "000001.SH"})

    def test_last_date_ignores_delisted_file(self):
        self.write("sh/lday/sh600001.day", day_record(20200102, 1, 1, 1, 1, 0, 0))
        self.write("sh/lday/sh000001.day", day_record(20261223, 3000, 3001, 2999, 3000, 1e9, 1))
        self.assertFalse(self.bars(freq="1d", start="2026-12-23", expect="2026-12-23")["stale"])

    def test_minute_bars_have_amount_and_start_time(self):
        self.write("sh/fzline/sh600001.lc5", lc_record(2026, 12, 23, 9, 35, 10, 10.1, 9.9, 10, 2.0e6, 200_000))
        bar = self.bars(freq="5m", start="2026-12-23", symbols=["600001.SH"])["bars"][0]
        self.assertEqual(bar["time"], "2026-12-23T09:30:00+08:00")
        self.assertEqual((bar["volume"], bar["amount"]), (200_000, 2.0e6))


class _Tcp:
    def __init__(self, bars=None, xdxr=None):
        self._bars, self._xdxr, self.freqs = bars or {}, xdxr, []

    def bars(self, symbol, frequency, offset):
        self.freqs.append(frequency)
        return self._bars.get(frequency)

    def xdxr(self, symbol):
        return self._xdxr


class TcpTest(unittest.TestCase):
    def setUp(self):
        self._saved = app._tcp

    def tearDown(self):
        app._tcp = self._saved

    def test_minute_frequency_codes(self):
        row = {"open": 10, "high": 10.1, "low": 9.9, "close": 10, "vol": 1000, "amount": 1.0e6}
        app._tcp = _Tcp(
            {
                8: pd.DataFrame([{"datetime": "2026-12-23 09:31", **row}]),
                0: pd.DataFrame([{"datetime": "2026-12-23 09:35", **row}]),
            }
        )
        for freq, code in (("1m", 8), ("5m", 0)):
            _, out = app.tcp_bars({"freq": freq, "start": "2026-12-23", "symbols": ["600001.SH"]})
            self.assertEqual(app._tcp.freqs[-1], code)
            self.assertEqual(out["bars"][0]["time"], "2026-12-23T09:30:00+08:00")
            self.assertEqual(out["bars"][0]["volume"], 100_000)

    def test_volume_unit_follows_amount(self):
        # 源头已经是股时，均价校验不再乘 100。
        self.assertEqual(app.volume_shares(100_000, 1.0e6, 9.9, 10.1, lots=True), 100_000)
        self.assertEqual(app.volume_shares(1000, 1.0e6, 9.9, 10.1, lots=True), 100_000)
        self.assertEqual(app.volume_shares(1000, 0, 9.9, 10.1, lots=True), 100_000)

    def test_corp_actions_per_share_and_unknown_is_skipped(self):
        import pandas as pd

        daily = pd.DataFrame([{"datetime": "2026-12-22", "close": 20.0}, {"datetime": "2026-12-23", "close": 9.75}])
        xdxr = pd.DataFrame(
            [
                {"year": 2026, "month": 12, "day": 23, "category": 1, "fenhong": 5.0, "songzhuangu": 10.0, "peigu": 0, "peigujia": 0},
                {"year": 2026, "month": 12, "day": 23, "category": 5, "fenhong": 9.0, "songzhuangu": 9.0},
                {"year": 2025, "month": 6, "day": 1, "category": 1, "fenhong": 3.0, "songzhuangu": 0},
            ]
        )
        body = {"from": "2026-12-15", "to": "2026-12-24", "symbols": ["600001.SH"]}
        app._tcp = _Tcp({9: daily}, xdxr)
        _, out = app.tcp_corp_actions(body)
        self.assertEqual(
            out["items"],
            [{"symbol": "600001.SH", "date": "2026-12-23", "prev_close": 20.0, "cash": 0.5, "bonus": 1.0, "rights": 0.0, "rights_price": 0.0}],
        )
        app._tcp = _Tcp({}, xdxr)
        _, out = app.tcp_corp_actions(body)
        self.assertEqual((out["items"], out["skipped"]), ([], ["600001.SH"]))
        app._tcp = _Tcp({9: daily}, None)
        _, out = app.tcp_corp_actions(body)
        self.assertEqual((out["items"], out["skipped"]), ([], ["600001.SH"]))

    def test_adj_ratio_counts_cash_and_ignores_other_days(self):
        # 10 派 5 元送 10 股：参考价 (20.5 - 0.5) / 2 = 10，比例 2.05。未来的除权不能提前算进来。
        ev = {"category": 1, "peigu": 0, "peigujia": 0}
        xdxr = pd.DataFrame(
            [
                {"year": 2026, "month": 12, "day": 23, "fenhong": 5, "songzhuangu": 10, **ev},
                {"year": 2027, "month": 6, "day": 1, "fenhong": 0, "songzhuangu": 10, **ev},
            ]
        )
        daily = pd.DataFrame([{"datetime": "2026-12-22 15:00", "close": 20.5}, {"datetime": "2026-12-23 15:00", "close": 10.3}])
        app._tcp = _Tcp({9: daily}, xdxr)
        _, out = app.tcp_adj({"date": "2026-12-23", "symbols": ["600001.SH"]})
        self.assertAlmostEqual(out["items"][0]["ratio"], 2.05)
        _, out = app.tcp_adj({"date": "2026-12-24", "symbols": ["600001.SH"]})
        self.assertEqual(out["items"][0]["ratio"], 1.0)
        app._tcp = _Tcp({}, xdxr)
        _, out = app.tcp_adj({"date": "2026-12-23", "symbols": ["600001.SH"]})
        self.assertEqual((out["items"], out["skipped"]), ([], ["600001.SH"]))

    def test_securities_only_a_shares(self):
        app._tcp = types.SimpleNamespace(
            stocks=lambda market: pd.DataFrame(
                [{"code": c, "name": c} for c in (["600001", "510300", "000001", "113001"] if market == 1 else ["000001", "300001", "159915", "399001"])]
            ),
            stock_count=lambda market: 0,
        )
        self.assertEqual([x["symbol"] for x in app.tcp_securities_items()], ["600001.SH", "000001.SZ", "300001.SZ"])


class AkshareTest(unittest.TestCase):
    def use(self, **fns):
        mod = types.ModuleType("akshare")
        for k, v in fns.items():
            setattr(mod, k, v)
        old, gap = sys.modules.get("akshare"), app.GLOBAL_GAP
        sys.modules["akshare"], app.GLOBAL_GAP = mod, 0

        def restore():
            app.GLOBAL_GAP = gap
            if old is None:
                sys.modules.pop("akshare", None)
            else:
                sys.modules["akshare"] = old

        self.addCleanup(restore)

    def test_macro_takes_named_column_and_latest_month(self):
        # 东财这几张表按月份倒序，最后一行是最早一期。
        pmi = pd.DataFrame(
            {
                "月份": ["2026年11月份", "2026年10月份", "2008年01月份"],
                "制造业-指数": [50.2, 49.8, 53.0],
                "制造业-同比增长": [0.4, 0.1, 1.0],
                "非制造业-指数": [51.0, float("nan"), 60.2],
                "非制造业-同比增长": [9.0, 9.0, 9.0],
            }
        )
        self.use(macro_china_pmi=lambda: pmi)
        status, out = app.ak_macro()
        self.assertEqual(status, 200)
        mfg = [x for x in out["items"] if x["code"] == "PMI_MFG"]
        self.assertEqual((mfg[-1]["date"], mfg[-1]["value"]), ("2026-11-01", 50.2))
        self.assertEqual([x["value"] for x in out["items"] if x["code"] == "PMI_SVC"], [60.2, 51.0])

    def test_global_collects_every_index_and_drops_undated_rows(self):
        def hist(symbol):
            if symbol == "恒生指数":
                return pd.DataFrame({"日期": ["bad"], "最新价": [25000.0], "名称": [symbol]})
            return pd.DataFrame({"日期": ["2026-12-22", "2026-12-23"], "最新价": [100.0, 101.0], "名称": [symbol] * 2})

        self.use(
            index_global_hist_em=hist,
            index_us_sox_em=lambda: pd.DataFrame({"日期": ["2026-12-23"], "最新值": [5000.0], "涨跌幅": [1.5]}),
        )
        _, out = app.ak_global()
        codes = {x["code"] for x in out["items"]}
        self.assertTrue({"DJI", "IXIC", "N225", "SOX"} <= codes)
        self.assertNotIn("HSI", codes)
        # 日韩当天那行是盘中价，前几天的收盘每次都要重写。
        n225 = {x["trade_date"]: x.get("pct_chg") for x in out["items"] if x["code"] == "N225"}
        self.assertEqual(sorted(n225), ["2026-12-22", "2026-12-23"])
        self.assertAlmostEqual(n225["2026-12-23"], 1.0)
        self.assertIsNone(n225["2026-12-22"])

    def test_limit_pool_columns_differ_by_pool(self):
        up = pd.DataFrame([{"代码": "600001", "名称": "甲", "最新价": 11.0, "涨跌幅": 10.0, "成交额": 1e8, "封板资金": 5e7, "首次封板时间": "092503", "最后封板时间": "143000", "炸板次数": 2, "连板数": 3}])
        down = pd.DataFrame([{"代码": "000002", "名称": "乙", "最新价": 9.0, "涨跌幅": -10.0, "成交额": 1e8, "封单资金": 8e7, "最后封板时间": "145500", "连续跌停": 2, "开板次数": 1}])
        self.use(stock_zt_pool_em=lambda date: up, stock_zt_pool_dtgc_em=lambda date: down, stock_zt_pool_zbgc_em=lambda date: up)
        _, out = app.ak_limit_pool({"date": ["2026-12-23"], "pool": ["up"]})
        x = out["items"][0]
        self.assertEqual((x["seal_amount"], x["first_seal_at"], x["consecutive"], x["open_count"]), (5e7, "2026-12-23T09:25:03+08:00", 3, 2))
        _, out = app.ak_limit_pool({"date": ["2026-12-23"], "pool": ["down"]})
        x = out["items"][0]
        self.assertEqual((x["seal_amount"], x["consecutive"], x["open_count"], x["first_seal_at"]), (8e7, 2, 1, ""))

    def test_minute_time_is_bar_start(self):
        row = {"开盘": 10.0, "收盘": 10.0, "最高": 10.0, "最低": 10.0, "成交量": 1, "成交额": 1000.0}
        df = pd.DataFrame([{"时间": "2026-12-23 09:30:00", **row}, {"时间": "2026-12-23 09:31:00", **row}, {"时间": "2026-12-23 09:32:00", **row}])
        self.use(stock_zh_a_hist_min_em=lambda **_: df)
        _, out = app.ak_minute({"symbol": ["600001.SH"], "freq": ["1m"]})
        self.assertEqual([b["time"][11:16] for b in out["bars"]], ["09:30", "09:31"])
        self.assertEqual([b["volume"] for b in out["bars"]], [200, 100])


class BaostockUnitTest(unittest.TestCase):
    def test_ratio_to_percent_and_nan(self):
        self.assertAlmostEqual(app._pct("0.155"), 15.5)
        self.assertIsNone(app._pct(""))
        self.assertIsNone(app._f(float("nan")))
        self.assertEqual(app.bar_start(datetime(2026, 12, 23, 9, 35), "5m"), datetime(2026, 12, 23, 9, 30))


if __name__ == "__main__":
    unittest.main()
