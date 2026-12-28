"""通达信 / AkShare HTTP 边车。解析只放在这里，datahub 不读 vipdoc 二进制。"""
from __future__ import annotations

import hmac
import ipaddress
import json
import logging
import math
import os
import re
import struct
import threading
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

SHANGHAI = timezone(timedelta(hours=8))
TDX_DIR = Path(os.environ.get("TDX_DIR", r"D:\new_tdx"))
logger = logging.getLogger("pyworker")
ROLES = {x.strip() for x in os.environ.get("PYWORKER_ROLES", "local,file,tcp,akshare,baostock").split(",") if x.strip()}
LISTEN = os.environ.get("PYWORKER_LISTEN", "127.0.0.1:18080")

MARKETS = {"sh": "SH", "sz": "SZ", "bj": "BJ"}


def iso(dt: datetime) -> str:
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=SHANGHAI)
    return dt.isoformat()


def json_bytes(obj) -> bytes:
    return json.dumps(obj, ensure_ascii=False, default=str).encode("utf-8")


def unavailable(reason: str):
    return 503, {"error": "unavailable", "reason": reason}


def ymd_or_none(value) -> str | None:
    """解析日期，解析不出返回 None。用于日期本身就是数据的字段。"""
    if value is None or value != value:  # NaT / NaN
        return None
    if hasattr(value, "strftime"):
        try:
            return value.strftime("%Y-%m-%d")
        except ValueError:
            return None
    s = str(value).strip().replace("/", "-")
    m = re.match(r"^(\d{4})-?(\d{1,2})-?(\d{1,2})(?!\d)", s)
    if not m:
        return None
    try:
        return datetime(int(m[1]), int(m[2]), int(m[3])).strftime("%Y-%m-%d")
    except ValueError:
        return None


def ymd_str(value) -> str:
    """Normalize any date-like value to YYYY-MM-DD for datahub Parse."""
    if value is None:
        return datetime.now(SHANGHAI).strftime("%Y-%m-%d")
    if hasattr(value, "strftime"):
        try:
            return value.strftime("%Y-%m-%d")
        except Exception:
            pass
    s = str(value).strip()
    if not s:
        return datetime.now(SHANGHAI).strftime("%Y-%m-%d")
    # "2024-10-28 00:00:00" / "2024/10/28" / "20241028"
    for sep in (" ", "T"):
        if sep in s:
            s = s.split(sep, 1)[0]
    s = s.replace("/", "-")
    if len(s) == 8 and s.isdigit():
        return f"{s[:4]}-{s[4:6]}-{s[6:8]}"
    if len(s) >= 10 and s[4] == "-" and s[7] == "-":
        return s[:10]
    return datetime.now(SHANGHAI).strftime("%Y-%m-%d")


def parse_symbol_file(name: str) -> str | None:
    stem = Path(name).stem.lower()
    for prefix, mkt in MARKETS.items():
        if stem.startswith(prefix) and stem[len(prefix) :].isdigit():
            return f"{stem[len(prefix):].zfill(6)}.{mkt}"
    return None


def code_to_file(symbol: str) -> tuple[str, str] | None:
    s = symbol.strip().upper()
    if "." not in s:
        return None
    code, mkt = s.split(".", 1)
    mkt = mkt.lower()
    if mkt not in MARKETS or len(code) != 6:
        return None
    return mkt, f"{mkt}{code}"


def is_a_share(symbol: str) -> bool:
    """只认沪深京 A 股代码段。vipdoc 和 7709 的列表里还有基金、债券、回购和上千只指数。"""
    code, _, mkt = symbol.upper().partition(".")
    if len(code) != 6 or not code.isdigit():
        return False
    if mkt == "SH":
        return code[:2] in ("60", "68")
    if mkt == "SZ":
        return code[:2] in ("00", "30")
    if mkt == "BJ":
        return code[0] in "48" or code[:2] == "92"
    return False


# 大盘风控、板块基准和回测基准要用的指数，与 datahub coreIndexes 一致。
CORE_INDEXES = (
    "000001.SH", "000300.SH", "000905.SH", "000852.SH", "000688.SH", "399001.SZ", "399006.SZ",
)


def volume_shares(raw, amount, low, high, lots: bool) -> int:
    """把源头成交量换成股。lots 是该源的默认单位（True 为手）。

    通达信不同周期、不同板块的单位并不统一，用成交额反推均价校验：均价应落在当日最低、最高价附近，
    默认单位对不上而另一种对得上时用另一种；两种都对不上（停牌、指数、缺成交额）按默认单位。
    """
    v = float(raw or 0)
    if v <= 0:
        return 0
    first, second = (100, 1) if lots else (1, 100)
    amt, lo, hi = float(amount or 0), float(low or 0), float(high or 0)
    if amt > 0 and lo > 0 and hi >= lo:
        for m in (first, second):
            if lo * 0.8 <= amt / (v * m) <= hi * 1.2:
                return int(round(v * m))
    return int(round(v * first))


BAR_MINUTES = {"1m": 1, "5m": 5, "15m": 15, "30m": 30, "60m": 60}


def bar_start(end: datetime, freq: str) -> datetime:
    """源头分钟线标的是结束时刻，本系统统一存开始时刻。"""
    return end - timedelta(minutes=BAR_MINUTES[freq])


# --- vipdoc -----------------------------------------------------------------

DAY_STRUCT = struct.Struct("<IIIIIfII")


def read_day_file(path: Path, start: str, end: str) -> list[dict]:
    out = []
    data = path.read_bytes()
    symbol = parse_symbol_file(path.name)
    if not symbol:
        return out
    for i in range(0, len(data) - 31, 32):
        date, o, h, l, c, amount, vol, _ = DAY_STRUCT.unpack_from(data, i)
        ymd = f"{date:08d}"
        if start and ymd < start.replace("-", ""):
            continue
        if end and ymd > end.replace("-", ""):
            continue
        try:
            t = datetime.strptime(ymd, "%Y%m%d").replace(tzinfo=SHANGHAI)
        except ValueError:
            continue
        out.append(
            {
                "symbol": symbol,
                "time": iso(t),
                "freq": "1d",
                "open": o / 100.0,
                "high": h / 100.0,
                "low": l / 100.0,
                "close": c / 100.0,
                # .day 的成交量单位就是股（pytdx 日线读取器对 A 股乘 0.01 才得到手）。
                "volume": volume_shares(vol, amount, l / 100.0, h / 100.0, lots=False),
                "amount": float(amount),
            }
        )
    return out


# 日期、分钟、开、高、低、收、成交额（元）、成交量（股）、保留。与 pytdx TdxLCMinBarReader 一致。
LC_STRUCT = struct.Struct("<HHfffffII")


def unpack_lc_date(zip_day: int, minutes: int) -> datetime | None:
    """还原分钟线的结束时刻。"""
    month = int((zip_day % 2048) / 100)
    year = (zip_day >> 11) + 2004
    day = (zip_day % 2048) % 100
    hour = minutes // 60
    minute = minutes % 60
    try:
        return datetime(year, month, day, hour, minute, tzinfo=SHANGHAI)
    except ValueError:
        return None


