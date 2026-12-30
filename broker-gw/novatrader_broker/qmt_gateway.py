"""MiniQMT (xtquant) multi-channel broker gateway adapter.

Supports Shanghai (.SH), Shenzhen (.SZ), and Beijing (.BJ) equities with
limit, opponent-best, best-5-cancel, and market order types. Enforces strict
client_id idempotency, non-blocking callback event queuing, real order/trade
queries, and fail-closed semantics on missing broker data.
"""
from __future__ import annotations

from collections import deque
from decimal import Decimal, InvalidOperation
import hashlib
import hmac
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import re
import threading
import time
from typing import Any
from urllib.parse import parse_qs, unquote, urlsplit

PROTOCOL = "novatrader-qmt-v1"
PRICE_TYPES = {"limit", "opponent", "best5_cancel", "market"}
SYMBOL_RE = re.compile(r"^([0-9]{6})\.(SH|SZ|BJ)$")
ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:#-]{0,95}$")
ACCOUNT_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")
DEFAULT_EVENT_BUFFER_SIZE = 4096


class QMTError(ValueError):
    """Bounded error code for the MiniQMT gateway."""


class _EventBuffer:
    """Thread-safe, non-blocking bounded event queue with cursor polling.

    Designed for xtquant C++ callback threads: push() never blocks on I/O,
    never waits for consumers, and drops the oldest entry if full so the
    broker SDK thread can never deadlock.
    """

    def __init__(self, maxsize: int = DEFAULT_EVENT_BUFFER_SIZE):
        self._maxsize = max(16, int(maxsize))
        self._lock = threading.Lock()
        self._buf: deque[dict[str, Any]] = deque(maxlen=self._maxsize)
        self._seq = 0
        self._dropped = 0

    def push(self, event_type: str, payload: dict[str, Any]) -> dict[str, Any]:
        with self._lock:
            if len(self._buf) >= self._maxsize:
                self._dropped += 1
            self._seq += 1
            ev = {
                "seq": self._seq,
                "type": event_type,
                "ts": time.time(),
                "payload": payload,
            }
            self._buf.append(ev)
            return ev

    def latest_seq(self) -> int:
        with self._lock:
            return self._seq

    def poll(self, since_seq: int = 0, limit: int = 200) -> dict[str, Any]:
        since = max(0, int(since_seq))
        cap = max(1, min(1000, int(limit)))
        with self._lock:
            matched: list[dict[str, Any]] = []
            for ev in self._buf:
                if ev["seq"] > since:
                    matched.append(dict(ev))
                    if len(matched) >= cap:
                        break
            next_seq = matched[-1]["seq"] if matched else max(since, self._seq)
            return {
                "events": matched,
                "next_seq": next_seq,
                "dropped": self._dropped,
            }


def normalize_symbol(raw: str) -> str:
    if not isinstance(raw, str):
        raise QMTError("INVALID_SYMBOL")
    s = raw.strip().upper()
    if not SYMBOL_RE.fullmatch(s):
        raise QMTError("INVALID_SYMBOL")
    return s


def _tick_size_for_symbol(sym: str) -> Decimal:
    """Return instrument tick size: 0.001 for ETFs/CBs, 0.01 for equities."""
    code, market = sym.split(".", 1)
    if market == "SH":
        if code.startswith(("50", "51", "52", "56", "58", "110", "111", "113", "118")):
            return Decimal("0.001")
    elif market == "SZ":
        if code.startswith(("15", "16", "18", "123", "127", "128")):
            return Decimal("0.001")
    return Decimal("0.01")


def _validate_buy_lot(sym: str, vol: int) -> None:
    """Enforce A-share buy lot rules: STAR >= 200 (1-share step), BJ >= 100 (1-share step),
    Main/ChiNext/ETF/CB >= 100 and multiples of 100."""
    code, market = sym.split(".", 1)
    if market == "SH" and code.startswith(("688", "689")):
        if vol < 200:
            raise QMTError("INVALID_LOT_SIZE")
        return
    if market == "BJ":
        if vol < 100:
            raise QMTError("INVALID_LOT_SIZE")
        return
    if vol < 100 or vol % 100 != 0:
        raise QMTError("INVALID_LOT_SIZE")


def _positive_decimal(raw: Any) -> Decimal | None:
    if raw is None or isinstance(raw, bool):
        return None
    try:
        d = Decimal(str(raw))
    except (InvalidOperation, ValueError):
        return None
    if not d.is_finite() or d <= 0:
        return None
    return d


