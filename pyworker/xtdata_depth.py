"""MiniQMT xtdata 3s 5-level depth + call-auction subscriber helper.

Implements Level-1 5-level order-book depth ingestion (bid/ask 1..5, daily
limit_up/limit_down, 09:15-09:25 call-auction matching/unmatched volume &
cancel-spoof tracking) with graceful degradation when `xtquant` is unavailable.

Data discipline ("没取到 != 0"):
    Missing prices, volumes, limit bounds, or OBI/WOBI ratios are strictly
    represented as `None` (JSON null), never fabricated as 0.0.
"""
from __future__ import annotations

import logging
import math
import threading
import time
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from typing import Any, Callable

SHANGHAI = timezone(timedelta(hours=8))
logger = logging.getLogger("pyworker.xtdata_depth")

WOBI_WEIGHTS = (0.40, 0.25, 0.15, 0.12, 0.08)


def _try_import_xtdata() -> Any | None:
    try:
        from xtquant import xtdata  # type: ignore[import-not-found]
        return xtdata
    except Exception:
        return None


def _finite_float(value: Any) -> float | None:
    if value is None or isinstance(value, bool):
        return None
    try:
        v = float(value)
    except (TypeError, ValueError):
        return None
    if not math.isfinite(v):
        return None
    return v


def _positive_float(value: Any) -> float | None:
    v = _finite_float(value)
    if v is None or v <= 0.0:
        return None
    return v


def _nonneg_float(value: Any) -> float | None:
    v = _finite_float(value)
    if v is None or v < 0.0:
        return None
    return v


def normalize_symbol(symbol: str) -> str:
    """Normalize A-share symbols to uppercase XXXXXX.SH/SZ/BJ form."""
    s = str(symbol or "").strip().upper()
    if "." in s:
        code, mkt = s.split(".", 1)
        if len(code) == 6 and code.isdigit() and mkt in {"SH", "SZ", "BJ"}:
            return f"{code}.{mkt}"
        return s
    if len(s) == 6 and s.isdigit():
        if s[0] in {"6", "5"}:
            return f"{s}.SH"
        if s[0] in {"0", "1", "2", "3"}:
            return f"{s}.SZ"
        if s[0] in {"4", "8", "9"}:
            return f"{s}.BJ"
    return s


@dataclass(slots=True)
class DepthLevel:
    price: float
    volume: float

    def as_pair(self) -> list[float]:
        return [round(self.price, 4), round(self.volume, 2)]


@dataclass(slots=True)
class CallAuctionMetrics:
    phase: str  # pre_open_cancelable (09:15-09:20) | locked (09:20-09:25) | open | outside
    matched_volume: float | None = None
    unmatched_volume: float | None = None
    unmatched_side: str | None = None  # bid | ask | None
    cancel_spoof_ratio: float | None = None
    price_slope_920_925: float | None = None

    def to_dict(self) -> dict[str, Any]:
        return {
            "phase": self.phase,
            "matched_volume": self.matched_volume,
            "unmatched_volume": self.unmatched_volume,
            "unmatched_side": self.unmatched_side,
            "cancel_spoof_ratio": self.cancel_spoof_ratio,
            "price_slope_920_925": self.price_slope_920_925,
        }


@dataclass(slots=True)
class DepthSnapshot:
    symbol: str
    timestamp: str
    last: float | None = None
    prev_close: float | None = None
    open: float | None = None
    high: float | None = None
    low: float | None = None
    volume: float | None = None
    amount: float | None = None
    limit_up: float | None = None
    limit_down: float | None = None
    bids: list[DepthLevel] = field(default_factory=list)
    asks: list[DepthLevel] = field(default_factory=list)
    obi_top5: float | None = None
    wobi: float | None = None
    bid_ask_ratio: float | None = None
    call_auction: CallAuctionMetrics | None = None
    degraded: bool = False
    degraded_reason: str = ""

    def to_compact_ws_depth(self) -> dict[str, Any]:
        """Compact 5-level depth payload compatible with admin Hub ui_lease piggyback."""
        return {
            "symbol": self.symbol,
            "ts": self.timestamp,
            "last": self.last,
            "bids": [lv.as_pair() for lv in self.bids[:5]],
            "asks": [lv.as_pair() for lv in self.asks[:5]],
            "limit_up": self.limit_up,
            "limit_down": self.limit_down,
            "obi_top5": self.obi_top5,
            "wobi": self.wobi,
            "bid_ask_ratio": self.bid_ask_ratio,
            "call_auction": self.call_auction.to_dict() if self.call_auction else None,
            "degraded": self.degraded,
            "degraded_reason": self.degraded_reason or None,
        }

    def to_dict(self) -> dict[str, Any]:
        out = self.to_compact_ws_depth()
        out.update(
            {
                "prev_close": self.prev_close,
                "open": self.open,
                "high": self.high,
                "low": self.low,
                "volume": self.volume,
                "amount": self.amount,
            }
        )
        return out