def read_lc_file(path: Path, freq: str, start: str, end: str) -> list[dict]:
    out = []
    data = path.read_bytes()
    symbol = parse_symbol_file(path.name)
    if not symbol:
        return out
    start_d = start.replace("-", "")
    end_d = end.replace("-", "")
    rec = LC_STRUCT.size
    for i in range(0, len(data) - rec + 1, rec):
        zip_day, minutes, o, h, l, c, amount, vol, _ = LC_STRUCT.unpack_from(data, i)
        t = unpack_lc_date(zip_day, minutes)
        if t is None:
            continue
        t = bar_start(t, freq)
        ymd = t.strftime("%Y%m%d")
        if start_d and ymd < start_d:
            continue
        if end_d and ymd > end_d:
            continue
        out.append(
            {
                "symbol": symbol,
                "time": iso(t),
                "freq": freq,
                "open": float(o),
                "high": float(h),
                "low": float(l),
                "close": float(c),
                "volume": volume_shares(vol, amount, l, h, lots=False),
                "amount": float(amount),
            }
        )
    return out


def vipdoc_last_date() -> str:
    """本机盘后数据的最后日期。优先看指数文件：个股可能停牌、退市，任取一只会误判成「没下载」。"""
    latest = ""
    for mkt, probes in (("sh", ("sh000001", "sh000300")), ("sz", ("sz399001", "sz399006")), ("bj", ("bj899050",))):
        folder = TDX_DIR / "vipdoc" / mkt / "lday"
        if not folder.is_dir():
            continue
        named = [folder / f"{x}.day" for x in probes if (folder / f"{x}.day").exists()]
        for p in named or list(folder.glob("*.day"))[:50]:
            try:
                size = p.stat().st_size
            except OSError:
                continue
            if size < 32:
                continue
            with p.open("rb") as f:
                f.seek(-32, os.SEEK_END)
                date = struct.unpack("<I", f.read(4))[0]
            ymd = f"{date:08d}"
            if ymd > latest:
                latest = ymd
    if not latest:
        return ""
    return f"{latest[:4]}-{latest[4:6]}-{latest[6:8]}"


def list_day_files() -> list[Path]:
    files = []
    for mkt in MARKETS:
        folder = TDX_DIR / "vipdoc" / mkt / "lday"
        if folder.is_dir():
            files.extend(folder.glob("*.day"))
    return files


def file_bars(body: dict):
    freq = body.get("freq") or "1d"
    start = body.get("start") or ""
    end = body.get("end") or start
    expect = body.get("expect") or ""
    symbols = body.get("symbols") or []
    last = vipdoc_last_date()
    stale = bool(expect) and last < expect
    bars: list[dict] = []
    if freq == "1d":
        files = list_day_files()
        want = None
        if symbols:
            want = set()
            for s in symbols:
                pair = code_to_file(s)
                if pair:
                    want.add(pair[1])
        for p in files:
            if want is not None and p.stem.lower() not in want:
                continue
            # 不点名时只给 A 股和核心指数：基金、债券价格是三位小数，按 /100 会放大十倍。
            if want is None:
                sym = parse_symbol_file(p.name)
                if not sym or not (is_a_share(sym) or sym in CORE_INDEXES):
                    continue
            bars.extend(read_day_file(p, start, end))
    else:
        suffix = "lc5" if freq == "5m" else "lc1"
        subdir = "fzline" if freq == "5m" else "minline"
        targets = symbols
        if not targets:
            return 400, {"error": "minute bars need symbols, or download full market first"}
        for s in targets:
            pair = code_to_file(s)
            if not pair:
                continue
            mkt, stem = pair
            path = TDX_DIR / "vipdoc" / mkt / subdir / f"{stem}.{suffix}"
            if not path.exists():
                alt = TDX_DIR / "vipdoc" / mkt / subdir / f"{stem}.{suffix[-1]}"
                path = alt if alt.exists() else path
            if path.exists():
                bars.extend(read_lc_file(path, freq, start, end))
    return 200, {"bars": bars, "last_date": last, "stale": stale}


def _read_gbk(path: Path) -> str:
    return path.read_text(encoding="gbk", errors="ignore")


def file_sectors():
    sectors = []
    names = {}
    incon = TDX_DIR / "incon.dat"
    if incon.exists():
        for line in _read_gbk(incon).splitlines():
            if "|" in line and not line.startswith("#"):
                code, name = line.split("|", 1)
                names[code.strip()] = name.strip()
    hy = TDX_DIR / "T0002" / "hq_cache" / "tdxhy.cfg"
    if hy.exists():
        groups: dict[str, list[str]] = {}
        for line in _read_gbk(hy).splitlines():
            parts = line.strip().split("|")
            if len(parts) < 3 or not parts[1].isdigit():
                continue
            mkt = {"0": "SZ", "1": "SH", "2": "BJ"}.get(parts[0], "SZ")
            code = parts[2].strip()
            if not code:
                continue
            groups.setdefault(code, []).append(f"{parts[1].zfill(6)}.{mkt}")
        for code, members in groups.items():
            sectors.append(
                {"code": code, "name": names.get(code, code), "kind": "industry", "members": members}
            )
    root = TDX_DIR / "T0002" / "blocknew"
    if root.is_dir():
        for p in root.glob("*.blk"):
            text = _read_gbk(p)
            members = []
            for line in text.splitlines():
                line = line.strip()
                if not line or line.startswith("#"):
                    continue
                if line[0] in "012" and len(line) >= 7 and line[1:7].isdigit():
                    market = {"1": "SH", "0": "SZ", "2": "BJ"}.get(line[0], "SZ")
                    members.append(f"{line[1:7]}.{market}")
            if members:
                sectors.append({"code": p.stem, "name": p.stem, "kind": "style", "members": members})
    if not sectors:
        return unavailable("没有板块文件，请在通达信里下载板块或盘后数据")
    return 200, {"sectors": sectors}


# --- 7709 -------------------------------------------------------------------

_tcp = None


def tcp_client():
    global _tcp
    if _tcp is not None:
        return _tcp
    from mootdx.quotes import Quotes

    _tcp = Quotes.factory(market="std", bestip=True, timeout=8)
    return _tcp


def to_symbol(code: str, market: int) -> str:
    code = str(code).zfill(6)
    if market == 1:
        return code + ".SH"
    if str(code).startswith("8") or str(code).startswith("4") or str(code).startswith("9"):
        return code + ".BJ"
    return code + ".SZ"


def tcp_quote_time(row, now: datetime) -> datetime | None:
    """保留源日期/时间；缺失或无法解析时保持未知，不能用请求时间冒充行情时间。"""
    value = row.get("servertime", "") or row.get("time", "")
    if isinstance(value, datetime):
        return value.replace(tzinfo=SHANGHAI) if value.tzinfo is None else value
    text = str(value or "").strip()
    if not text:
        return None
    try:
        # 完整日期必须保留，不能把前一交易日的时间移到今天。
        if len(text) >= 10 and text[4] == "-" and text[7] == "-":
            parsed = datetime.fromisoformat(text)
            return parsed.replace(tzinfo=SHANGHAI) if parsed.tzinfo is None else parsed
        # mootdx 的时间字段常只有 HH:MM:SS，沿用当日上海日期。
        return datetime.strptime(text[:8], "%H:%M:%S").replace(
            year=now.year, month=now.month, day=now.day, tzinfo=SHANGHAI
        )
    except (TypeError, ValueError):
        return None


