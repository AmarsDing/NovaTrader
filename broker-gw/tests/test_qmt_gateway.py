import tempfile
import unittest
from pathlib import Path

from novatrader_broker.qmt_gateway import DryRunQMTBackend, PROTOCOL, QMTError, QMTGateway, XtQuantBackend, validate_order


class QMTGatewayTests(unittest.TestCase):
    def setUp(self):
        self.backend = DryRunQMTBackend("QMT_ACC_01")
        self.gw = QMTGateway("QMT_ACC_01", self.backend, mode="SIM")

    def test_submit_idempotency_conflict_and_bse_support(self):
        order = {
            "client_id": "bj-001",
            "symbol": "830799.BJ",
            "side": "buy",
            "price": "15.20",
            "volume": 105,
            "price_type": "opponent",
        }
        first = self.gw.submit(order)
        self.assertEqual(first["state"], "ACKNOWLEDGED")
        self.assertFalse(first["duplicate"])
        self.assertTrue(first["broker_ack"])

        again = self.gw.submit(order)
        self.assertTrue(again["duplicate"])
        self.assertEqual(again["broker_order_id"], first["broker_order_id"])

        with self.assertRaisesRegex(QMTError, "IDENTITY_CONFLICT"):
            self.gw.submit({**order, "volume": 200})

    def test_cancel_health_and_snapshot(self):
        h = self.gw.health()
        self.assertEqual(h["protocol"], PROTOCOL)
        self.assertTrue(h["connected"])
        self.assertFalse(h["can_open_live"])

        self.gw.submit({
            "client_id": "sh-001",
            "symbol": "600519.SH",
            "side": "buy",
            "price": "1500.00",
            "volume": 100,
            "price_type": "best5_cancel",
        })
        cancelled = self.gw.cancel("sh-001")
        self.assertTrue(cancelled["cancelled"])
        self.assertEqual(self.gw.query("sh-001")["state"], "CANCELLED")
        snap = self.gw.snapshot()
        self.assertEqual(snap["account_id"], "QMT_ACC_01")

    def test_disconnected_terminal_fails_closed(self):
        self.backend.connected = False
        with self.assertRaisesRegex(QMTError, "TRANSPORT_UNAVAILABLE_QUERY_ONLY"):
            self.gw.submit({
                "client_id": "sz-001",
                "symbol": "000001.SZ",
                "side": "buy",
                "price": "10.00",
                "volume": 100,
            })

    def test_xtquant_cancel_guards_non_numeric_broker_order_id(self):
        # Construct an uninitialized XtQuantBackend shell to test cancel_order guard directly
        dummy = XtQuantBackend.__new__(XtQuantBackend)
        dummy._account = object()
        dummy._trader = type("T", (), {"cancel_order_stock": lambda self, _a, oid: 0 if oid == 123 else -1})()
        for bad_id in ("", "   ", "abc", "qmt-1", "-5", "0", "\u00b2", "\u0661\u0662\u0663"):
            with self.subTest(bad_id=bad_id), self.assertRaisesRegex(QMTError, "INVALID_BROKER_ORDER_ID"):
                dummy.cancel_order("cid-1", bad_id)
        self.assertTrue(dummy.cancel_order("cid-1", "123"))

    def test_cancel_does_not_regress_terminal_order_on_async_backend(self):
        class AsyncStubBackend:
            synchronous_cancel = False

            def __init__(self):
                self.cancel_calls = 0

            def is_connected(self):
                return True

            def submit_order(self, order):
                return {**order, "broker_order_id": "555", "state": "ACKNOWLEDGED", "broker_ack": True}

            def cancel_order(self, _cid, _oid):
                self.cancel_calls += 1
                return True

        stub = AsyncStubBackend()
        gw = QMTGateway("QMT_ACC_01", stub, mode="LIVE")
        gw.submit({
            "client_id": "term-001", "symbol": "600519.SH", "side": "buy",
            "price": "1500.00", "volume": 100,
        })
        for terminal in ("FILLED", "CANCELLED", "REJECTED"):
            gw._receipts["term-001"]["state"] = terminal
            res = gw.cancel("term-001")
            self.assertFalse(res["cancelled"])
            self.assertEqual(res["state"], terminal)
        self.assertEqual(stub.cancel_calls, 0)

    def test_price_cage_ignores_non_finite_or_bool_ref_prices(self):
        self.backend.reference_prices["600519.SH"] = {
            "bid1": True,
            "ask1": float("inf"),
            "last": float("nan"),
            "prev_close": 100.0,
            "limit_up": float("inf"),
            "limit_down": False,
        }
        # Should fall back cleanly to prev_close=100.0 without crashing with InvalidOperation
        ok = self.gw.submit({
            "client_id": "ref-ok", "symbol": "600519.SH", "side": "buy",
            "price": "101.00", "volume": 100, "price_type": "limit",
        })
        self.assertEqual(ok["state"], "ACKNOWLEDGED")
        with self.assertRaisesRegex(QMTError, "PRICE_CAGE_VIOLATION"):
            self.gw.submit({
                "client_id": "ref-bad", "symbol": "600519.SH", "side": "buy",
                "price": "105.00", "volume": 100, "price_type": "limit",
            })

    def test_health_can_open_live_requires_zero_transport_unknown(self):
        live_gw = QMTGateway("QMT_ACC_01", self.backend, mode="LIVE")
        self.assertTrue(live_gw.health()["can_open_live"])
        # Inject an UNKNOWN receipt -> can_open_live MUST turn False!
        live_gw._receipts["unk-1"] = {"client_id": "unk-1", "state": "UNKNOWN"}
        h = live_gw.health()
        self.assertEqual(h["transport_unknown"], 1)
        self.assertFalse(h["can_open_live"])

    def test_validate_order_ashare_buy_lots_etf_ticks_and_price_cage(self):
        # Illegal A-share buy lots MUST be rejected
        for bad in (
            {"symbol": "600519.SH", "volume": 1},     # main board < 100
            {"symbol": "600519.SH", "volume": 150},   # main board not multiple of 100
            {"symbol": "688981.SH", "volume": 100},   # STAR < 200
            {"symbol": "830799.BJ", "volume": 50},    # BJ < 100
        ):
            with self.subTest(bad=bad), self.assertRaisesRegex(QMTError, "INVALID_LOT_SIZE"):
                validate_order({
                    "client_id": "lot-bad", "side": "buy", "price": "10.00", **bad,
                })

        # Legal lots: STAR 201, ETF 0.001 tick, non-limit market with price=0
        star_ok = validate_order({
            "client_id": "star-ok", "symbol": "688981.SH", "side": "buy", "price": "50.00", "volume": 201,
        })
        self.assertEqual(star_ok["volume"], 201)
        etf_ok = validate_order({
            "client_id": "etf-ok", "symbol": "510300.SH", "side": "buy", "price": "3.851", "volume": 1000,
        })
        self.assertEqual(etf_ok["price"], "3.851")
        mkt_ok = validate_order({
            "client_id": "mkt-ok", "symbol": "600519.SH", "side": "sell", "price": "0", "volume": 100, "price_type": "best5_cancel",
        })
        self.assertEqual(mkt_ok["price_type"], "best5_cancel")

        # DryRunQMTBackend price-cage validation (STAR strictly ±2%, 0 floor ticks)
        self.backend.reference_prices["688981.SH"] = {"bid1": 10.01, "ask1": 10.01, "limit_up": 12.01, "limit_down": 8.01}
        with self.assertRaisesRegex(QMTError, "PRICE_CAGE_VIOLATION"):
            self.gw.submit({
                "client_id": "cage-bad-sell", "symbol": "688981.SH", "side": "sell",
                "price": "9.80", "volume": 200, "price_type": "limit",
            })
        ok_sell = self.gw.submit({
            "client_id": "cage-ok-sell", "symbol": "688981.SH", "side": "sell",
            "price": "9.81", "volume": 200, "price_type": "limit",
        })
        self.assertEqual(ok_sell["state"], "ACKNOWLEDGED")


