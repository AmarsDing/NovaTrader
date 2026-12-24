"""Unit tests for MiniQMT gateway callbacks, order/trade queries, /v1/events/poll, and watchdog."""
from __future__ import annotations

import json
import sys
import threading
import types
import unittest
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from novatrader_broker.qmt_gateway import (
    DryRunQMTBackend,
    PROTOCOL,
    QMTError,
    QMTGateway,
    XtQuantBackend,
    make_qmt_http_server,
)
from novatrader_broker.watchdog import (
    QMTWatchdog,
    STATE_DEGRADED,
    STATE_DOWN,
    STATE_HEALTHY,
    STATE_RECONNECTING,
    WatchdogConfig,
    make_http_probe,
)


def _install_fake_xtquant():
    """Install a deterministic in-memory fake xtquant module tree into sys.modules."""
    xtquant = types.ModuleType("xtquant")
    xtconstant = types.ModuleType("xtquant.xtconstant")
    xtconstant.STOCK_BUY = 23
    xtconstant.STOCK_SELL = 24
    xtconstant.FIX_PRICE = 11
    xtconstant.MARKET_PEER_PRICE_FIRST = 44
    xtconstant.MARKET_SH_CONVERT_5_CANCEL = 42
    xtconstant.MARKET_SZ_CONVERT_5_CANCEL = 46
    xtconstant.LATEST_PRICE = 5
    xtconstant.ORDER_UNREPORTED = 48
    xtconstant.ORDER_WAIT_REPORTING = 49
    xtconstant.ORDER_REPORTED = 50
    xtconstant.ORDER_REPORTED_CANCEL = 51
    xtconstant.ORDER_PARTSUCC_CANCEL = 52
    xtconstant.ORDER_PART_CANCEL = 53
    xtconstant.ORDER_CANCELED = 54
    xtconstant.ORDER_PART_SUCC = 55
    xtconstant.ORDER_SUCCEEDED = 56
    xtconstant.ORDER_JUNK = 57

    xttype = types.ModuleType("xtquant.xttype")

    class StockAccount:
        def __init__(self, account_id: str, account_type: str = "STOCK"):
            self.account_id = account_id
            self.account_type = account_type

    xttype.StockAccount = StockAccount

    xttrader = types.ModuleType("xtquant.xttrader")

    class XtQuantTraderCallback:
        pass

    class FakeTrader:
        last_instance = None

        def __init__(self, userdata_path: str, session_id: int):
            self.userdata_path = userdata_path
            self.session_id = session_id
            self.callback = None
            self.connected = False
            self.orders_return: list | None = []
            self.trades_return: list | None = []
            self.positions_return: list | None = []
            self.asset_return = types.SimpleNamespace(total_asset=500000.0, cash=300000.0, frozen_cash=10000.0)
            self._next_oid = 100
            FakeTrader.last_instance = self

        def register_callback(self, cb):
            self.callback = cb

        def start(self):
            pass

        def stop(self):
            self.connected = False

        def connect(self):
            self.connected = True
            return 0

        def subscribe(self, _account):
            return 0

        def order_stock(self, _account, _sym, _side, _vol, _pt, _px, _strat, _remark):
            self._next_oid += 1
            return self._next_oid

        def cancel_order_stock(self, _account, _oid):
            return 0

        def query_stock_asset(self, _account):
            return self.asset_return

        def query_stock_positions(self, _account):
            return self.positions_return

        def query_stock_orders(self, _account, cancelable_only: bool = False):
            return self.orders_return

        def query_stock_trades(self, _account):
            return self.trades_return

    xttrader.XtQuantTrader = FakeTrader
    xttrader.XtQuantTraderCallback = XtQuantTraderCallback
    xtquant.xtconstant = xtconstant
    xtquant.xttype = xttype
    xtquant.xttrader = xttrader

    saved = {k: sys.modules.get(k) for k in ("xtquant", "xtquant.xtconstant", "xtquant.xttype", "xtquant.xttrader")}
    sys.modules["xtquant"] = xtquant
    sys.modules["xtquant.xtconstant"] = xtconstant
    sys.modules["xtquant.xttype"] = xttype
    sys.modules["xtquant.xttrader"] = xttrader

    def _restore():
        for k, v in saved.items():
            if v is None:
                sys.modules.pop(k, None)
            else:
                sys.modules[k] = v

    return FakeTrader, xtconstant, _restore


