"""Independent health probe and reconnect supervisor for the MiniQMT gateway.

Monitors either an in-process QMTGateway/backend or an HTTP /v1/qmt/health
endpoint on a configurable cadence, triggers reconnects with exponential
backoff when the terminal disconnects, and reports structured health/supervisor
state without blocking order execution threads.
"""
from __future__ import annotations

from dataclasses import dataclass, field
import json
import threading
import time
from typing import Any, Callable
from urllib.error import URLError
from urllib.request import Request, urlopen

from .qmt_gateway import PROTOCOL

STATE_HEALTHY = "HEALTHY"
STATE_DEGRADED = "DEGRADED"
STATE_RECONNECTING = "RECONNECTING"
STATE_DOWN = "DOWN"


@dataclass
class WatchdogConfig:
    probe_interval_sec: float = 5.0
    fail_threshold: int = 3
    min_backoff_sec: float = 2.0
    max_backoff_sec: float = 60.0
    backoff_multiplier: float = 2.0
    http_timeout_sec: float = 3.0


@dataclass
class WatchdogStatus:
    state: str = STATE_HEALTHY
    consecutive_failures: int = 0
    total_probes: int = 0
    total_failures: int = 0
    reconnect_attempts: int = 0
    reconnect_successes: int = 0
    last_probe_at: float | None = None
    last_healthy_at: float | None = None
    last_error: str = ""
    next_backoff_sec: float = 0.0
    extra: dict[str, Any] = field(default_factory=dict)

    def to_dict(self) -> dict[str, Any]:
        return {
            "state": self.state,
            "consecutive_failures": self.consecutive_failures,
            "total_probes": self.total_probes,
            "total_failures": self.total_failures,
            "reconnect_attempts": self.reconnect_attempts,
            "reconnect_successes": self.reconnect_successes,
            "last_probe_at": self.last_probe_at,
            "last_healthy_at": self.last_healthy_at,
            "last_error": self.last_error,
            "next_backoff_sec": self.next_backoff_sec,
            "extra": dict(self.extra),
        }


def make_http_probe(
    base_url: str,
    account_id: str,
    *,
    token: str = "",
    timeout_sec: float = 3.0,
) -> Callable[[], tuple[bool, str, dict[str, Any]]]:
    """Create a callable that probes GET /v1/qmt/health on a running gateway."""
    url = base_url.rstrip("/") + "/v1/qmt/health"

    def _probe() -> tuple[bool, str, dict[str, Any]]:
        headers = {
            "X-NT-Protocol": PROTOCOL,
            "X-NT-Account": account_id,
        }
        if token:
            headers["Authorization"] = f"Bearer {token}"
        req = Request(url, headers=headers, method="GET")
        try:
            with urlopen(req, timeout=timeout_sec) as resp:
                raw = resp.read().decode("utf-8")
                body = json.loads(raw)
        except (URLError, TimeoutError, OSError, ValueError) as exc:
            return False, f"http probe failed: {exc}", {}
        if body.get("protocol") != PROTOCOL or body.get("account_id") != account_id:
            return False, "protocol or account mismatch", {}
        payload = body.get("payload") or {}
        if not payload.get("connected") or not payload.get("terminal_ready"):
            return False, "terminal not connected", payload
        return True, "", payload

    return _probe


def make_gateway_probe(gateway: Any) -> Callable[[], tuple[bool, str, dict[str, Any]]]:
    """Create an in-process health probe callable against a QMTGateway instance."""

    def _probe() -> tuple[bool, str, dict[str, Any]]:
        try:
            h = gateway.health()
        except Exception as exc:
            return False, f"health exception: {exc}", {}
        if not h.get("connected") or not h.get("terminal_ready"):
            return False, "terminal disconnected", h
        return True, "", h

    return _probe