def tcp_snapshots(symbols: list[str]):
    client = tcp_client()
    if not symbols:
        # datahub 会带上名单；直接调用时才现取列表。
        symbols = [x["symbol"] for x in tcp_securities_items()]
    # 按代码段推断市场会把 000001.SH（上证指数）当成平安银行，指数不走这里，由新浪、腾讯补。
    codes = [s.split(".")[0] for s in symbols if is_a_share(s)]
    items = []
    for i in range(0, len(codes), 80):
        df = client.quotes(symbol=codes[i : i + 80])
        if df is None or getattr(df, "empty", True):
            continue
        for _, row in df.iterrows():
            code = str(row.get("code", row.get("symbol", "")))
            market = int(row.get("market", 1 if code.startswith("6") else 0))
            last = float(row.get("price", 0) or 0)
            if last <= 0:
                continue
            t = tcp_quote_time(row, datetime.now(SHANGHAI))
            vol = volume_shares(
                row.get("vol", 0), row.get("amount", 0), row.get("low", 0), row.get("high", 0), lots=True
            )
            items.append(
                {
                    "symbol": to_symbol(code, market),
                    "time": iso(t) if t is not None else None,
                    "stale": t is None,
                    "pre_close": float(row.get("last_close", 0) or 0),
                    "open": float(row.get("open", 0) or 0),
                    "high": float(row.get("high", 0) or 0),
                    "low": float(row.get("low", 0) or 0),
                    "last": last,
                    "volume": vol,
                    "amount": float(row.get("amount", 0) or 0),
                    "bid": [
                        [float(row.get(f"bid{j}", 0) or 0), float(row.get(f"bid_vol{j}", 0) or 0) * 100]
                        for j in range(1, 6)
                    ],
                    "ask": [
                        [float(row.get(f"ask{j}", 0) or 0), float(row.get(f"ask_vol{j}", 0) or 0) * 100]
                        for j in range(1, 6)
                    ],
                }
            )
    return 200, {"items": items}


def _tcp_bj_items(client) -> list[dict]:
    """BJ 证券枚举（gap⑤/S10）：绕 mootdx 高层包装走 pytdx 原生接口。

    已核实本机 mootdx 0.11.7：Stocks.stocks(market) 对 market=2 直接 raise
    MootdxValidationException（只放行 0/1），而 stock_count() 放行 0/1/2、
    底层 client.get_security_list(market=2, start=) 协议层支持 BJ——故按
    stock_count 真分页整取。失败分级钉死：计数失败（或整表为空）→ 返回空、
    调用侧标 skipped_markets=["BJ"]，绝不拿空表冒充「BJ 无证券」；
    中间断页 → 保留已取前缀、仅告警（部分枚举优于整体缺失，不标 skipped）。
    注：920 开头的新号段在 mootdx get_stock_market 里会被推断成 SH，
    这批代码的 quote/bars 会静默缺数（不会张冠李戴：SH 无同码证券）；
    待 mootdx 上游支持前按已知边界接受，枚举本身不受影响。
    """
    items: list[dict] = []
    try:
        count = int(client.stock_count(market=2) or 0)
    except Exception as e:
        logger.warning("tdx_tcp BJ 证券计数失败，BJ 市场本轮整体跳过（显式缺失）：%s", e)
        return items
    for start in range(0, count, 1000):
        try:
            rows = client.client.get_security_list(market=2, start=start)
        except Exception as e:
            logger.warning("tdx_tcp BJ 证券分页中断 start=%d，保留已取 %d 只：%s", start, len(items), e)
            break
        if not rows:
            # 中间页为空即停。start < count 恒成立（计数承诺仍有券），这里空页不是
            # 「正常翻到底」而是真实 pytdx 的失败形态——静默返空不抛错（W3 复核第⑧条）。
            # 不告警就和「BJ 恰好只有这么几只」无法区分，必须显式留痕；
            # 仍按部分枚举保留已取前缀，不标 skipped（部分覆盖优于整体缺失）。
            logger.warning(
                "tdx_tcp BJ 证券分页中途空页 start=%d（计数承诺 %d 只），保留已取 %d 只",
                start, count, len(items),
            )
            break
        for row in rows:
            code = str(row.get("code", "")).zfill(6)
            name = str(row.get("name", "") or row.get("code", ""))
            items.append({"symbol": f"{code}.BJ", "name": name, "market": "BJ"})
    return items


def tcp_securities_items() -> list[dict]:
    client = tcp_client()
    items = []
    # SH/SZ：已核实 mootdx 0.11.7 stocks() 内部按 stock_count 全量翻页
    # （range(0, counts, 1000) 循环 get_security_list），一次调用拿整市场；
    # 旧版这里套「while True 单页即 break」死壳，易让人误以为各地仍要手动翻页。
    for market, suffix in ((1, "SH"), (0, "SZ")):
        df = client.stocks(market=market)
        if df is None or getattr(df, "empty", True):
            continue
        for _, row in df.iterrows():
            code = str(row.get("code", "")).zfill(6)
            # 7709 列表含基金、债券、指数，共两万多条；混进 stock_basic 会让覆盖率分母翻几倍，日线全部判失败。
            if not is_a_share(f"{code}.{suffix}"):
                continue
            name = str(row.get("name", "") or row.get("code", ""))
            items.append({"symbol": f"{code}.{suffix}", "name": name, "market": suffix})
    items.extend(_tcp_bj_items(client))
    return items


def tcp_securities():
    items = tcp_securities_items()
    if len(items) < 100:
        return unavailable("7709 证券列表过短，主站可能不可用")
    bj = sum(1 for x in items if x["market"] == "BJ")
    body = {"items": items}
    if bj == 0:
        # BJ 整市场本轮未取到：显式标 skipped_markets，不让「全市场」清单静默缺一个市场。
        # Go 消费端（datahub pyworker.go）只解 items 键，新增字段向后兼容。
        logger.warning("tdx_tcp 证券枚举：BJ 市场本轮无数据（计数失败或服务器不支持），skipped_markets 已显式标注")
        body["skipped_markets"] = ["BJ"]
    return 200, body


def tcp_bars(body: dict):
    client = tcp_client()
    freq = body.get("freq") or "1d"
    start = body.get("start") or ""
    end = body.get("end") or start
    symbols = body.get("symbols") or []
    if not symbols:
        symbols = [x["symbol"] for x in tcp_securities_items()]
    # 协议里 0 是 5 分钟、1 是 15 分钟、8 是 1 分钟、9 是日线（pytdx params.py）。
    frequency = {"1d": 9, "1m": 8, "5m": 0}.get(freq)
    if frequency is None:
        return 400, {"error": "tdx_tcp 不支持该频率", "freq": freq}
    bars = []
    for s in symbols:
        code = s.split(".")[0]
        df = client.bars(symbol=code, frequency=frequency, offset=800)
        if df is None or getattr(df, "empty", True):
            continue
        for _, row in df.iterrows():
            dt = row.get("datetime") or row.get("date")
            if hasattr(dt, "to_pydatetime"):
                t = dt.to_pydatetime()
            else:
                t = datetime.fromisoformat(str(dt)[:19])
            if t.tzinfo is None:
                t = t.replace(tzinfo=SHANGHAI)
            if freq != "1d":
                t = bar_start(t, freq)
            ymd = t.strftime("%Y-%m-%d")
            if start and ymd < start:
                continue
            if end and ymd > end:
                continue
            bars.append(
                {
                    "symbol": s,
                    "time": iso(t.replace(hour=0, minute=0, second=0) if freq == "1d" else t),
                    "freq": freq,
                    "open": float(row.get("open", 0) or 0),
                    "high": float(row.get("high", 0) or 0),
                    "low": float(row.get("low", 0) or 0),
                    "close": float(row.get("close", 0) or 0),
                    "volume": volume_shares(
                        row.get("vol", 0), row.get("amount", 0), row.get("low", 0), row.get("high", 0), lots=True
                    ),
                    "amount": float(row.get("amount", 0) or 0),
                }
            )
    last = max((b["time"][:10] for b in bars), default="")
    expect = body.get("expect") or ""
    return 200, {"bars": bars, "last_date": last, "stale": bool(expect) and last < expect}