def _check_price_cage(sym: str, side: str, px: Decimal, ref: dict[str, Any]) -> None:
    """Validate limit price against A-share dynamic price cage & daily limits."""
    tick = _tick_size_for_symbol(sym)
    code, market = sym.split(".", 1)
    order_keys = ("bid1", "ask1", "last", "prev_close") if side == "sell" else ("ask1", "bid1", "last", "prev_close")
    bench_raw = None
    for k in order_keys:
        cand = _positive_decimal(ref.get(k))
        if cand is not None:
            bench_raw = cand
            break
    if bench_raw is not None:
        scale = int((Decimal("1") / tick).to_integral_value())
        bench_u = int((bench_raw * scale).to_integral_value())
        pct_bps = 500 if market == "BJ" else 200
        floor_ticks = 0 if (market == "SH" and code.startswith(("688", "689"))) else 10
        px_u = int((px * scale).to_integral_value())
        if side == "buy":
            max_u = max(bench_u * (10000 + pct_bps) // 10000, bench_u + floor_ticks)
            if px_u > max_u:
                raise QMTError("PRICE_CAGE_VIOLATION")
        else:
            min_u = min((bench_u * (10000 - pct_bps) + 9999) // 10000, bench_u - floor_ticks)
            min_u = max(1, min_u)
            if px_u < min_u:
                raise QMTError("PRICE_CAGE_VIOLATION")
    limit_up = _positive_decimal(ref.get("limit_up"))
    if limit_up is not None and px > limit_up:
        raise QMTError("PRICE_LIMIT_VIOLATION")
    limit_down = _positive_decimal(ref.get("limit_down"))
    if limit_down is not None and px < limit_down:
        raise QMTError("PRICE_LIMIT_VIOLATION")


def validate_order(value: Any) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise QMTError("INVALID_ORDER_FIELDS")
    required = {"client_id", "symbol", "side", "price", "volume"}
    allowed = required | {"price_type"}
    if not required.issubset(value.keys()) or not set(value.keys()).issubset(allowed):
        raise QMTError("INVALID_ORDER_FIELDS")
    cid = value["client_id"]
    if not isinstance(cid, str) or not ID_RE.fullmatch(cid):
        raise QMTError("INVALID_CLIENT_ID")
    sym = normalize_symbol(value["symbol"])
    side = value["side"]
    if side not in {"buy", "sell"}:
        raise QMTError("INVALID_SIDE")
    price_type = value.get("price_type") or "limit"
    if price_type not in PRICE_TYPES:
        raise QMTError("INVALID_PRICE_TYPE")
    try:
        px = Decimal(str(value["price"]))
    except (InvalidOperation, ValueError):
        raise QMTError("INVALID_PRICE") from None
    if not px.is_finite() or px < 0 or px > Decimal("1000000"):
        raise QMTError("INVALID_PRICE")
    tick = _tick_size_for_symbol(sym)
    tick_scale = Decimal("1") / tick
    if price_type == "limit":
        if px <= 0 or px * tick_scale != (px * tick_scale).to_integral_value():
            raise QMTError("INVALID_PRICE_TICK")
    elif px > 0 and px * tick_scale != (px * tick_scale).to_integral_value():
        raise QMTError("INVALID_PRICE_TICK")
    vol = value["volume"]
    if isinstance(vol, bool) or not isinstance(vol, int) or vol <= 0 or vol > 1_000_000_000:
        raise QMTError("INVALID_QUANTITY")
    if side == "buy":
        _validate_buy_lot(sym, vol)
    decimals = 3 if tick == Decimal("0.001") else 2
    return {
        "client_id": cid,
        "symbol": sym,
        "side": side,
        "price": f"{px:.{decimals}f}",
        "volume": vol,
        "price_type": price_type,
    }


def _request_fingerprint(order: dict[str, Any]) -> str:
    raw = json.dumps(order, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


class DryRunQMTBackend:
    """In-memory deterministic MiniQMT backend for integration tests & dry-run."""

    synchronous_cancel = True

    def __init__(self, account_id: str, cash: float = 1_000_000.0, *, event_buffer_size: int = DEFAULT_EVENT_BUFFER_SIZE):
        self.account_id = account_id
        self.cash = cash
        self.frozen = 0.0
        self.positions: dict[str, dict[str, Any]] = {}
        self.orders: dict[str, dict[str, Any]] = {}
        self.trades: list[dict[str, Any]] = []
        self.reference_prices: dict[str, dict[str, Any]] = {}
        self.connected = True
        self._seq = 0
        self._trade_seq = 0
        self._events = _EventBuffer(maxsize=event_buffer_size)

    def is_connected(self) -> bool:
        return self.connected

    def reconnect(self) -> bool:
        self.connected = True
        self._events.push("connected", {"account_id": self.account_id})
        return True

    def submit_order(self, order: dict[str, Any]) -> dict[str, Any]:
        validated = validate_order(order)
        ref = self.reference_prices.get(validated["symbol"])
        if ref is not None and Decimal(validated["price"]) > 0:
            _check_price_cage(validated["symbol"], validated["side"], Decimal(validated["price"]), ref)
        self._seq += 1
        oid = f"qmt-{self._seq}"
        rec = {
            "client_id": validated["client_id"],
            "broker_order_id": oid,
            "symbol": validated["symbol"],
            "side": validated["side"],
            "price": float(validated["price"]),
            "volume": validated["volume"],
            "price_type": validated["price_type"],
            "state": "ACKNOWLEDGED",
            "broker_ack": True,
            "filled_volume": 0,
            "filled_amount": 0.0,
        }
        self.orders[validated["client_id"]] = rec
        self._events.push("order", dict(rec))
        return dict(rec)

    def cancel_order(self, client_id: str, broker_order_id: str) -> bool:
        rec = self.orders.get(client_id)
        if not rec or rec["broker_order_id"] != broker_order_id:
            return False
        if rec["state"] in {"FILLED", "CANCELLED", "REJECTED"}:
            return False
        rec["state"] = "CANCELLED"
        self._events.push("order", dict(rec))
        return True

    def simulate_fill(
        self,
        client_id: str,
        volume: int,
        price: float,
        exec_id: str | None = None,
    ) -> dict[str, Any]:
        rec = self.orders.get(client_id)
        if not rec:
            raise QMTError("UNKNOWN_ORDER")
        if volume <= 0 or rec["filled_volume"] + volume > rec["volume"]:
            raise QMTError("INVALID_FILL_VOLUME")
        self._trade_seq += 1
        eid = exec_id or f"trd-{self._trade_seq}"
        amt = round(float(price) * int(volume), 4)
        rec["filled_volume"] += int(volume)
        rec["filled_amount"] = round(rec["filled_amount"] + amt, 4)
        rec["state"] = "FILLED" if rec["filled_volume"] >= rec["volume"] else "PARTIAL"
        trade = {
            "exec_id": eid,
            "client_id": client_id,
            "broker_order_id": rec["broker_order_id"],
            "symbol": rec["symbol"],
            "side": rec["side"],
            "volume": int(volume),
            "price": float(price),
            "amount": amt,
            "traded_time": time.time(),
        }
        self.trades.append(trade)
        self._events.push("trade", dict(trade))
        self._events.push("order", dict(rec))
        return trade

    def simulate_order_error(self, client_id: str, error_id: int, error_msg: str) -> None:
        rec = self.orders.get(client_id)
        oid = rec["broker_order_id"] if rec else ""
        if rec:
            rec["state"] = "REJECTED"
            rec["reason"] = error_msg
        self._events.push(
            "order_error",
            {
                "client_id": client_id,
                "broker_order_id": oid,
                "error_id": int(error_id),
                "error_msg": str(error_msg),
            },
        )

    def simulate_cancel_error(self, client_id: str, error_id: int, error_msg: str) -> None:
        rec = self.orders.get(client_id)
        oid = rec["broker_order_id"] if rec else ""
        self._events.push(
            "cancel_error",
            {
                "client_id": client_id,
                "broker_order_id": oid,
                "error_id": int(error_id),
                "error_msg": str(error_msg),
            },
        )

    def query_orders(self) -> list[dict[str, Any]]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        return [dict(o) for o in self.orders.values()]

    def query_trades(self) -> list[dict[str, Any]]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        return [dict(t) for t in self.trades]

    def poll_events(self, since_seq: int = 0, limit: int = 200) -> dict[str, Any]:
        return self._events.poll(since_seq=since_seq, limit=limit)

    def latest_event_seq(self) -> int:
        return self._events.latest_seq()

    def query_snapshot(self) -> dict[str, Any]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        return {
            "account_id": self.account_id,
            "balance": self.cash + self.frozen,
            "available": self.cash,
            "frozen": self.frozen,
            "positions": list(self.positions.values()),
            "orders": self.query_orders(),
            "trades": self.query_trades(),
            "observed_at": time.time(),
        }


class XtQuantBackend:
    """Real Windows MiniQMT adapter backed by xtquant.xttrader.XtQuantTrader."""

    # cancel_order_stock==0 only acknowledges async cancel submission; terminal CANCELLED
    # must be confirmed by on_stock_order / query_stock_orders.
    synchronous_cancel = False

    def __init__(
        self,
        userdata_path: str,
        account_id: str,
        session_id: int | None = None,
        *,
        event_buffer_size: int = DEFAULT_EVENT_BUFFER_SIZE,
    ):
        try:
            from xtquant.xttrader import XtQuantTrader, XtQuantTraderCallback  # type: ignore
            from xtquant.xttype import StockAccount  # type: ignore
            from xtquant import xtconstant  # type: ignore
        except ImportError as exc:
            raise QMTError("XTQUANT_NOT_INSTALLED") from exc
        self._xtconstant = xtconstant
        self._userdata_path = userdata_path
        self._connected = False
        self._events = _EventBuffer(maxsize=event_buffer_size)
        self._order_cache: dict[str, dict[str, Any]] = {}
        self._cache_lock = threading.Lock()
        backend_ref = self

        class _Callback(XtQuantTraderCallback):
            def on_disconnected(self) -> None:
                backend_ref._connected = False
                backend_ref._events.push("disconnected", {"account_id": account_id})

            def on_connected(self) -> None:
                backend_ref._connected = True
                backend_ref._events.push("connected", {"account_id": account_id})

            def on_stock_order(self, order: Any) -> None:
                try:
                    rec = backend_ref._normalize_order(order)
                    cid = rec.get("client_id") or rec.get("broker_order_id") or ""
                    if cid:
                        with backend_ref._cache_lock:
                            backend_ref._order_cache[cid] = rec
                    backend_ref._events.push("order", rec)
                except Exception:
                    # Never allow an exception to escape back into xtquant C++ callback thread.
                    backend_ref._events.push("callback_error", {"callback": "on_stock_order"})

            def on_stock_trade(self, trade: Any) -> None:
                try:
                    rec = backend_ref._normalize_trade(trade)
                    backend_ref._events.push("trade", rec)
                except Exception:
                    backend_ref._events.push("callback_error", {"callback": "on_stock_trade"})

            def on_order_error(self, order_error: Any) -> None:
                try:
                    rec = {
                        "client_id": str(getattr(order_error, "order_remark", "") or ""),
                        "broker_order_id": str(getattr(order_error, "order_id", "") or ""),
                        "error_id": int(getattr(order_error, "error_id", 0) or 0),
                        "error_msg": str(getattr(order_error, "error_msg", "") or ""),
                    }
                    backend_ref._events.push("order_error", rec)
                except Exception:
                    backend_ref._events.push("callback_error", {"callback": "on_order_error"})

            def on_cancel_error(self, cancel_error: Any) -> None:
                try:
                    rec = {
                        "client_id": str(getattr(cancel_error, "order_remark", "") or ""),
                        "broker_order_id": str(getattr(cancel_error, "order_id", "") or ""),
                        "error_id": int(getattr(cancel_error, "error_id", 0) or 0),
                        "error_msg": str(getattr(cancel_error, "error_msg", "") or ""),
                    }
                    backend_ref._events.push("cancel_error", rec)
                except Exception:
                    backend_ref._events.push("callback_error", {"callback": "on_cancel_error"})

        self._callback = _Callback()
        sid = session_id if session_id is not None else int(time.time() * 1000) % 1_000_000
        self._session_id = sid
        self._trader = XtQuantTrader(userdata_path, sid)
        self._trader.register_callback(self._callback)
        self._account = StockAccount(account_id, "STOCK")
        self._trader.start()
        if self._trader.connect() != 0:
            self._trader.stop()
            raise QMTError("XTQUANT_CONNECT_FAILED")
        if self._trader.subscribe(self._account) != 0:
            self._trader.stop()
            raise QMTError("XTQUANT_SUBSCRIBE_FAILED")
        self._connected = True
        self.account_id = account_id

    def is_connected(self) -> bool:
        return bool(self._trader and self._connected)

    def reconnect(self) -> bool:
        if not self._trader:
            return False
        if self._trader.connect() != 0:
            self._connected = False
            return False
        if self._trader.subscribe(self._account) != 0:
            self._connected = False
            return False
        self._connected = True
        self._events.push("connected", {"account_id": self.account_id, "reconnected": True})
        return True

    def _side_from_code(self, code: Any) -> str:
        c = self._xtconstant
        buy_code = getattr(c, "STOCK_BUY", 23)
        sell_code = getattr(c, "STOCK_SELL", 24)
        if code == buy_code:
            return "buy"
        if code == sell_code:
            return "sell"
        return ""

    def _state_from_status(self, code: Any) -> str:
        c = self._xtconstant
        mapping = {
            getattr(c, "ORDER_UNREPORTED", 48): "PENDING",
            getattr(c, "ORDER_WAIT_REPORTING", 49): "PENDING",
            getattr(c, "ORDER_REPORTED", 50): "ACKNOWLEDGED",
            getattr(c, "ORDER_REPORTED_CANCEL", 51): "CANCELLING",
            getattr(c, "ORDER_PARTSUCC_CANCEL", 52): "CANCELLING",
            getattr(c, "ORDER_PART_CANCEL", 53): "CANCELLED",
            getattr(c, "ORDER_CANCELED", 54): "CANCELLED",
            getattr(c, "ORDER_PART_SUCC", 55): "PARTIAL",
            getattr(c, "ORDER_SUCCEEDED", 56): "FILLED",
            getattr(c, "ORDER_JUNK", 57): "REJECTED",
        }
        return mapping.get(code, "UNKNOWN")

    def _normalize_order(self, o: Any) -> dict[str, Any]:
        traded_vol = int(getattr(o, "traded_volume", 0) or 0)
        traded_px = float(getattr(o, "traded_price", 0.0) or 0.0)
        filled_amt = round(traded_vol * traded_px, 4)
        state = self._state_from_status(getattr(o, "order_status", None))
        return {
            "client_id": str(getattr(o, "order_remark", "") or ""),
            "broker_order_id": str(getattr(o, "order_id", "") or ""),
            "symbol": str(getattr(o, "stock_code", "") or ""),
            "side": self._side_from_code(getattr(o, "order_type", None)),
            "price": float(getattr(o, "price", 0.0) or 0.0),
            "price_type": self._reported_price_type(getattr(o, "price_type", None)),
            "volume": int(getattr(o, "order_volume", 0) or 0),
            "state": state,
            "broker_ack": state not in {"PENDING", "REJECTED", "UNKNOWN"},
            "filled_volume": traded_vol,
            "filled_amount": filled_amt,
            "reason": str(getattr(o, "status_msg", "") or ""),
        }

    def _normalize_trade(self, t: Any) -> dict[str, Any]:
        vol = int(getattr(t, "traded_volume", 0) or 0)
        px = float(getattr(t, "traded_price", 0.0) or 0.0)
        amt = float(getattr(t, "traded_amount", 0.0) or 0.0)
        if amt <= 0 and vol > 0 and px > 0:
            amt = round(vol * px, 4)
        return {
            "exec_id": str(getattr(t, "traded_id", "") or ""),
            "client_id": str(getattr(t, "order_remark", "") or ""),
            "broker_order_id": str(getattr(t, "order_id", "") or ""),
            "symbol": str(getattr(t, "stock_code", "") or ""),
            "side": self._side_from_code(getattr(t, "order_type", None)),
            "volume": vol,
            "price": px,
            "amount": amt,
            "traded_time": float(getattr(t, "traded_time", 0) or 0),
        }

    def _reported_price_type(self, value) -> str:
        if value is None:
            return ""
        for key, name in (("FIX_PRICE", "limit"), ("MARKET_PEER_PRICE_FIRST", "opponent"),
                          ("MARKET_SH_CONVERT_5_CANCEL", "best5_cancel"),
                          ("MARKET_SZ_CONVERT_5_CANCEL", "best5_cancel"), ("LATEST_PRICE", "market")):
            if getattr(self._xtconstant, key, None) == value:
                return name
        return ""

    def _price_type_code(self, pt: str, sym: str) -> int:
        c = self._xtconstant
        if pt == "limit":
            return c.FIX_PRICE
        if pt == "opponent":
            # 上交所主板不支持 MARKET_PEER_PRICE_FIRST（仅科创板/深交所/北交所支持），自动改走五档即成剩撤避免拒单
            if sym.endswith(".SH") and not (sym.startswith("688") or sym.startswith("689")):
                return c.MARKET_SH_CONVERT_5_CANCEL
            return c.MARKET_PEER_PRICE_FIRST
        if pt == "best5_cancel":
            # 迅投官方口径：上交所(.SH)与北交所(.BJ)共用 MARKET_SH_CONVERT_5_CANCEL，深交所(.SZ)用 MARKET_SZ_CONVERT_5_CANCEL
            return c.MARKET_SH_CONVERT_5_CANCEL if (sym.endswith(".SH") or sym.endswith(".BJ")) else c.MARKET_SZ_CONVERT_5_CANCEL
        return c.LATEST_PRICE

    def submit_order(self, order: dict[str, Any]) -> dict[str, Any]:
        c = self._xtconstant
        side_code = c.STOCK_BUY if order["side"] == "buy" else c.STOCK_SELL
        pt_code = self._price_type_code(order["price_type"], order["symbol"])
        oid = self._trader.order_stock(
            self._account,
            order["symbol"],
            side_code,
            order["volume"],
            pt_code,
            float(order["price"]),
            "NovaTrader",
            order["client_id"],
        )
        if oid is None or int(oid) <= 0:
            raise QMTError("XTQUANT_ORDER_REJECTED")
        return {
            "client_id": order["client_id"],
            "broker_order_id": str(oid),
            "symbol": order["symbol"],
            "side": order["side"],
            "price": float(order["price"]),
            "volume": order["volume"],
            "price_type": order["price_type"],
            "state": "ACKNOWLEDGED",
            "broker_ack": True,
            "filled_volume": 0,
            "filled_amount": 0.0,
        }

    def cancel_order(self, _client_id: str, broker_order_id: str) -> bool:
        if not isinstance(broker_order_id, str):
            raise QMTError("INVALID_BROKER_ORDER_ID")
        stripped = broker_order_id.strip()
        if not stripped or not stripped.isascii() or not stripped.isdigit():
            raise QMTError("INVALID_BROKER_ORDER_ID")
        oid = int(stripped)
        if oid <= 0:
            raise QMTError("INVALID_BROKER_ORDER_ID")
        return self._trader.cancel_order_stock(self._account, oid) == 0

    def query_orders(self) -> list[dict[str, Any]]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        try:
            raw_orders = self._trader.query_stock_orders(self._account, False)
        except TypeError:
            raw_orders = self._trader.query_stock_orders(self._account)
        if raw_orders is None:
            raise QMTError("ORDERS_UNAVAILABLE")
        return [self._normalize_order(o) for o in raw_orders]

    def query_trades(self) -> list[dict[str, Any]]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        raw_trades = self._trader.query_stock_trades(self._account)
        if raw_trades is None:
            raise QMTError("TRADES_UNAVAILABLE")
        return [self._normalize_trade(t) for t in raw_trades]

    def poll_events(self, since_seq: int = 0, limit: int = 200) -> dict[str, Any]:
        return self._events.poll(since_seq=since_seq, limit=limit)

    def latest_event_seq(self) -> int:
        return self._events.latest_seq()

    def query_snapshot(self) -> dict[str, Any]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        asset = self._trader.query_stock_asset(self._account)
        raw_pos = self._trader.query_stock_positions(self._account)
        # 严守「没取到≠0」：柜台资金、持仓、委托或成交 RPC 返回 None 时必须 fail-closed 报错，绝不返回 0 资金或空列表
        if asset is None or raw_pos is None:
            raise QMTError("SNAPSHOT_UNAVAILABLE")
        orders = self.query_orders()
        trades = self.query_trades()
        positions = [
            {
                "Symbol": p.stock_code,
                "Quantity": int(p.volume),
                "Available": int(p.can_use_volume),
                "AvgCost": float(p.open_price),
            }
            for p in raw_pos
            if int(p.volume) > 0
        ]
        return {
            "account_id": self.account_id,
            "balance": float(asset.total_asset),
            "available": float(asset.cash),
            "frozen": float(asset.frozen_cash),
            "positions": positions,
            "orders": orders,
            "trades": trades,
            "observed_at": time.time(),
        }


class QMTGateway:
    """Thread-safe, idempotent MiniQMT gateway wrapper with optional disk persistence."""

    def __init__(self, account_id: str, backend: Any, *, mode: str = "DRYRUN", state_path: str | Path | None = None):
        if not isinstance(account_id, str) or not ACCOUNT_RE.fullmatch(account_id):
            raise QMTError("INVALID_ACCOUNT")
        if mode not in {"DRYRUN", "SIM", "LIVE"}:
            raise QMTError("INVALID_MODE")
        self.account_id = account_id
        self.backend = backend
        self.mode = mode
        self._state_path = Path(state_path) if state_path else None
        self._lock = threading.Lock()
        self._fingerprints: dict[str, str] = {}
        self._receipts: dict[str, dict[str, Any]] = {}
        if self._state_path and self._state_path.exists():
            saved = json.loads(self._state_path.read_text(encoding="utf-8"))
            self._fingerprints = dict(saved.get("fingerprints") or {})
            self._receipts = dict(saved.get("receipts") or {})

    def _persist_locked(self) -> None:
        if not self._state_path:
            return
        self._state_path.parent.mkdir(parents=True, exist_ok=True)
        tmp = self._state_path.with_suffix(self._state_path.suffix + ".tmp")
        tmp.write_text(
            json.dumps({"fingerprints": self._fingerprints, "receipts": self._receipts}, ensure_ascii=True),
            encoding="utf-8",
        )
        tmp.replace(self._state_path)

    def health(self) -> dict[str, Any]:
        t0 = time.perf_counter()
        connected = bool(self.backend.is_connected())
        latency_ms = round((time.perf_counter() - t0) * 1000.0, 2)
        with self._lock:
            unknown_cnt = sum(1 for r in self._receipts.values() if r.get("state") == "UNKNOWN")
        event_seq = self.backend.latest_event_seq() if hasattr(self.backend, "latest_event_seq") else 0
        return {
            "protocol": PROTOCOL,
            "mode": self.mode,
            "account_id": self.account_id,
            "connected": connected,
            "terminal_ready": connected,
            "can_open_live": connected and self.mode == "LIVE" and unknown_cnt == 0,
            "latency_ms": latency_ms,
            "transport_unknown": unknown_cnt,
            "event_seq": event_seq,
        }

    def submit(self, raw_order: dict[str, Any]) -> dict[str, Any]:
        order = validate_order(raw_order)
        fp = _request_fingerprint(order)
        cid = order["client_id"]
        with self._lock:
            if cid in self._fingerprints:
                if self._fingerprints[cid] != fp:
                    raise QMTError("IDENTITY_CONFLICT")
                return {**self._receipts[cid], "duplicate": True}
            if not self.backend.is_connected():
                raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
            # Write-ahead: claim the identity durably before the order can reach the
            # terminal. A crash or an unexpected exception after order_stock() must leave
            # a query-only UNKNOWN receipt, never a client_id that looks unused.
            self._fingerprints[cid] = fp
            self._receipts[cid] = {
                "client_id": cid, "broker_order_id": "", "symbol": order["symbol"], "side": order["side"],
                "price": float(order["price"]), "volume": order["volume"], "price_type": order["price_type"],
                "state": "UNKNOWN", "duplicate": False, "broker_ack": False, "filled_volume": 0, "filled_amount": 0.0,
            }
            self._persist_locked()
            try:
                rcpt = self.backend.submit_order(order)
            except QMTError:
                # Definite refusal by the backend: nothing was sent, release the identity.
                self._fingerprints.pop(cid, None)
                self._receipts.pop(cid, None)
                self._persist_locked()
                raise
            except Exception as err:
                raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY") from err
            out = {
                "client_id": cid,
                "broker_order_id": str(rcpt["broker_order_id"]),
                "symbol": order["symbol"],
                "side": order["side"],
                "price": float(order["price"]),
                "volume": order["volume"],
                "price_type": order["price_type"],
                "state": rcpt.get("state", "ACKNOWLEDGED"),
                "duplicate": False,
                "broker_ack": bool(rcpt.get("broker_ack", True)),
                "filled_volume": int(rcpt.get("filled_volume", 0)),
                "filled_amount": float(rcpt.get("filled_amount", 0.0)),
            }
            self._receipts[cid] = out
            self._persist_locked()
            return dict(out)

    def _restore_client_ids(self, rows: list[dict[str, Any]]) -> list[dict[str, Any]]:
        """Map broker rows back to our client_id by broker_order_id.

        order_remark is a short free-text field at the terminal and may come back cut or
        re-encoded, while client_id allows 96 characters (a risk exit uses a 36-char UUID).
        Trusting the remark would turn our own orders into ghost orders and orphan fills.
        """
        with self._lock:
            by_broker = {r["broker_order_id"]: cid for cid, r in self._receipts.items() if r.get("broker_order_id")}
        out = []
        for row in rows:
            cid = by_broker.get(str(row.get("broker_order_id") or ""))
            out.append({**row, "client_id": cid} if cid and row.get("client_id") != cid else row)
        return out

    def cancel(self, client_id: str) -> dict[str, Any]:
        if not isinstance(client_id, str) or not ID_RE.fullmatch(client_id):
            raise QMTError("INVALID_CLIENT_ID")
        with self._lock:
            if not self.backend.is_connected():
                raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
            rcpt = self._receipts.get(client_id)
            if not rcpt:
                raise QMTError("UNKNOWN_ORDER")
            if rcpt.get("state") in {"FILLED", "CANCELLED", "REJECTED"}:
                return {"client_id": client_id, "cancelled": False, "state": rcpt["state"]}
            ok = self.backend.cancel_order(client_id, rcpt["broker_order_id"])
            if ok:
                # Synchronous backends (DryRun) settle CANCELLED immediately; async brokers
                # (XtQuant) enter CANCELLING until on_stock_order / query_stock_orders confirms terminal CANCELLED.
                rcpt["state"] = "CANCELLED" if getattr(self.backend, "synchronous_cancel", False) else "CANCELLING"
                self._persist_locked()
            return {"client_id": client_id, "cancelled": bool(ok), "state": rcpt["state"]}

    def query(self, client_id: str) -> dict[str, Any]:
        if not isinstance(client_id, str) or not ID_RE.fullmatch(client_id):
            raise QMTError("INVALID_CLIENT_ID")
        live_match: dict[str, Any] | None = None
        if hasattr(self.backend, "query_orders") and self.backend.is_connected():
            try:
                for row in self._restore_client_ids(self.backend.query_orders()):
                    if row.get("client_id") == client_id:
                        live_match = dict(row)
                        break
            except QMTError:
                live_match = None
        with self._lock:
            rcpt = self._receipts.get(client_id)
            if live_match is not None:
                if rcpt is not None:
                    merged = dict(rcpt)
                    for k, v in live_match.items():
                        if k in {"symbol", "side", "broker_order_id"} and not v:
                            continue
                        merged[k] = v
                    self._receipts[client_id] = merged
                    self._persist_locked()
                    return dict(merged)
                return live_match
            if not rcpt:
                return {"client_id": client_id, "broker_order_id": "", "state": "UNKNOWN", "broker_ack": False}
            return dict(rcpt)

    def query_orders(self) -> list[dict[str, Any]]:
        if hasattr(self.backend, "query_orders"):
            return self._restore_client_ids(self.backend.query_orders())
        with self._lock:
            return [dict(r) for r in self._receipts.values()]

    def query_trades(self) -> list[dict[str, Any]]:
        if hasattr(self.backend, "query_trades"):
            return self._restore_client_ids(self.backend.query_trades())
        return []

    def poll_events(self, since_seq: int = 0, limit: int = 200) -> dict[str, Any]:
        if hasattr(self.backend, "poll_events"):
            res = self.backend.poll_events(since_seq=since_seq, limit=limit)
            for ev in res.get("events", []):
                if isinstance(ev.get("payload"), dict):
                    ev["payload"] = self._restore_client_ids([ev["payload"]])[0]
            return res
        return {"events": [], "next_seq": max(0, int(since_seq)), "dropped": 0}

    def snapshot(self) -> dict[str, Any]:
        snap = dict(self.backend.query_snapshot())
        for key in ("orders", "trades"):
            if isinstance(snap.get(key), list):
                snap[key] = self._restore_client_ids(snap[key])
        return snap

    def reconnect(self) -> bool:
        if hasattr(self.backend, "reconnect"):
            return bool(self.backend.reconnect())
        return bool(self.backend.is_connected())


def _reject_nonfinite(_token: str) -> Any:
    raise ValueError("NONFINITE_JSON")


def make_qmt_http_server(
    gateway: QMTGateway,
    host: str = "127.0.0.1",
    port: int = 18100,
    token: str = "",
) -> ThreadingHTTPServer:
    """Create HTTP bridge server wire-compatible with Go `pkg/brokerif/qmt.Client`."""

    class QMTHandler(BaseHTTPRequestHandler):
        def log_message(self, *_args: Any) -> None:
            pass

        def _reply(self, code: int, body: dict[str, Any]) -> None:
            raw = json.dumps(body, ensure_ascii=True, allow_nan=False, separators=(",", ":")).encode("ascii")
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(raw)

        def _auth_check(self) -> bool:
            if self.headers.get("X-NT-Protocol") != PROTOCOL:
                self._reply(409, {"error": "PROTOCOL_MISMATCH"})
                return False
            if self.headers.get("X-NT-Account") != gateway.account_id:
                self._reply(403, {"error": "ACCOUNT_NOT_ALLOWED"})
                return False
            if token:
                got = self.headers.get("Authorization") or ""
                if not hmac.compare_digest(got, f"Bearer {token}"):
                    self._reply(401, {"error": "UNAUTHORIZED"})
                    return False
            return True

        def _ok(self, payload: dict[str, Any]) -> None:
            self._reply(200, {"protocol": PROTOCOL, "account_id": gateway.account_id, "payload": payload})

        def _error_code(self, err: QMTError) -> int:
            msg = str(err)
            if msg == "IDENTITY_CONFLICT":
                return 409
            if msg in {
                "TRANSPORT_UNAVAILABLE_QUERY_ONLY",
                "SNAPSHOT_UNAVAILABLE",
                "ORDERS_UNAVAILABLE",
                "TRADES_UNAVAILABLE",
            }:
                return 503
            return 400

        def do_GET(self) -> None:
            if not self._auth_check():
                return
            parsed = urlsplit(self.path)
            path = parsed.path
            qs = parse_qs(parsed.query)
            try:
                if path == "/v1/qmt/health":
                    self._ok(gateway.health())
                elif path == "/v1/qmt/snapshot":
                    self._ok(gateway.snapshot())
                elif path == "/v1/qmt/orders":
                    self._ok({"orders": gateway.query_orders(), "trades": gateway.query_trades()})
                elif path.startswith("/v1/qmt/orders/"):
                    self._ok(gateway.query(unquote(path[len("/v1/qmt/orders/"):])))
                elif path in {"/v1/events/poll", "/v1/qmt/events/poll"}:
                    since_raw = (qs.get("since_seq") or qs.get("cursor") or ["0"])[0]
                    limit_raw = (qs.get("limit") or ["200"])[0]
                    try:
                        since_seq = int(since_raw)
                        limit = int(limit_raw)
                    except ValueError:
                        raise QMTError("INVALID_POLL_PARAMS") from None
                    if since_seq < 0 or limit <= 0 or limit > 1000:
                        raise QMTError("INVALID_POLL_PARAMS")
                    self._ok(gateway.poll_events(since_seq=since_seq, limit=limit))
                else:
                    self._reply(404, {"error": "UNKNOWN_ENDPOINT"})
            except QMTError as err:
                self._reply(self._error_code(err), {"error": str(err)})

        def do_POST(self) -> None:
            if not self._auth_check():
                return
            path = urlsplit(self.path).path
            try:
                length = int(self.headers.get("Content-Length") or 0)
                if not 0 < length <= 65536:
                    self._reply(400, {"error": "INVALID_BODY_LENGTH"})
                    return
                data = json.loads(self.rfile.read(length).decode("utf-8"), parse_constant=_reject_nonfinite)
                if not isinstance(data, dict):
                    self._reply(400, {"error": "JSON_OBJECT_REQUIRED"})
                    return
                if path == "/v1/qmt/orders" and set(data) == {"order"}:
                    self._ok(gateway.submit(data["order"]))
                elif path == "/v1/qmt/cancels" and set(data) == {"client_id"}:
                    self._ok(gateway.cancel(data["client_id"]))
                else:
                    self._reply(404, {"error": "UNKNOWN_ENDPOINT_OR_FIELDS"})
            except QMTError as err:
                self._reply(self._error_code(err), {"error": str(err)})
            except ValueError:
                self._reply(400, {"error": "INVALID_JSON"})

    return ThreadingHTTPServer((host, port), QMTHandler)