class XtQuantBackendTests(unittest.TestCase):
    def setUp(self):
        self.FakeTrader, self.xtc, self._restore = _install_fake_xtquant()

    def tearDown(self):
        self._restore()

    def test_callbacks_are_non_blocking_and_pollable(self):
        backend = XtQuantBackend("C:/qmt/userdata_mini", "ACC_XT_01", session_id=101, event_buffer_size=32)
        trader = self.FakeTrader.last_instance
        cb = trader.callback

        cb.on_stock_order(
            types.SimpleNamespace(
                order_id=9001,
                order_remark="cid-1",
                stock_code="600519.SH",
                order_type=self.xtc.STOCK_BUY,
                price=1500.0,
                order_volume=100,
                traded_volume=100,
                traded_price=1499.5,
                order_status=self.xtc.ORDER_SUCCEEDED,
                status_msg="filled",
            )
        )
        cb.on_stock_trade(
            types.SimpleNamespace(
                traded_id="EX-9001",
                order_id=9001,
                order_remark="cid-1",
                stock_code="600519.SH",
                order_type=self.xtc.STOCK_BUY,
                traded_volume=100,
                traded_price=1499.5,
                traded_amount=149950.0,
                traded_time=1761093601,
            )
        )
        cb.on_order_error(types.SimpleNamespace(order_id=9002, order_remark="cid-2", error_id=-1, error_msg="price cage"))
        cb.on_cancel_error(types.SimpleNamespace(order_id=9001, order_remark="cid-1", error_id=-2, error_msg="already filled"))
        cb.on_disconnected()
        self.assertFalse(backend.is_connected())
        cb.on_connected()
        self.assertTrue(backend.is_connected())

        polled = backend.poll_events(since_seq=0, limit=50)
        types_seen = [ev["type"] for ev in polled["events"]]
        self.assertEqual(types_seen, ["order", "trade", "order_error", "cancel_error", "disconnected", "connected"])
        self.assertEqual(polled["events"][0]["payload"]["state"], "FILLED")
        self.assertEqual(polled["events"][1]["payload"]["exec_id"], "EX-9001")
        self.assertEqual(polled["events"][2]["payload"]["error_msg"], "price cage")
        self.assertEqual(polled["events"][3]["payload"]["error_msg"], "already filled")

        # Overflowing the ring buffer must never block or raise; dropped counter tracks evictions.
        for i in range(64):
            cb.on_order_error(types.SimpleNamespace(order_id=i, order_remark=f"ov-{i}", error_id=i, error_msg="burst"))
        after = backend.poll_events(since_seq=polled["next_seq"], limit=100)
        self.assertGreater(after["dropped"], 0)
        self.assertLessEqual(len(after["events"]), 32)

    def test_real_query_orders_trades_and_fail_closed_on_none(self):
        backend = XtQuantBackend("C:/qmt/userdata_mini", "ACC_XT_01", session_id=102)
        trader = self.FakeTrader.last_instance
        trader.positions_return = [
            types.SimpleNamespace(stock_code="600519.SH", volume=100, can_use_volume=100, open_price=1500.0)
        ]
        trader.orders_return = [
            types.SimpleNamespace(
                order_id=5001,
                order_remark="cid-open-1",
                stock_code="600519.SH",
                order_type=self.xtc.STOCK_BUY,
                price=1500.0,
                order_volume=100,
                traded_volume=0,
                traded_price=0.0,
                order_status=self.xtc.ORDER_REPORTED,
                status_msg="reported",
            )
        ]
        trader.trades_return = [
            types.SimpleNamespace(
                traded_id="TR-5001",
                order_id=5001,
                order_remark="cid-open-1",
                stock_code="600519.SH",
                order_type=self.xtc.STOCK_BUY,
                traded_volume=100,
                traded_price=1500.0,
                traded_amount=150000.0,
                traded_time=1761093605,
            )
        ]

        snap = backend.query_snapshot()
        self.assertEqual(len(snap["orders"]), 1)
        self.assertEqual(snap["orders"][0]["client_id"], "cid-open-1")
        self.assertEqual(snap["orders"][0]["state"], "ACKNOWLEDGED")
        self.assertEqual(len(snap["trades"]), 1)
        self.assertEqual(snap["trades"][0]["exec_id"], "TR-5001")

        # Fail-closed when broker returns None for orders or trades ("没取到 != 0")
        trader.orders_return = None
        with self.assertRaisesRegex(QMTError, "ORDERS_UNAVAILABLE"):
            backend.query_snapshot()

        trader.orders_return = []
        trader.trades_return = None
        with self.assertRaisesRegex(QMTError, "TRADES_UNAVAILABLE"):
            backend.query_snapshot()

    def test_xtquant_cancel_returns_cancelling_until_terminal_confirmed(self):
        backend = XtQuantBackend("C:/qmt/userdata_mini", "ACC_XT_01", session_id=103)
        trader = self.FakeTrader.last_instance
        gw = QMTGateway("ACC_XT_01", backend, mode="LIVE")

        sub = gw.submit({
            "client_id": "xt-can-1",
            "symbol": "600519.SH",
            "side": "buy",
            "price": "1500.00",
            "volume": 100,
        })
        self.assertEqual(sub["state"], "ACKNOWLEDGED")

        # Asynchronous XtQuant cancel must transition to CANCELLING (not terminal CANCELLED)
        can = gw.cancel("xt-can-1")
        self.assertTrue(can["cancelled"])
        self.assertEqual(can["state"], "CANCELLING")

        # Only once broker reports ORDER_CANCELED does query() confirm terminal CANCELLED
        trader.orders_return = [
            types.SimpleNamespace(
                order_id=int(sub["broker_order_id"]),
                order_remark="xt-can-1",
                stock_code="600519.SH",
                order_type=self.xtc.STOCK_BUY,
                price=1500.0,
                order_volume=100,
                traded_volume=0,
                traded_price=0.0,
                order_status=self.xtc.ORDER_CANCELED,
                status_msg="canceled",
            )
        ]
        confirmed = gw.query("xt-can-1")
        self.assertEqual(confirmed["state"], "CANCELLED")