def _xdxr_date(row) -> str:
    y, m, d = _f(row.get("year")), _f(row.get("month")), _f(row.get("day"))
    if y and m and d:
        return f"{int(y):04d}-{int(m):02d}-{int(d):02d}"
    return str(row.get("date", row.get("datetime", "")) or "")[:10]


def ex_right_price(prev_close: float, row) -> float | None:
    """除权除息参考价 = (前收 − 每股现金红利 + 配股价 × 每股配股) / (1 + 每股送转 + 每股配股)。源头按每 10 股给出。"""
    cash = (_f(row.get("fenhong")) or 0) / 10.0
    bonus = (_f(row.get("songzhuangu")) or 0) / 10.0
    rights = (_f(row.get("peigu")) or 0) / 10.0
    rights_price = _f(row.get("peigujia")) or 0
    if cash == bonus == rights == 0:
        return None
    ref = (prev_close - cash + rights_price * rights) / (1 + bonus + rights)
    return ref if ref > 0 else None


def tcp_adj(body: dict):
    """当日除权比例：前收 / 除权参考价，没有除权的股票为 1。

    只给比例不给累计值：7709 的累计因子起点与 Tushare 不同，两源互换时直接写入会让后复权价凭空跳变。
    累计由 datahub 接着上一交易日的因子乘出来。取不到前收的股票进 skipped，不猜。
    """
    client = tcp_client()
    day = str(body.get("date") or "")[:10]
    if not day:
        return 400, {"error": "adj_factor 需要 date"}
    items, skipped = [], []
    for s in body.get("symbols") or []:
        if not is_a_share(s):
            continue
        code = s.split(".")[0]
        df = client.xdxr(symbol=code)
        if df is None:
            skipped.append(s)
            continue
        # category 1 才是除权除息，其余是股本变动、权证等，不影响价格。
        events = [
            row
            for _, row in df.iterrows()
            if _xdxr_date(row) == day and int(_f(row.get("category")) or 1) == 1
        ]
        ratio = 1.0
        if events:
            prev = _prev_close(client, code, day)
            for row in events:
                ref = ex_right_price(prev, row) if prev else None
                if ref is None:
                    if prev is None:
                        ratio = None
                        break
                    continue
                ratio *= prev / ref
                prev = ref
        if ratio is None:
            skipped.append(s)
            continue
        items.append({"symbol": s, "date": day, "ratio": ratio})
    return 200, {"items": items, "skipped": skipped}


def tcp_corp_actions(body: dict):
    """区间内的除权除息方案，每股口径、税前。取不到资料或除权前收盘价的股票进 skipped，不猜。"""
    client = tcp_client()
    start, end = str(body.get("from") or "")[:10], str(body.get("to") or "")[:10]
    if not start or not end:
        return 400, {"error": "corp_actions 需要 from 和 to"}
    items, skipped = [], []
    for s in body.get("symbols") or []:
        if not is_a_share(s):
            continue
        code = s.split(".")[0]
        df = client.xdxr(symbol=code)
        if df is None:
            skipped.append(s)
            continue
        found: dict[str, dict] = {}
        for _, row in df.iterrows():
            day = _xdxr_date(row)
            if not (start <= day <= end) or int(_f(row.get("category")) or 1) != 1:
                continue
            # 源头按每 10 股给出；同一天多行时分红、送转相加。
            cash = (_f(row.get("fenhong")) or 0) / 10.0
            bonus = (_f(row.get("songzhuangu")) or 0) / 10.0
            rights = (_f(row.get("peigu")) or 0) / 10.0
            if cash == bonus == rights == 0:
                continue
            it = found.setdefault(day, {"cash": 0.0, "bonus": 0.0, "rights": 0.0, "rights_price": 0.0})
            it["cash"] += cash
            it["bonus"] += bonus
            if rights:
                it["rights"] += rights
                it["rights_price"] = _f(row.get("peigujia")) or 0
        for day, it in sorted(found.items()):
            prev = _prev_close(client, code, day)
            if prev is None:
                skipped.append(s)
                continue
            items.append({"symbol": s, "date": day, "prev_close": prev, **it})
    return 200, {"items": items, "skipped": skipped}


def _prev_close(client, code: str, day: str) -> float | None:
    df = client.bars(symbol=code, frequency=9, offset=800)
    if df is None or getattr(df, "empty", True):
        return None
    prev = None
    for _, row in df.iterrows():
        if str(row.get("datetime") or row.get("date") or "")[:10] >= day:
            break
        prev = _f(row.get("close"))
    return prev if prev and prev > 0 else None


# --- 官方本地接口 -----------------------------------------------------------

def local_reason() -> str:
    plugin = TDX_DIR / "PYPlugins"
    if not plugin.is_dir():
        return "安装目录没有 PYPlugins，正式版通达信没有官方 Python 接口"
    return "未连上已打开的通达信客户端"


def local_snapshot(_body):
    return unavailable(local_reason())


def local_bars(_body):
    return unavailable(local_reason())


def local_securities():
    return unavailable(local_reason())


# --- AkShare ----------------------------------------------------------------


def pct_chg_from_closes(closes) -> float | None:
    """两根收盘实算涨跌幅 %，closes 按时间升序（最新在最后）。

    数据纪律：样本不足两根或基准收盘非正 → None（显式缺失），绝不返回 0 冒充。
    """
    vals = [float(c) for c in closes if c is not None]
    if len(vals) < 2:
        return None
    prev, cur = vals[-2], vals[-1]
    if prev <= 0:
        return None
    return (cur - prev) / prev * 100.0


def usdcny_pct_chg(ak) -> float | None:
    """美元兑人民币涨跌幅：currency_hist 最近两根收盘实算；拿不到返回 None。"""
    try:
        end = datetime.now(SHANGHAI).strftime("%Y%m%d")
        start = (datetime.now(SHANGHAI) - timedelta(days=14)).strftime("%Y%m%d")
        df = ak.currency_hist(symbol="usd-cny", start_date=start, end_date=end)
        if df is None or getattr(df, "empty", True) or "收盘" not in df.columns:
            return None
        return pct_chg_from_closes(df["收盘"].dropna().tolist())
    except Exception:
        return None