class ClientIdentityTest(unittest.TestCase):
    """The terminal's order_remark must not be trusted as our order identity."""

    ORDER = {"client_id": "3f6c1a52-8d0b-4f4e-9a57-0b7f6f2f9e11", "symbol": "600519.SH", "side": "sell", "price": 10.0, "volume": 100}

    def test_truncated_remark_is_mapped_back(self):
        backend = DryRunQMTBackend("A1")
        gw = QMTGateway("A1", backend)
        cid = self.ORDER["client_id"]
        gw.submit(self.ORDER)
        backend.simulate_fill(cid, 100, 10.0)
        backend.orders[cid]["client_id"] = cid[:24]
        backend.trades[-1]["client_id"] = cid[:24]
        snap = gw.snapshot()
        self.assertEqual([cid], [o["client_id"] for o in snap["orders"]])
        self.assertEqual([cid], [t["client_id"] for t in snap["trades"]])

    def test_crash_after_send_leaves_query_only_receipt(self):
        class Crashing(DryRunQMTBackend):
            def submit_order(self, order):
                super().submit_order(order)
                raise RuntimeError("process died after order_stock")

        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / "state.json"
            with self.assertRaises(QMTError):
                QMTGateway("A1", Crashing("A1"), state_path=path).submit(self.ORDER)
            backend = DryRunQMTBackend("A1")
            again = QMTGateway("A1", backend, state_path=path).submit(self.ORDER)
        self.assertTrue(again["duplicate"])
        self.assertEqual("UNKNOWN", again["state"])
        self.assertEqual({}, backend.orders)


if __name__ == "__main__":
    unittest.main()
