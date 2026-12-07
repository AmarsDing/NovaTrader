"""MiniQMT (xtquant) multi-channel broker gateway adapter.

Supports Shanghai (.SH), Shenzhen (.SZ), and Beijing (.BJ) equities with
limit, opponent-best, best-5-cancel, and market order types. Enforces strict
client_id idempotency and never silently retries uncertain orders.
"""
from __future__ import annotations

import hashlib
import hmac
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import re
import threading
import time
from decimal import Decimal, InvalidOperation
from typing import Any
from urllib.parse import unquote, urlsplit

PROTOCOL = "novatrader-qmt-v1"
PRICE_TYPES = {"limit", "opponent", "best5_cancel", "market"}
SYMBOL_RE = re.compile(r"^([0-9]{6})\.(SH|SZ|BJ)$")
ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:#-]{0,95}$")
ACCOUNT_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")


class QMTError(ValueError):
    """Bounded error code for the MiniQMT gateway."""


def normalize_symbol(raw: str) -> str:
    if not isinstance(raw, str):
        raise QMTError("INVALID_SYMBOL")
    s = raw.strip().upper()
    if not SYMBOL_RE.fullmatch(s):
        raise QMTError("INVALID_SYMBOL")
    return s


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
    if price_type == "limit" and (px <= 0 or px * 100 != (px * 100).to_integral_value()):
        raise QMTError("INVALID_PRICE_TICK")
    vol = value["volume"]
    if isinstance(vol, bool) or not isinstance(vol, int) or vol <= 0 or vol > 1_000_000_000:
        raise QMTError("INVALID_QUANTITY")
    return {
        "client_id": cid,
        "symbol": sym,
        "side": side,
        "price": f"{px:.2f}",
        "volume": vol,
        "price_type": price_type,
    }