def ak_fn(ak, *names):
    """按顺序取第一个存在的接口。akshare 会改名、移除接口（1.20.42 移除了 *_yearly 宏观序列）。"""
    for name in names:
        fn = getattr(ak, name, None)
        if fn is not None:
            return fn
    raise AttributeError("akshare 没有接口：" + " / ".join(names))


# 名称须是 akshare index_global_em_symbol_map 的键；右侧是本系统代码，两者都不要随意改。
GLOBAL_INDEXES = (
    ("道琼斯", "DJI"),
    ("标普500", "SPX"),
    ("纳斯达克", "IXIC"),
    ("恒生指数", "HSI"),
    ("国企指数", "HSCEI"),
    ("日经225", "N225"),
    ("韩国KOSPI", "KS11"),
    ("德国DAX30", "GDAXI"),
    ("英国富时100", "FTSE"),
    ("美元指数", "UDI"),
    ("路透CRB商品指数", "CRB"),
)
# 平时回写 5 天。首次部署可临时设为 600 回补一次：外围影响系数要至少 60 个交易日的外盘收盘才估得出来。
# 上限 700：再多会超过 PostgreSQL 单条语句的参数个数。
GLOBAL_DAYS = min(700, max(5, int(os.environ.get("PYWORKER_GLOBAL_DAYS", "5") or 5)))
GLOBAL_GAP = 1.5  # 秒，东财 hist 接口连续请求的间隔


def ak_global():
    """外围行情：东财全球指数 hist（中文名）+ 汇率 + 费城半导体。单项失败只缺这一项。"""
    import time
    import akshare as ak

    items = []

    def add(code: str, name: str, trade_date, close, pct) -> None:
        try:
            c = float(close or 0)
        except (TypeError, ValueError):
            return
        # 日期取不到就丢：填今天会把旧收盘冒充成最新一日。
        day = ymd_or_none(trade_date)
        if not c > 0 or day is None or any(x["code"] == code and x["trade_date"] == day for x in items):
            return
        item = {"code": code, "name": name, "trade_date": day, "close": c}
        if pct not in (None, ""):
            try:
                v = float(pct)
                if v == v:  # not NaN
                    item["pct_chg"] = v
            except (TypeError, ValueError):
                pass
        items.append(item)

    def pct_from_closes(closes: list) -> float | None:
        return pct_chg_from_closes(closes)

    # 1) 东财全球指数历史末行（中文 symbol；限速 + 重试）。全部都要：恒生、日经、A50 直接影响次日开盘，
    # 旧版凑满 3 个就停，港股和亚太永远采不到。
    for sym_name, code in GLOBAL_INDEXES:
        ok = False
        for attempt in range(2):
            try:
                time.sleep(GLOBAL_GAP * (1 + attempt * 2))
                df = ak.index_global_hist_em(symbol=sym_name)
                if df is None or getattr(df, "empty", True):
                    break
                # 回写最近几天：早上 8 点多取数时日韩已开盘，当天那行只是盘中价，靠次日重取改成收盘价。
                df = df.dropna(subset=["日期", "最新价"])
                closes = [float(x) for x in df["最新价"].tolist()]
                for i in range(max(0, len(df) - GLOBAL_DAYS), len(df)):
                    pct = pct_from_closes(closes[max(0, i - 1) : i + 1])
                    row = df.iloc[i]
                    add(code, str(row.get("名称", sym_name)), row["日期"], closes[i], pct)
                ok = any(x["code"] == code for x in items)
                break
            except Exception as e:
                logger.warning("ak_global hist %s attempt=%d: %s", sym_name, attempt + 1, e)
        if not ok:
            logger.warning("ak_global hist %s gave up", sym_name)

    # 2) 快照兜底（偶发可用，失败忽略）
    if len({x["code"] for x in items}) < 3:
        try:
            df = ak.index_global_spot_em()
            if df is not None and not df.empty:
                want = {"道琼斯": "DJI", "标普500": "SPX", "纳斯达克": "IXIC", "恒生": "HSI", "日经": "N225", "美元指数": "UDI"}
                for _, row in df.iterrows():
                    name = str(row.get("名称", ""))
                    for key, code in want.items():
                        if key in name and not any(x["code"] == code for x in items):
                            add(code, name, row.get("最新行情时间"), row.get("最新价"), row.get("涨跌幅"))
        except Exception as e:
            logger.warning("ak_global index_global_spot_em: %s", e)

    # 3) 美元兑人民币（中行序列若过旧则丢弃）
    if not any(x["code"] == "USDCNH" for x in items):
        try:
            try:
                df = ak_fn(ak, "fx_boc_rate_sina", "currency_boc_sina")(symbol="美元")
            except TypeError:
                df = ak_fn(ak, "fx_boc_rate_sina", "currency_boc_sina")()
            if df is not None and not df.empty:
                row = df.iloc[-1]
                mid = row.get("央行中间价", row.get("中行折算价"))
                try:
                    mid_f = float(mid)
                    close = mid_f / 100.0 if mid_f > 20 else mid_f
                except (TypeError, ValueError):
                    close = None
                day = ymd_or_none(row.get("日期")) or ""
                # 丢弃明显陈旧的中间价（44 上无参序列曾停在 2023）
                if day >= (datetime.now(SHANGHAI) - timedelta(days=14)).strftime("%Y-%m-%d"):
                    pct = usdcny_pct_chg(ak)
                    if pct is None:
                        logger.warning("ak_global: USDCNH pct_chg 上一收盘不可得，载荷缺键（T12c 后落 NULL，不再冒充 0）")
                    add("USDCNH", "美元兑人民币", day, close, pct)
                else:
                    logger.warning("ak_global USDCNH stale date=%s skipped", day)
        except Exception as e:
            logger.warning("ak_global USDCNH: %s", e)

    # 4) 费城半导体：A 股芯片链的隔夜映射
    if not any(x["code"] == "SOX" for x in items):
        try:
            df = ak_fn(ak, "index_us_sox_em", "macro_global_sox_index")()
            if df is not None and not df.empty:
                row = df.iloc[-1]
                add("SOX", "费城半导体指数", row.get("日期"), row.get("最新值"), row.get("涨跌幅"))
        except Exception as e:
            logger.warning("ak_global SOX: %s", e)

    if len(items) < 1:
        return unavailable("AkShare 外围接口不可用")
    return 200, {"items": items}


# 代码、中文名、单位、接口、取值列。列名固定写死：按「最后一列、最后一行」取会拿到前值或最早一期。
MACRO_SERIES = (
    ("CPI_YOY", "CPI同比", "%", "macro_china_cpi", "全国-同比增长"),
    ("PPI_YOY", "PPI同比", "%", "macro_china_ppi", "当月同比增长"),
    ("PMI_MFG", "制造业PMI", "", "macro_china_pmi", "制造业-指数"),
    ("PMI_SVC", "非制造业PMI", "", "macro_china_pmi", "非制造业-指数"),
)
MACRO_MONTHS = 24


def month_or_none(value) -> str | None:
    """「2026年11月份」→ 2026-11-01。"""
    m = re.match(r"^\s*(\d{4})\D{0,2}(\d{1,2})\s*月", str(value or ""))
    if not m or not 1 <= int(m[2]) <= 12:
        return None
    return f"{m[1]}-{int(m[2]):02d}-01"