def compute_orderbook_imbalance(
    bids: list[DepthLevel],
    asks: list[DepthLevel],
) -> tuple[float | None, float | None, float | None]:
    """Compute (obi_top5, wobi, bid_ask_ratio). Returns None when depth is empty."""
    if not bids and not asks:
        return None, None, None
    b_sum = sum(lv.volume for lv in bids[:5] if lv.volume > 0)
    a_sum = sum(lv.volume for lv in asks[:5] if lv.volume > 0)
    total = b_sum + a_sum
    if total <= 0.0:
        return None, None, None
    obi = round((b_sum - a_sum) / total, 6)
    ratio = round(b_sum / a_sum, 6) if a_sum > 0 else None

    wb = 0.0
    wa = 0.0
    for idx, weight in enumerate(WOBI_WEIGHTS):
        if idx < len(bids) and bids[idx].volume > 0:
            wb += weight * bids[idx].volume
        if idx < len(asks) and asks[idx].volume > 0:
            wa += weight * asks[idx].volume
    w_tot = wb + wa
    wobi = round((wb - wa) / w_tot, 6) if w_tot > 0 else None
    return obi, wobi, ratio


def _extract_levels(prices: Any, vols: Any) -> list[DepthLevel]:
    if not isinstance(prices, (list, tuple)) or not isinstance(vols, (list, tuple)):
        return []
    out: list[DepthLevel] = []
    for p_raw, v_raw in zip(prices[:5], vols[:5]):
        p = _positive_float(p_raw)
        v = _nonneg_float(v_raw)
        if p is not None and v is not None:
            out.append(DepthLevel(price=p, volume=v))
    return out


def _auction_phase(dt: datetime) -> str:
    local = dt.astimezone(SHANGHAI)
    hhmm = local.hour * 100 + local.minute
    if 915 <= hhmm < 920:
        return "pre_open_cancelable"
    if 920 <= hhmm < 925:
        return "locked"
    if 925 <= hhmm < 930:
        return "open"
    return "outside"


@dataclass(slots=True)
class _AuctionTracker:
    peak_bid1_vol_915_920: float | None = None
    first_price_920: float | None = None
    last_price_925: float | None = None
    trade_date: str = ""


