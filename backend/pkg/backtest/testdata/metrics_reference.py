"""独立算例：不看 Go 实现，按论文定义重算回测指标，输出供 metrics_reference_test.go 断言。

DSR: Bailey & López de Prado (2014) The Deflated Sharpe Ratio。
PBO: Bailey, Borwein, López de Prado, Zhu (2015) CSCV。pbo_segment_mean 是对段 Sharpe 取均值的旧口径，
pbo 是原文口径：入选段拼接后再算 Sharpe。
用法：python3 metrics_reference.py
"""
import math
from itertools import combinations
from statistics import NormalDist

import numpy as np
import pandas as pd

N = NormalDist()


def rets(c, n):
    return np.array([
        0.0003 * (c + 1) + 0.012 * math.sin((i + 1) * (1.7 + 0.31 * c)) * (((i * 37 + c * 5) % 11) / 7)
        - (0.035 if (i + 3 * c) % 53 == 7 else 0.0)
        for i in range(n)
    ])


def dsr(r, rf, trials, trial_std=None):
    n, sd = len(r), r.std(ddof=1)
    sr = (r.mean() - rf / 252) / sd
    d = r - r.mean()
    g3 = (d**3).mean() / (d**2).mean() ** 1.5
    g4 = (d**4).mean() / (d**2).mean() ** 2
    star = 0.0
    if trials > 1:
        s = trial_std / math.sqrt(252) if trial_std else 1 / math.sqrt(n - 1)
        g = 0.5772156649015329
        star = s * ((1 - g) * N.inv_cdf(1 - 1 / trials) + g * N.inv_cdf(1 - 1 / (trials * math.e)))
    return N.cdf((sr - star) * math.sqrt(n - 1) / math.sqrt(1 - g3 * sr + (g4 - 1) / 4 * sr * sr))


def pbo(perf):
    k, s = perf.shape
    bad = tot = 0
    for j in combinations(range(s), s // 2):
        rest = [x for x in range(s) if x not in j]
        star = int(np.argmax(perf[:, list(j)].mean(axis=1)))
        rank = pd.Series(perf[:, rest].mean(axis=1)).rank().iloc[star]  # 1 = 最差
        w = rank / (k + 1)
        bad += math.log(w / (1 - w)) <= 0
        tot += 1
    return bad / tot


def segments(r, s):
    n = len(r)
    return [r[j * n // s:(j + 1) * n // s].mean() / r[j * n // s:(j + 1) * n // s].std() for j in range(s)]


r = rets(0, 260)
eq = 1e6 * np.cumprod(1 + r)
rf = 0.02
curve = np.concatenate([[1e6], eq])
peak = np.maximum.accumulate(curve)
tail = np.sort(r)
print("total", eq[-1] / 1e6 - 1)
print("annual", (eq[-1] / 1e6) ** (252 / 260) - 1)
print("sharpe", (r.mean() - rf / 252) / r.std(ddof=1) * math.sqrt(252))
print("sortino", (r.mean() - rf / 252) / math.sqrt((np.minimum(r - rf / 252, 0) ** 2).mean()) * math.sqrt(252))
print("maxdd", ((peak - curve) / peak).max())
print("cvar5", tail[:13].mean())
print("dsr1", dsr(r, rf, 1))
print("dsr200", dsr(r, rf, 200))
print("dsr200std", dsr(r, rf, 200, 0.5))
allr = [rets(c, 120) for c in range(12)]
print("pbo_segment_mean", pbo(np.array([segments(x, 8) for x in allr])))

bad = tot = 0
for j in combinations(range(8), 4):
    def sh(idx):
        x = [np.concatenate([a[q * 15:(q + 1) * 15] for q in idx]) for a in allr]
        return np.array([v.mean() / v.std(ddof=1) for v in x])
    ins, oos = sh(j), sh([q for q in range(8) if q not in j])
    w = pd.Series(oos).rank().iloc[int(np.argmax(ins))] / 13
    bad += w <= 0.5
    tot += 1
print("pbo", bad / tot)