def ak_macro():
    """宏观月度序列，返回最近两年。date 是统计月份首日，不是公布日；公布日源头没有给出。"""
    import akshare as ak

    items = []
    for code, name, unit, api, col in MACRO_SERIES:
        try:
            df = ak_fn(ak, api)()
        except Exception as e:
            logger.warning("ak_macro %s: %s", code, e)
            continue
        if df is None or getattr(df, "empty", True) or "月份" not in df.columns or col not in df.columns:
            logger.warning("ak_macro %s: 空表或缺少列 %s", code, col)
            continue
        rows = []
        for _, row in df.iterrows():
            day, value = month_or_none(row["月份"]), _f(row[col])
            if day and value is not None:
                rows.append({"code": code, "name": name, "date": day, "value": value, "unit": unit})
        items.extend(sorted(rows, key=lambda x: x["date"])[-MACRO_MONTHS:])
    if not items:
        return unavailable("AkShare 宏观接口不可用")
    return 200, {"items": items}


def seal_time(ymd: str, value) -> str:
    """「092503」这类时分秒转带时区时间；空或 0 返回空串。"""
    text = str(value or "").split(".")[0].zfill(6)
    if not text.isdigit() or int(text) == 0:
        return ""
    try:
        return iso(datetime.strptime(ymd + text, "%Y%m%d%H%M%S"))
    except ValueError:
        return ""


def ak_limit_pool(qs: dict):
    import akshare as ak

    date = (qs.get("date") or [datetime.now(SHANGHAI).strftime("%Y-%m-%d")])[0].replace("-", "")
    pool = (qs.get("pool") or ["up"])[0]
    fn = {
        "up": ak.stock_zt_pool_em,
        "down": ak.stock_zt_pool_dtgc_em,
        "broken": ak.stock_zt_pool_zbgc_em,
    }.get(pool)
    if fn is None:
        return 400, {"error": "unknown pool"}
    try:
        df = fn(date=date)
    except Exception as e:
        return unavailable(str(e))
    items = []
    if df is None or getattr(df, "empty", True):
        return 200, {"items": []}
    for _, row in df.iterrows():
        code = str(row.get("代码", "")).zfill(6)
        if not code.isdigit():
            continue
        mkt = "SH" if code.startswith("6") else ("BJ" if code[0] in "489" else "SZ")
        items.append(
            {
                "symbol": f"{code}.{mkt}",
                "name": str(row.get("名称", "")),
                "close": _f(row.get("最新价")),
                "pct_chg": _f(row.get("涨跌幅")),
                "amount": _f(row.get("成交额")),
                # 三个池列名不同：涨停池「封板资金/连板数/炸板次数」，跌停池「封单资金/连续跌停/开板次数」。
                "seal_amount": _f(row.get("封板资金", row.get("封单资金"))) or 0.0,
                "first_seal_at": seal_time(date, row.get("首次封板时间")),
                "last_seal_at": seal_time(date, row.get("最后封板时间")),
                "open_count": int(_f(row.get("炸板次数", row.get("开板次数"))) or 0),
                "consecutive": int(_f(row.get("连板数", row.get("连续跌停"))) or 0),
                "reason": str(row.get("涨停原因类别", row.get("所属行业", "")) or ""),
            }
        )
    return 200, {"items": items}


def ak_minute(qs: dict):
    import akshare as ak

    symbol = (qs.get("symbol") or [""])[0]
    freq = (qs.get("freq") or ["1m"])[0]
    start = (qs.get("start") or [""])[0]
    end = (qs.get("end") or [""])[0]
    code = symbol.split(".")[0]
    period = "1" if freq == "1m" else "5"
    try:
        df = ak.stock_zh_a_hist_min_em(symbol=code, period=period, start_date=start, end_date=end)
    except Exception as e:
        return unavailable(str(e))
    bars = []
    if df is None or getattr(df, "empty", True):
        return 200, {"bars": []}
    for _, row in df.iterrows():
        # 东财分钟时间是结束时刻。1 分钟表开头多一行 09:30（集合竞价成交），并进 09:30 开始的那一根，与通达信一致。
        end_at = datetime.fromisoformat(str(row.iloc[0])[:19]).replace(tzinfo=SHANGHAI)
        t = end_at if (end_at.hour, end_at.minute) == (9, 30) else bar_start(end_at, freq)
        bars.append(
            {
                "symbol": symbol,
                "time": iso(t),
                "freq": freq,
                "open": float(row.get("开盘", 0) or 0),
                "high": float(row.get("最高", 0) or 0),
                "low": float(row.get("最低", 0) or 0),
                "close": float(row.get("收盘", 0) or 0),
                "volume": int(float(row.get("成交量", 0) or 0)) * 100,
                "amount": float(row.get("成交额", 0) or 0),
            }
        )
    if len(bars) > 1 and bars[0]["time"] == bars[1]["time"]:
        auction, first = bars.pop(0), bars[0]
        first["open"] = auction["open"] or first["open"]
        first["high"], first["low"] = max(auction["high"], first["high"]), min(auction["low"], first["low"])
        first["volume"] += auction["volume"]
        first["amount"] += auction["amount"]
    return 200, {"bars": bars}


def _f(v):
    try:
        if v is None:
            return None
        f = float(v)
        # NaN / 无穷大序列化后不是合法 JSON，Go 端会整包解码失败。
        return f if math.isfinite(f) else None
    except (TypeError, ValueError):
        return None


def _pct(v):
    f = _f(v)
    return None if f is None else f * 100.0


# --- Baostock -----------------------------------------------------------------
# 角色定位：盘后回补冗余（链末兜底）+ 财务三表。生命周期决策＝进程级单登录+全局互斥锁：
# baostock SDK 是模块级共享 socket，非线程安全，而 ThreadingHTTPServer 每请求新线程，
# 锁把整个 login-check+query+翻页串行化；否决「线程局部队列」（无关闭钩子、失败显式化
# 成本高）与「每请求重登」（握手 200-500ms × 全市场回补不可行）。串行吞吐对晚间批量足够。
# 断线码（-10001/-10002）锁内重登并重试一次；仍失败返回 UnavailableError 契约（503）。

_bs_lock = threading.Lock()
_bs = {"mod": None, "logged_in": False}
# baostock 断线/未登录错误码：服务方夜间维护踢线时出现。
_BS_DISCONNECT_CODES = ("-10001", "-10002")

_BS_FREQS = {"1d": "d", "1w": "w", "1M": "m", "5m": "5", "15m": "15", "30m": "30", "60m": "60"}


def bs_module():
    """惰性 import；未安装时返回 None，由处理器转 503 unavailable（不落 500 兜底）。"""
    if _bs["mod"] is None:
        try:
            import baostock as bs
        except ImportError:
            return None
        _bs["mod"] = bs
    return _bs["mod"]


def _bs_symbol(code: str) -> str | None:
    """600519.SH → sh.600519（baostock 代码形）。

    BJ 市场不支持：返回 None，调用点显式进 skipped（静默丢与拿错市场数据都禁止）。
    BJ 回补改走 tdx_tcp（枚举/取数已支持 BJ，见 _tcp_bj_items）或东财链，
    不要在 baostock 链硬凑。S10 明示口径。
    """
    s = code.strip().upper()
    if "." not in s:
        return None
    num, mkt = s.split(".", 1)
    if mkt == "BJ":
        return None
    if mkt in ("SH", "SZ") and num.isdigit():
        return f"{mkt.lower()}.{num}"
    return None