class QMTWatchdog:
    """Independent health probe + exponential-backoff reconnect supervisor."""

    def __init__(
        self,
        probe_fn: Callable[[], tuple[bool, str, dict[str, Any]]],
        reconnect_fn: Callable[[], bool] | None = None,
        *,
        config: WatchdogConfig | None = None,
        on_state_change: Callable[[str, str, WatchdogStatus], None] | None = None,
        clock: Callable[[], float] | None = None,
    ):
        self._probe_fn = probe_fn
        self._reconnect_fn = reconnect_fn
        self._cfg = config or WatchdogConfig()
        self._on_state_change = on_state_change
        self._clock = clock or time.time
        self._lock = threading.Lock()
        self._status = WatchdogStatus(state=STATE_HEALTHY, next_backoff_sec=self._cfg.min_backoff_sec)
        self._stop_event = threading.Event()
        self._thread: threading.Thread | None = None
        self._next_reconnect_after = 0.0

    @classmethod
    def for_gateway(
        cls,
        gateway: Any,
        *,
        config: WatchdogConfig | None = None,
        on_state_change: Callable[[str, str, WatchdogStatus], None] | None = None,
        clock: Callable[[], float] | None = None,
    ) -> "QMTWatchdog":
        return cls(
            make_gateway_probe(gateway),
            reconnect_fn=gateway.reconnect,
            config=config,
            on_state_change=on_state_change,
            clock=clock,
        )

    def status(self) -> WatchdogStatus:
        with self._lock:
            return WatchdogStatus(**self._status.__dict__)

    def _set_state_locked(self, new_state: str) -> tuple[str, str, WatchdogStatus] | None:
        old = self._status.state
        if old == new_state:
            return None
        self._status.state = new_state
        return (old, new_state, WatchdogStatus(**self._status.__dict__))

    def _emit(self, change: tuple[str, str, WatchdogStatus] | None) -> None:
        if change and self._on_state_change:
            try:
                self._on_state_change(*change)
            except Exception:
                pass

    def probe_once(self) -> WatchdogStatus:
        """Execute a single health check and trigger reconnect if backoff permits."""
        now = self._clock()
        ok, err_msg, extra = self._probe_fn()
        changes: list[tuple[str, str, WatchdogStatus] | None] = []
        should_reconnect = False

        with self._lock:
            self._status.total_probes += 1
            self._status.last_probe_at = now
            self._status.extra = dict(extra)
            if ok:
                self._status.consecutive_failures = 0
                self._status.last_healthy_at = now
                self._status.last_error = ""
                self._status.next_backoff_sec = self._cfg.min_backoff_sec
                self._next_reconnect_after = 0.0
                changes.append(self._set_state_locked(STATE_HEALTHY))
            else:
                self._status.consecutive_failures += 1
                self._status.total_failures += 1
                self._status.last_error = err_msg or "probe failed"
                if self._status.consecutive_failures >= self._cfg.fail_threshold:
                    changes.append(self._set_state_locked(STATE_DOWN))
                else:
                    changes.append(self._set_state_locked(STATE_DEGRADED))
                if self._reconnect_fn is not None and now >= self._next_reconnect_after:
                    should_reconnect = True

        for ch in changes:
            self._emit(ch)

        if should_reconnect and self._reconnect_fn is not None:
            self._attempt_reconnect(now)

        return self.status()

    def _attempt_reconnect(self, now: float) -> None:
        with self._lock:
            self._status.reconnect_attempts += 1
            change_reconn = self._set_state_locked(STATE_RECONNECTING)
        self._emit(change_reconn)

        reconnected = False
        err_msg = ""
        try:
            reconnected = bool(self._reconnect_fn())  # type: ignore[misc]
        except Exception as exc:
            err_msg = f"reconnect exception: {exc}"
            reconnected = False

        change_after = None
        with self._lock:
            if reconnected:
                self._status.reconnect_successes += 1
                self._status.consecutive_failures = 0
                self._status.last_healthy_at = self._clock()
                self._status.last_error = ""
                self._status.next_backoff_sec = self._cfg.min_backoff_sec
                self._next_reconnect_after = 0.0
                change_after = self._set_state_locked(STATE_HEALTHY)
            else:
                if err_msg:
                    self._status.last_error = err_msg
                backoff = max(self._cfg.min_backoff_sec, self._status.next_backoff_sec)
                self._next_reconnect_after = now + backoff
                self._status.next_backoff_sec = min(
                    self._cfg.max_backoff_sec,
                    round(backoff * self._cfg.backoff_multiplier, 3),
                )
                target = (
                    STATE_DOWN
                    if self._status.consecutive_failures >= self._cfg.fail_threshold
                    else STATE_DEGRADED
                )
                change_after = self._set_state_locked(target)
        self._emit(change_after)

    def start(self) -> None:
        with self._lock:
            if self._thread is not None and self._thread.is_alive():
                return
            self._stop_event.clear()
            self._thread = threading.Thread(
                target=self._run_loop,
                name="qmt-watchdog",
                daemon=True,
            )
            self._thread.start()

    def stop(self, timeout: float = 5.0) -> None:
        self._stop_event.set()
        t = self._thread
        if t is not None and t.is_alive():
            t.join(timeout=timeout)
        self._thread = None

    def _run_loop(self) -> None:
        interval = max(0.05, float(self._cfg.probe_interval_sec))
        while not self._stop_event.is_set():
            self.probe_once()
            self._stop_event.wait(interval)