class QMTGatewayHTTPAndWatchdogTests(unittest.TestCase):
    def setUp(self):
        self.backend = DryRunQMTBackend("QMT_HTTP_01")
        self.gw = QMTGateway("QMT_HTTP_01", self.backend, mode="SIM")
        self.server = make_qmt_http_server(self.gw, host="127.0.0.1", port=0, token="secret-tok")
        self.port = self.server.server_address[1]
        self.base = f"http://127.0.0.1:{self.port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()

    def _req(self, method: str, path: str, body: dict | None = None, token: str = "secret-tok"):
        data = json.dumps(body).encode("utf-8") if body is not None else None
        headers = {
            "X-NT-Protocol": PROTOCOL,
            "X-NT-Account": "QMT_HTTP_01",
            "Authorization": f"Bearer {token}",
        }
        if data is not None:
            headers["Content-Type"] = "application/json"
        req = Request(self.base + path, data=data, headers=headers, method=method)
        with urlopen(req, timeout=3.0) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))

    def test_http_orders_trades_and_events_poll(self):
        code, sub = self._req(
            "POST",
            "/v1/qmt/orders",
            {
                "order": {
                    "client_id": "ord-http-1",
                    "symbol": "000001.SZ",
                    "side": "buy",
                    "price": "10.50",
                    "volume": 200,
                    "price_type": "limit",
                }
            },
        )
        self.assertEqual(code, 200)
        self.assertEqual(sub["payload"]["state"], "ACKNOWLEDGED")

        # Simulate partial fill and verify /v1/qmt/orders & /v1/events/poll reflect it.
        self.backend.simulate_fill("ord-http-1", 100, 10.50, exec_id="EX-1")

        _, listed = self._req("GET", "/v1/qmt/orders")
        self.assertEqual(len(listed["payload"]["orders"]), 1)
        self.assertEqual(listed["payload"]["orders"][0]["state"], "PARTIAL")
        self.assertEqual(listed["payload"]["orders"][0]["filled_volume"], 100)
        self.assertEqual(len(listed["payload"]["trades"]), 1)
        self.assertEqual(listed["payload"]["trades"][0]["exec_id"], "EX-1")

        _, polled = self._req("GET", "/v1/events/poll?since_seq=0&limit=50")
        ev_types = [e["type"] for e in polled["payload"]["events"]]
        self.assertEqual(ev_types, ["order", "trade", "order"])
        next_seq = polled["payload"]["next_seq"]

        # Subsequent poll from next_seq returns empty without losing cursor.
        _, empty_poll = self._req("GET", f"/v1/events/poll?since_seq={next_seq}&limit=50")
        self.assertEqual(empty_poll["payload"]["events"], [])
        self.assertEqual(empty_poll["payload"]["next_seq"], next_seq)

        # Bad auth must fail 401.
        with self.assertRaises(HTTPError) as ctx:
            self._req("GET", "/v1/qmt/health", token="wrong")
        self.assertEqual(ctx.exception.code, 401)

    def test_watchdog_http_probe_and_reconnect_backoff(self):
        http_probe = make_http_probe(self.base, "QMT_HTTP_01", token="secret-tok", timeout_sec=2.0)
        ok, err, payload = http_probe()
        self.assertTrue(ok, err)
        self.assertTrue(payload["connected"])

        # Test backoff & state transitions using an injectable clock.
        now = [1000.0]
        reconnect_results = [False, True]
        transitions: list[tuple[str, str]] = []

        def fake_reconnect() -> bool:
            res = reconnect_results.pop(0)
            if res:
                self.backend.connected = True
            return res

        wd = QMTWatchdog(
            probe_fn=lambda: (self.backend.is_connected(), "" if self.backend.is_connected() else "disconnected", {}),
            reconnect_fn=fake_reconnect,
            config=WatchdogConfig(
                probe_interval_sec=1.0,
                fail_threshold=2,
                min_backoff_sec=5.0,
                max_backoff_sec=30.0,
                backoff_multiplier=2.0,
            ),
            on_state_change=lambda old, new, _st: transitions.append((old, new)),
            clock=lambda: now[0],
        )

        # Initial healthy probe
        st = wd.probe_once()
        self.assertEqual(st.state, STATE_HEALTHY)

        # Disconnect -> first failure triggers immediate reconnect (fails) -> DEGRADED with 10s next backoff
        self.backend.connected = False
        st = wd.probe_once()
        self.assertEqual(st.state, STATE_DEGRADED)
        self.assertEqual(st.reconnect_attempts, 1)
        self.assertEqual(st.next_backoff_sec, 10.0)

        # Probe before backoff expires -> hits fail_threshold -> DOWN, no second reconnect yet
        now[0] += 2.0
        st = wd.probe_once()
        self.assertEqual(st.state, STATE_DOWN)
        self.assertEqual(st.reconnect_attempts, 1)

        # Probe after backoff expires -> second reconnect succeeds -> HEALTHY
        now[0] += 5.0
        st = wd.probe_once()
        self.assertEqual(st.state, STATE_HEALTHY)
        self.assertEqual(st.reconnect_attempts, 2)
        self.assertEqual(st.reconnect_successes, 1)
        self.assertIn((STATE_HEALTHY, STATE_DEGRADED), transitions)
        self.assertIn((STATE_DEGRADED, STATE_RECONNECTING), transitions)
        self.assertIn((STATE_RECONNECTING, STATE_HEALTHY), transitions)


if __name__ == "__main__":
    unittest.main()