def _bs_rows(rs) -> list[dict]:
    """把 ResultData 翻页成 list[dict]（fields 顺序即 get_row_data 顺序）。"""
    rows = []
    while rs.error_code == "0" and rs.next():
        rows.append(dict(zip(rs.fields, rs.get_row_data())))
    return rows


def bs_query_locked(fn):
    """锁内确保登录后执行 fn(bs)；断线码触发一次锁内重登+重试。
    返回 (result, None)；失败返回 (None, reason)。"""
    with _bs_lock:
        bs = bs_module()
        if bs is None:
            return None, "未安装 baostock，见 pyworker/requirements.txt"
        if not _bs["logged_in"]:
            lg = bs.login()
            if getattr(lg, "error_code", "-1") != "0":
                return None, f"baostock 登录失败：{getattr(lg, 'error_msg', '')}"
            _bs["logged_in"] = True
        rs = fn(bs)
        if getattr(rs, "error_code", "-1") in _BS_DISCONNECT_CODES:
            # 断线：锁内重登并重试一次；仍失败交上层显式化。
            _bs["logged_in"] = False
            lg = bs.login()
            if getattr(lg, "error_code", "-1") != "0":
                return None, f"baostock 重登失败：{getattr(lg, 'error_msg', '')}"
            _bs["logged_in"] = True
            rs = fn(bs)
        if getattr(rs, "error_code", "-1") != "0":
            return None, f"baostock 查询失败：{getattr(rs, 'error_code', '')} {getattr(rs, 'error_msg', '')}"
        return rs, None


def bs_bars(body: dict):
    freq_in = body.get("freq") or "1d"
    freq = _BS_FREQS.get(freq_in)
    if freq is None:
        # 不支持的频率（如 1m/3m）显式 400：显式缺失，不冒充能取。
        return 400, {"error": "baostock 不支持该频率", "freq": freq_in}
    start = body.get("start") or ""
    end = body.get("end") or start
    expect = body.get("expect") or ""
    adjustflag = str(body.get("adjustflag") or "3")
    symbols = body.get("symbols") or []
    bs = bs_module()
    if bs is None:
        return unavailable("未安装 baostock，见 pyworker/requirements.txt")
    if not symbols:
        # 空名单补全：对 end 日 query_all_stock 拿当日在市代码。
        rs, reason = bs_query_locked(lambda m: m.query_all_stock(day=end))
        if rs is None:
            return unavailable(reason)
        symbols = []
        for row in _bs_rows(rs):
            code = str(row.get("code", ""))
            if code.startswith(("sh.", "sz.")):
                num = code.split(".", 1)[1]
                symbols.append(f"{num}.{code[:2].upper()}")
    fields = "date,code,open,high,low,close,preclose,volume,amount,tradestatus"
    if freq in ("5", "15", "30", "60"):
        fields = "date,time,code,open,high,low,close,volume,amount"
    bars: list[dict] = []
    skipped: list[str] = []
    for sym in symbols:
        code = _bs_symbol(sym)
        if code is None:
            # BJ/无法转换的代码显式列 skipped——不静默丢、不用烂数据冒充。
            skipped.append(sym)
            continue

        def fetch(m, c=code, f=freq):
            return m.query_history_k_data_plus(
                c, fields, start_date=start, end_date=end, frequency=f, adjustflag=adjustflag
            )

        rs, reason = bs_query_locked(fetch)
        if rs is None:
            return unavailable(reason)
        for row in _bs_rows(rs):
            date_s = str(row.get("date", ""))[:10]
            if not date_s:
                continue
            # 停牌日 baostock 也返回一行（价格沿用前收、无成交），其他源没有这一行；入库会变成假 K 线。
            if str(row.get("tradestatus", "1")).strip() == "0":
                continue
            if freq in ("5", "15", "30", "60"):
                # baostock 分钟 time 形如 20261016093500000（毫秒尾）。
                t_raw = str(row.get("time", ""))
                try:
                    # time 是结束时刻，统一换成开始时刻。
                    t = bar_start(datetime.strptime(t_raw[:14], "%Y%m%d%H%M%S").replace(tzinfo=SHANGHAI), freq_in)
                except ValueError:
                    continue
            else:
                try:
                    t = datetime.strptime(date_s, "%Y-%m-%d").replace(tzinfo=SHANGHAI)
                except ValueError:
                    continue
            bar = {
                "symbol": sym,
                "time": iso(t),
                "freq": freq_in,
                "open": _f(row.get("open")),
                "high": _f(row.get("high")),
                "low": _f(row.get("low")),
                "close": _f(row.get("close")),
                # volume 单位即股，不乘100（与 TDX 文件/TCP 口径不同，注意区分）；
                # 数值空串/坏值 → null（pre_close 可空），绝不用 0 冒充。
                "pre_close": _f(row.get("preclose")),
                "volume": (lambda v: int(v) if v is not None else None)(_f(row.get("volume"))),
                "amount": _f(row.get("amount")),
            }
            bars.append(bar)
    last = max((b["time"][:10] for b in bars), default="")
    return 200, {"bars": bars, "last_date": last, "stale": bool(expect) and last < expect, "skipped": skipped}


def _bs_quarters(since: str) -> list[tuple[int, int]]:
    """由 since→今天推出 (year, quarter) 列表（从旧到新）。"""
    try:
        d = datetime.strptime(since[:10], "%Y-%m-%d")
    except (TypeError, ValueError):
        d = datetime.now(SHANGHAI) - timedelta(days=180)
    now = datetime.now(SHANGHAI)
    y, q = d.year, (d.month - 1) // 3 + 1
    y2, q2 = now.year, (now.month - 1) // 3 + 1
    out = []
    while (y, q) <= (y2, q2):
        out.append((y, q))
        q += 1
        if q > 4:
            y, q = y + 1, 1
    return out


