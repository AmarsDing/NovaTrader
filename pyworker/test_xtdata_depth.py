"""Unit tests for pyworker.xtdata_depth (5-level depth + call-auction + graceful degradation)."""
from __future__ import annotations

import unittest
from datetime import datetime

from xtdata_depth import SHANGHAI, XtDataDepthSubscriber, compute_orderbook_imbalance, DepthLevel


class FakeXtData:
    def __init__(self, ticks: dict):
        self._ticks = ticks
        self.subscribed = []

    def subscribe_quote(self, sym, period="tick", count=1, callback=None):
        self.subscribed.append(sym)
        return len(self.subscribed)

    def unsubscribe_quote(self, seq):
        pass

    def get_full_tick(self, syms):
        return {s: self._ticks[s] for s in syms if s in self._ticks}


class TestXtDataDepth(unittest.TestCase):
    def test_graceful_degradation_when_xtquant_unavailable(self) -> None:
        sub = XtDataDepthSubscriber(xtdata_module=None)
        # Ensure degraded status when xtquant isn't installed
        if not sub.available:
            st = sub.status()
            self.assertTrue(st["degraded"])
            self.assertEqual(st["degraded_reason"], "xtquant_unavailable")
            sub.subscribe(["600519"])
            sub.poll_once()
            snap = sub.get_snapshot("600519.SH")
            self.assertTrue(snap.degraded)
            self.assertIsNone(snap.obi_top5)
            self.assertIsNone(snap.last)

    def test_five_level_depth_and_call_auction_spoof_tracking(self) -> None:
        fake = FakeXtData(
            {
                "600519.SH": {
                    "lastPrice": 1520.0,
                    "lastClose": 1500.0,
                    "upperLimit": 1650.0,
                    "lowerLimit": 1350.0,
                    "bidPrice": [1520.0, 1519.5, 1519.0, 1518.5, 1518.0],
                    "bidVol": [500, 300, 200, 100, 100],
                    "askPrice": [1520.5, 1521.0, 1521.5, 1522.0, 1522.5],
                    "askVol": [100, 100, 100, 100, 100],
                }
            }
        )
        sub = XtDataDepthSubscriber(xtdata_module=fake)
        self.assertTrue(sub.available)
        sub.subscribe(["600519"])
        n = sub.poll_once()
        self.assertEqual(n, 1)
        compact = sub.get_snapshot("600519.SH").to_compact_ws_depth()
        self.assertFalse(compact["degraded"])
        self.assertEqual(len(compact["bids"]), 5)
        self.assertEqual(len(compact["asks"]), 5)
        self.assertGreater(compact["obi_top5"], 0.4)
        self.assertGreater(compact["wobi"], compact["obi_top5"])

        # Call auction 09:18 (cancelable peak bid1=1000) -> 09:22 (locked bid1=300 => 70% cancel spoof)
        t_918 = datetime(2026, 12, 24, 9, 18, 0, tzinfo=SHANGHAI)
        t_922 = datetime(2026, 12, 24, 9, 22, 0, tzinfo=SHANGHAI)
        t_924 = datetime(2026, 12, 24, 9, 24, 30, tzinfo=SHANGHAI)
        sub.ingest_raw_tick(
            "300750.SZ",
            {"lastPrice": 210.0, "bidPrice": [210.0, 209.8], "bidVol": [1000, 200], "askPrice": [210.0], "askVol": [1000]},
            now=t_918,
        )
        sub.ingest_raw_tick(
            "300750.SZ",
            {"lastPrice": 208.0, "bidPrice": [208.0, 207.9], "bidVol": [300, 50], "askPrice": [208.0], "askVol": [300]},
            now=t_922,
        )
        snap_924 = sub.ingest_raw_tick(
            "300750.SZ",
            {"lastPrice": 212.16, "bidPrice": [212.16, 212.0], "bidVol": [400, 80], "askPrice": [212.16], "askVol": [400]},
            now=t_924,
        )
        self.assertIsNotNone(snap_924.call_auction)
        assert snap_924.call_auction is not None
        self.assertEqual(snap_924.call_auction.phase, "locked")
        self.assertAlmostEqual(snap_924.call_auction.cancel_spoof_ratio or 0.0, 0.6, places=4)
        self.assertAlmostEqual(snap_924.call_auction.price_slope_920_925 or 0.0, 0.02, places=4)

    def test_empty_depth_returns_none_not_zero(self) -> None:
        obi, wobi, ratio = compute_orderbook_imbalance([], [])
        self.assertIsNone(obi)
        self.assertIsNone(wobi)
        self.assertIsNone(ratio)


if __name__ == "__main__":
    unittest.main()