def _request_fingerprint(order: dict[str, Any]) -> str:
    raw = json.dumps(order, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


class DryRunQMTBackend:
    """In-memory deterministic MiniQMT backend for integration tests & dry-run."""

    def __init__(self, account_id: str, cash: float = 1_000_000.0):
        self.account_id = account_id
        self.cash = cash
        self.frozen = 0.0
        self.positions: dict[str, dict[str, Any]] = {}
        self.orders: dict[str, dict[str, Any]] = {}
        self.connected = True
        self._seq = 0

    def is_connected(self) -> bool:
        return self.connected

    def submit_order(self, order: dict[str, Any]) -> dict[str, Any]:
        self._seq += 1
        oid = f"qmt-{self._seq}"
        rec = {
            "client_id": order["client_id"],
            "broker_order_id": oid,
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
        self.orders[order["client_id"]] = rec
        return rec

    def cancel_order(self, client_id: str, broker_order_id: str) -> bool:
        rec = self.orders.get(client_id)
        if not rec or rec["broker_order_id"] != broker_order_id:
            return False
        if rec["state"] in {"FILLED", "CANCELLED", "REJECTED"}:
            return False
        rec["state"] = "CANCELLED"
        return True

    def query_snapshot(self) -> dict[str, Any]:
        return {
            "account_id": self.account_id,
            "balance": self.cash + self.frozen,
            "available": self.cash,
            "frozen": self.frozen,
            "positions": list(self.positions.values()),
            "orders": list(self.orders.values()),
            "observed_at": time.time(),
        }


class XtQuantBackend:
    """Real Windows MiniQMT adapter backed by xtquant.xttrader.XtQuantTrader."""

    def __init__(self, userdata_path: str, account_id: str, session_id: int | None = None):
        try:
            from xtquant.xttrader import XtQuantTrader, XtQuantTraderCallback  # type: ignore
            from xtquant.xttype import StockAccount  # type: ignore
            from xtquant import xtconstant  # type: ignore
        except ImportError as exc:
            raise QMTError("XTQUANT_NOT_INSTALLED") from exc
        self._xtconstant = xtconstant
        self._connected = False
        backend_ref = self

        class _Callback(XtQuantTraderCallback):
            def on_disconnected(self) -> None:
                backend_ref._connected = False

            def on_connected(self) -> None:
                backend_ref._connected = True

        self._callback = _Callback()
        sid = session_id if session_id is not None else int(time.time() * 1000) % 1_000_000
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
            "state": "ACKNOWLEDGED",
            "broker_ack": True,
            "filled_volume": 0,
            "filled_amount": 0.0,
        }

    def cancel_order(self, _client_id: str, broker_order_id: str) -> bool:
        return self._trader.cancel_order_stock(self._account, int(broker_order_id)) == 0

    def query_snapshot(self) -> dict[str, Any]:
        if not self.is_connected():
            raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
        asset = self._trader.query_stock_asset(self._account)
        raw_pos = self._trader.query_stock_positions(self._account)
        # 严守「没取到≠0」：柜台资金或持仓 RPC 返回 None 时必须 fail-closed 报错，绝不返回 0 资金或空仓
        if asset is None or raw_pos is None:
            raise QMTError("SNAPSHOT_UNAVAILABLE")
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
            "orders": [],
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
        return {
            "protocol": PROTOCOL,
            "mode": self.mode,
            "account_id": self.account_id,
            "connected": connected,
            "terminal_ready": connected,
            "can_open_live": connected and self.mode == "LIVE",
            "latency_ms": latency_ms,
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
            rcpt = self.backend.submit_order(order)
            out = {
                "client_id": cid,
                "broker_order_id": str(rcpt["broker_order_id"]),
                "state": rcpt.get("state", "ACKNOWLEDGED"),
                "duplicate": False,
                "broker_ack": bool(rcpt.get("broker_ack", True)),
                "filled_volume": int(rcpt.get("filled_volume", 0)),
                "filled_amount": float(rcpt.get("filled_amount", 0.0)),
            }
            self._fingerprints[cid] = fp
            self._receipts[cid] = out
            self._persist_locked()
            return dict(out)

    def cancel(self, client_id: str) -> dict[str, Any]:
        if not isinstance(client_id, str) or not ID_RE.fullmatch(client_id):
            raise QMTError("INVALID_CLIENT_ID")
        with self._lock:
            if not self.backend.is_connected():
                raise QMTError("TRANSPORT_UNAVAILABLE_QUERY_ONLY")
            rcpt = self._receipts.get(client_id)
            if not rcpt:
                raise QMTError("UNKNOWN_ORDER")
            ok = self.backend.cancel_order(client_id, rcpt["broker_order_id"])
            if ok:
                rcpt["state"] = "CANCELLED"
                self._persist_locked()
            return {"client_id": client_id, "cancelled": bool(ok), "state": rcpt["state"]}

    def query(self, client_id: str) -> dict[str, Any]:
        if not isinstance(client_id, str) or not ID_RE.fullmatch(client_id):
            raise QMTError("INVALID_CLIENT_ID")
        with self._lock:
            rcpt = self._receipts.get(client_id)
            if not rcpt:
                return {"client_id": client_id, "broker_order_id": "", "state": "UNKNOWN", "broker_ack": False}
            return dict(rcpt)

    def snapshot(self) -> dict[str, Any]:
        return self.backend.query_snapshot()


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

        def do_GET(self) -> None:
            if not self._auth_check():
                return
            path = urlsplit(self.path).path
            try:
                if path == "/v1/qmt/health":
                    self._ok(gateway.health())
                elif path == "/v1/qmt/snapshot":
                    self._ok(gateway.snapshot())
                elif path.startswith("/v1/qmt/orders/"):
                    self._ok(gateway.query(unquote(path[len("/v1/qmt/orders/"):])))
                else:
                    self._reply(404, {"error": "UNKNOWN_ENDPOINT"})
            except QMTError as err:
                self._reply(400, {"error": str(err)})

        def do_POST(self) -> None:
            if not self._auth_check():
                return
            path = urlsplit(self.path).path
            try:
                length = int(self.headers.get("Content-Length") or 0)
                if not 0 < length <= 65536:
                    self._reply(400, {"error": "INVALID_BODY_LENGTH"})
                    return
                data = json.loads(self.rfile.read(length).decode("utf-8"))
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
                code = 409 if str(err) == "IDENTITY_CONFLICT" else 503 if str(err) == "TRANSPORT_UNAVAILABLE_QUERY_ONLY" else 400
                self._reply(code, {"error": str(err)})
            except ValueError:
                self._reply(400, {"error": "INVALID_JSON"})

    return ThreadingHTTPServer((host, port), QMTHandler)