class XtDataDepthSubscriber:
    """Thread-safe 3-second 5-level depth + call-auction subscriber.

    Degrades gracefully when `xtquant.xtdata` is absent: subscriptions and
    status endpoints still operate cleanly while explicitly marking snapshots
    as `degraded=True, degraded_reason="xtquant_unavailable"`.
    """

    def __init__(
        self,
        xtdata_module: Any | None = None,
        poll_interval_sec: float = 3.0,
        on_snapshot: Callable[[DepthSnapshot], None] | None = None,
    ) -> None:
        self._xt = xtdata_module if xtdata_module is not None else _try_import_xtdata()
        self._poll_interval = max(0.5, float(poll_interval_sec))
        self._on_snapshot = on_snapshot
        self._lock = threading.RLock()
        self._symbols: set[str] = set()
        self._sub_seqs: dict[str, int] = {}
        self._snapshots: dict[str, DepthSnapshot] = {}
        self._auction: dict[str, _AuctionTracker] = {}
        self._stop_evt = threading.Event()
        self._thread: threading.Thread | None = None
        self._last_error: str = "" if self._xt is not None else "xtquant_unavailable"

    @property
    def available(self) -> bool:
        return self._xt is not None

    def status(self) -> dict[str, Any]:
        with self._lock:
            return {
                "available": self.available,
                "degraded": not self.available,
                "degraded_reason": None if self.available else (self._last_error or "xtquant_unavailable"),
                "poll_interval_sec": self._poll_interval,
                "subscribed_count": len(self._symbols),
                "cached_snapshots": len(self._snapshots),
            }

    def subscribe(self, symbols: list[str]) -> list[str]:
        normalized = sorted({normalize_symbol(s) for s in symbols if str(s or "").strip()})
        added: list[str] = []
        with self._lock:
            for sym in normalized:
                if sym in self._symbols:
                    continue
                self._symbols.add(sym)
                added.append(sym)
                if self._xt is not None and hasattr(self._xt, "subscribe_quote"):
                    try:
                        seq = self._xt.subscribe_quote(
                            sym,
                            period="tick",
                            count=1,
                            callback=self._make_callback(sym),
                        )
                        if isinstance(seq, int):
                            self._sub_seqs[sym] = seq
                    except Exception as exc:
                        self._last_error = f"subscribe_failed:{exc}"
                        logger.warning("xtdata subscribe_quote %s failed: %s", sym, exc)
        return added

    def unsubscribe(self, symbols: list[str]) -> list[str]:
        normalized = [normalize_symbol(s) for s in symbols if str(s or "").strip()]
        removed: list[str] = []
        with self._lock:
            for sym in normalized:
                if sym not in self._symbols:
                    continue
                self._symbols.remove(sym)
                removed.append(sym)
                seq = self._sub_seqs.pop(sym, None)
                if seq is not None and self._xt is not None and hasattr(self._xt, "unsubscribe_quote"):
                    try:
                        self._xt.unsubscribe_quote(seq)
                    except Exception:
                        pass
        return removed

    def start(self) -> None:
        with self._lock:
            if self._thread is not None and self._thread.is_alive():
                return
            self._stop_evt.clear()
            self._thread = threading.Thread(target=self._poll_loop, name="xtdata-depth-poll", daemon=True)
            self._thread.start()

    def stop(self) -> None:
        self._stop_evt.set()
        t = self._thread
        if t is not None and t.is_alive():
            t.join(timeout=2.0)

    def _make_callback(self, symbol: str) -> Callable[[dict[str, Any]], None]:
        def _cb(datas: dict[str, Any]) -> None:
            if not isinstance(datas, dict):
                return
            tick = datas.get(symbol)
            if isinstance(tick, list) and tick:
                tick = tick[-1]
            if isinstance(tick, dict):
                self.ingest_raw_tick(symbol, tick)
        return _cb

    def _poll_loop(self) -> None:
        while not self._stop_evt.is_set():
            self.poll_once()
            self._stop_evt.wait(self._poll_interval)

    def poll_once(self) -> int:
        with self._lock:
            syms = sorted(self._symbols)
        if not syms:
            return 0
        if self._xt is None or not hasattr(self._xt, "get_full_tick"):
            now_iso = datetime.now(SHANGHAI).isoformat()
            with self._lock:
                for sym in syms:
                    if sym not in self._snapshots:
                        self._snapshots[sym] = DepthSnapshot(
                            symbol=sym,
                            timestamp=now_iso,
                            degraded=True,
                            degraded_reason="xtquant_unavailable",
                        )
            return 0
        try:
            full = self._xt.get_full_tick(syms)
        except Exception as exc:
            self._last_error = f"get_full_tick_failed:{exc}"
            logger.warning("xtdata get_full_tick failed: %s", exc)
            return 0
        if not isinstance(full, dict):
            return 0
        count = 0
        for sym, tick in full.items():
            if isinstance(tick, dict):
                self.ingest_raw_tick(sym, tick)
                count += 1
        return count

    def ingest_raw_tick(
        self,
        symbol: str,
        raw_tick: dict[str, Any],
        now: datetime | None = None,
    ) -> DepthSnapshot:
        """Normalize a MiniQMT xtdata tick dict into a DepthSnapshot."""
        sym = normalize_symbol(symbol)
        dt = now
        if dt is None:
            ts_ms = _finite_float(raw_tick.get("time"))
            if ts_ms is not None and ts_ms > 1e11:
                dt = datetime.fromtimestamp(ts_ms / 1000.0, tz=SHANGHAI)
            elif ts_ms is not None and ts_ms > 1e8:
                dt = datetime.fromtimestamp(ts_ms, tz=SHANGHAI)
            else:
                dt = datetime.now(SHANGHAI)
        elif dt.tzinfo is None:
            dt = dt.replace(tzinfo=SHANGHAI)

        bids = _extract_levels(raw_tick.get("bidPrice") or raw_tick.get("bid_prices"), raw_tick.get("bidVol") or raw_tick.get("bid_vols"))
        asks = _extract_levels(raw_tick.get("askPrice") or raw_tick.get("ask_prices"), raw_tick.get("askVol") or raw_tick.get("ask_vols"))
        obi, wobi, ba_ratio = compute_orderbook_imbalance(bids, asks)

        last_px = _positive_float(raw_tick.get("lastPrice") if "lastPrice" in raw_tick else raw_tick.get("last"))
        prev_close = _positive_float(raw_tick.get("lastClose") if "lastClose" in raw_tick else raw_tick.get("prev_close"))
        limit_up = _positive_float(raw_tick.get("upperLimit") if "upperLimit" in raw_tick else raw_tick.get("limit_up"))
        limit_down = _positive_float(raw_tick.get("lowerLimit") if "lowerLimit" in raw_tick else raw_tick.get("limit_down"))

        auction = self._update_call_auction(sym, dt, last_px, bids, asks)

        degraded = len(bids) == 0 and len(asks) == 0
        reason = "depth_missing_fallback_tick" if degraded else ""

        snap = DepthSnapshot(
            symbol=sym,
            timestamp=dt.isoformat(),
            last=last_px,
            prev_close=prev_close,
            open=_positive_float(raw_tick.get("open")),
            high=_positive_float(raw_tick.get("high")),
            low=_positive_float(raw_tick.get("low")),
            volume=_nonneg_float(raw_tick.get("volume")),
            amount=_nonneg_float(raw_tick.get("amount")),
            limit_up=limit_up,
            limit_down=limit_down,
            bids=bids,
            asks=asks,
            obi_top5=obi,
            wobi=wobi,
            bid_ask_ratio=ba_ratio,
            call_auction=auction,
            degraded=degraded,
            degraded_reason=reason,
        )
        with self._lock:
            self._snapshots[sym] = snap
        if self._on_snapshot is not None:
            try:
                self._on_snapshot(snap)
            except Exception as exc:
                logger.warning("on_snapshot callback error for %s: %s", sym, exc)
        return snap

    def _update_call_auction(
        self,
        symbol: str,
        dt: datetime,
        last_px: float | None,
        bids: list[DepthLevel],
        asks: list[DepthLevel],
    ) -> CallAuctionMetrics | None:
        phase = _auction_phase(dt)
        if phase == "outside":
            return None
        day_str = dt.astimezone(SHANGHAI).strftime("%Y-%m-%d")
        with self._lock:
            tr = self._auction.get(symbol)
            if tr is None or tr.trade_date != day_str:
                tr = _AuctionTracker(trade_date=day_str)
                self._auction[symbol] = tr

            # In A-share call auction Level-1 feeds:
            # bid1_vol == ask1_vol represents matched auction volume;
            # bid2_vol or ask2_vol represents unmatched residual volume on the respective side.
            matched: float | None = None
            unmatched: float | None = None
            unmatched_side: str | None = None
            bid1_vol = bids[0].volume if bids else None
            ask1_vol = asks[0].volume if asks else None
            if bid1_vol is not None and ask1_vol is not None:
                matched = min(bid1_vol, ask1_vol)
            bid2_vol = bids[1].volume if len(bids) > 1 and bids[1].volume > 0 else None
            ask2_vol = asks[1].volume if len(asks) > 1 and asks[1].volume > 0 else None
            if bid2_vol is not None and (ask2_vol is None or bid2_vol >= ask2_vol):
                unmatched, unmatched_side = bid2_vol, "bid"
            elif ask2_vol is not None:
                unmatched, unmatched_side = ask2_vol, "ask"

            cancel_spoof: float | None = None
            price_slope: float | None = None
            if phase == "pre_open_cancelable" and bid1_vol is not None:
                if tr.peak_bid1_vol_915_920 is None or bid1_vol > tr.peak_bid1_vol_915_920:
                    tr.peak_bid1_vol_915_920 = bid1_vol
            elif phase in {"locked", "open"}:
                if tr.peak_bid1_vol_915_920 and tr.peak_bid1_vol_915_920 > 0 and bid1_vol is not None:
                    drop = max(0.0, tr.peak_bid1_vol_915_920 - bid1_vol)
                    cancel_spoof = round(drop / tr.peak_bid1_vol_915_920, 4)
                ref_px = last_px or (bids[0].price if bids else None)
                if ref_px is not None:
                    if tr.first_price_920 is None:
                        tr.first_price_920 = ref_px
                    tr.last_price_925 = ref_px
                    if tr.first_price_920 > 0:
                        price_slope = round((tr.last_price_925 - tr.first_price_920) / tr.first_price_920, 6)

            return CallAuctionMetrics(
                phase=phase,
                matched_volume=matched,
                unmatched_volume=unmatched,
                unmatched_side=unmatched_side,
                cancel_spoof_ratio=cancel_spoof,
                price_slope_920_925=price_slope,
            )

    def get_snapshot(self, symbol: str) -> DepthSnapshot:
        sym = normalize_symbol(symbol)
        with self._lock:
            snap = self._snapshots.get(sym)
            if snap is not None:
                return snap
        return DepthSnapshot(
            symbol=sym,
            timestamp=datetime.now(SHANGHAI).isoformat(),
            degraded=True,
            degraded_reason="xtquant_unavailable" if not self.available else "snapshot_not_ready",
        )

    def get_many(self, symbols: list[str]) -> dict[str, dict[str, Any]]:
        return {normalize_symbol(s): self.get_snapshot(s).to_compact_ws_depth() for s in symbols if str(s or "").strip()}