def bs_finance(body: dict):
    symbols = body.get("symbols") or []
    if not symbols:
        # finance 必填名单：全市场逐股×多季度×4 查询在串行锁下不可控，必须显式给。
        return 400, {"error": "bs_finance 需要 symbols"}
    since = body.get("since") or ""
    if not since:
        return 400, {"error": "bs_finance 需要 since（YYYY-MM-DD）"}
    periods = int(body.get("periods") or 5)
    if periods > 10:
        periods = 10
    quarters = _bs_quarters(since)[-periods:]
    bs = bs_module()
    if bs is None:
        return unavailable("未安装 baostock，见 pyworker/requirements.txt")
    items: list[dict] = []
    for sym in symbols:
        code = _bs_symbol(sym)
        if code is None:
            continue
        for year, quarter in quarters:
            merged = {"profit": None, "balance": None, "cashflow": None, "growth": None}

            def fetch_profit(m, c=code, y=year, q=quarter):
                return m.query_profit_data(code=c, year=y, quarter=q)

            rs, reason = bs_query_locked(fetch_profit)
            if rs is None:
                return unavailable(reason)
            profit = _bs_rows(rs)
            if not profit:
                continue
            merged["profit"] = profit[0]
            for name, query in (
                ("balance", "query_balance_data"),
                ("cashflow", "query_cash_flow_data"),
                ("growth", "query_growth_data"),
            ):
                fn = getattr(bs, query)

                def fetch(m, f=fn, c=code, y=year, q=quarter):
                    return f(code=c, year=y, quarter=q)

                rs, reason = bs_query_locked(fetch)
                if rs is None:
                    return unavailable(reason)
                rows = _bs_rows(rs)
                if rows:
                    merged[name] = rows[0]
            p = merged["profit"]
            stat_date = str(p.get("statDate", ""))[:10]
            # pub_date 优先 profit.pubDate，退化 growth 等行的 pubDate；缺失或早于 since 的行
            # skip——AnnDate 缺失不可入库（显式缺失纪律）。
            pub_date = str(p.get("pubDate", ""))[:10]
            if not pub_date:
                for name in ("balance", "cashflow", "growth"):
                    row = merged[name]
                    if row and str(row.get("pubDate", ""))[:10]:
                        pub_date = str(row.get("pubDate", ""))[:10]
                        break
            if not pub_date or (since and pub_date < since):
                continue
            g = merged["growth"] or {}
            items.append(
                {
                    "symbol": sym,
                    "end_date": stat_date,
                    "pub_date": pub_date,
                    "kind": "indicator",
                    # 金额单位元（baostock 原始口径），坏值 → null。
                    "net_profit": _f(p.get("netProfit")),
                    # baostock 的比率是小数（0.12 即 12%），本系统同比、ROE 一律用百分数。
                    "net_profit_yoy": _pct(g.get("YOYPNI")),
                    "roe": _pct(p.get("roeAvg")),
                    "eps": _f(p.get("epsTTM")),
                    "data": {k: (v or {}) for k, v in merged.items()},
                }
            )
    return 200, {"items": items}


# --- HTTP -------------------------------------------------------------------

def read_json(handler: BaseHTTPRequestHandler) -> dict:
    n = int(handler.headers.get("Content-Length") or 0)
    if n <= 0:
        return {}
    raw = handler.rfile.read(n)
    if not raw:
        return {}
    return json.loads(raw.decode("utf-8"))


# 与 Go 侧 pkg/internalhttp 同一套约定：同名环境变量、同名请求头、同样的最短长度。
TOKEN_ENV = "NT_INTERNAL_TOKEN"
TOKEN_HEADER = "X-Internal-Token"
MIN_TOKEN_LEN = 32


def internal_token() -> str:
    return os.environ.get(TOKEN_ENV, "").strip()


def is_loopback(host: str) -> bool:
    host = host.strip().strip("[]")
    if host.lower() == "localhost":
        return True
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        return False
    return (getattr(ip, "ipv4_mapped", None) or ip).is_loopback


def check_listen(host: str) -> None:
    """令牌太短，或没有令牌却要监听本机以外的地址，都拒绝启动。只听回环且没有令牌时行为不变。"""
    token = internal_token()
    if token and len(token) < MIN_TOKEN_LEN:
        raise SystemExit(f"pyworker 拒绝启动：{TOKEN_ENV} 短于 {MIN_TOKEN_LEN} 个字符（生成：openssl rand -hex 32）")
    if not token and not is_loopback(host):
        raise SystemExit(f"pyworker 拒绝启动：监听 {host!r} 会对本机以外开放，但没有设置 {TOKEN_ENV}。"
                         "请设成与后端相同的令牌，或改回 127.0.0.1")


class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        return

    def send(self, status: int, obj):
        body = json_bytes(obj)
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def need(self, role: str) -> bool:
        if role not in ROLES:
            self.send(404, {"error": "role disabled", "role": role})
            return False
        return True

    def authorized(self) -> bool:
        """配了令牌就逐请求核对；/healthz 供编排做健康检查，免令牌。"""
        want = internal_token()
        if not want or urlparse(self.path).path == "/healthz":
            return True
        got = self.headers.get(TOKEN_HEADER) or ""
        if hmac.compare_digest(got.encode("utf-8", "replace"), want.encode("utf-8")):
            return True
        # 请求体没有读，不能复用这条连接
        self.close_connection = True
        self.send(401, {"error": "unauthorized", "reason": "内部服务令牌缺失或不正确"})
        return False

    def do_GET(self):
        try:
            if self.authorized():
                self.handle_get()
        except Exception:
            # 不外泄异常文本与 traceback（对齐 source-worker/http_worker.py 纪律：
            # 堆栈里含内部路径与依赖细节）。响应体只给通用文案，全文进服务端日志。
            logger.error("pyworker GET %s 未捕获异常", self.path, exc_info=True)
            self.send(500, {"error": "internal error"})

    def do_POST(self):
        try:
            if self.authorized():
                self.handle_post()
        except Exception:
            logger.error("pyworker POST %s 未捕获异常", self.path, exc_info=True)
            self.send(500, {"error": "internal error"})

    def handle_get(self):
        u = urlparse(self.path)
        qs = parse_qs(u.query)
        if u.path == "/healthz":
            self.send(200, {"status": "ok", "roles": sorted(ROLES), "tdx_dir": str(TDX_DIR)})
            return
        routes = {
            "/file/sectors": ("file", file_sectors),
            "/tcp/securities": ("tcp", tcp_securities),
            "/ak/global": ("akshare", ak_global),
            "/ak/macro": ("akshare", ak_macro),
            "/api/securities": ("local", local_securities),
        }
        if u.path in routes:
            role, fn = routes[u.path]
            if not self.need(role):
                return
            status, obj = fn()
            self.send(status, obj)
            return
        if u.path == "/ak/limit_pool":
            if not self.need("akshare"):
                return
            self.send(*ak_limit_pool(qs))
            return
        if u.path == "/ak/minute":
            if not self.need("akshare"):
                return
            self.send(*ak_minute(qs))
            return
        self.send(404, {"error": "not found"})

    def handle_post(self):
        u = urlparse(self.path)
        body = read_json(self)
        routes = {
            "/api/snapshot": ("local", lambda: local_snapshot(body)),
            "/api/bars": ("local", lambda: local_bars(body)),
            "/file/bars": ("file", lambda: file_bars(body)),
            "/tcp/snapshot": ("tcp", lambda: tcp_snapshots(body.get("symbols") or [])),
            "/tcp/bars": ("tcp", lambda: tcp_bars(body)),
            "/tcp/adj_factor": ("tcp", lambda: tcp_adj(body)),
            "/tcp/corp_actions": ("tcp", lambda: tcp_corp_actions(body)),
            # Baostock 角色（盘后回补冗余 + 财务三表）：未装包走 503 unavailable，
            # 未启用角色走 need() 的 404 契约（role disabled）。
            "/bs/bars": ("baostock", lambda: bs_bars(body)),
            "/bs/finance": ("baostock", lambda: bs_finance(body)),
        }
        if u.path in routes:
            role, fn = routes[u.path]
            if not self.need(role):
                return
            self.send(*fn())
            return
        self.send(404, {"error": "not found"})


def main():
    host, port = LISTEN.rsplit(":", 1)
    check_listen(host)
    httpd = ThreadingHTTPServer((host, int(port)), Handler)
    print(f"pyworker {LISTEN} roles={sorted(ROLES)} tdx={TDX_DIR}", flush=True)
    httpd.serve_forever()


if __name__ == "__main__":
    main()
