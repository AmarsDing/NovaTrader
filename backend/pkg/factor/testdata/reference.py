"""因子参考实现（pandas），与 Go 版对账用。运行：python3 -I reference.py > reference.json
输入由两边相同的线性同余发生器生成，仓库里只存结果。"""
import json, numpy as np, pandas as pd
T, N = 300, 80
x = 20261225
def u():
    global x
    x = (x * 1103515245 + 12345) % 2147483648
    return x / 2147483648
O, C, P, A, W, M = (np.full((T, N), np.nan) for _ in range(6))
grp = [str(j % 5) for j in range(N)]
for j in range(N):
    p = 10 + 5 * u()
    for t in range(T):
        skip = u() < 0.02                      # 停牌
        o = p * (1 + 0.02 * (u() - 0.5)); c = o * (1 + 0.06 * (u() - 0.5)); w = 0.005 + 0.05 * u()
        if skip: continue
        O[t, j], C[t, j], P[t, j], W[t, j], M[t, j] = o, c, p, w, 1e9 * (1 + j)
        A[t, j] = w * 1e9 * (1 + j)
        p = c
        if u() < 0.01: p = c / 1.5             # 除权：下一日前收打折
O, C, P, A, W, M = (pd.DataFrame(v) for v in (O, C, P, A, W, M))
r = C / P - 1; oc = C / O - 1; ov = O / P - 1
m = dict(window=20, min_periods=15)
f = {
 'twrev20': -(r * W).rolling(**m).sum() / W.rolling(**m).sum(),
 'abturn': -(W.rolling(**m).mean() / W.rolling(window=250, min_periods=120).mean()),
 'turnvol': -W.rolling(**m).std(),
 'vol20': -r.rolling(**m).std(),
 'max5': -r.rolling(**m).apply(lambda v: np.sort(v[~np.isnan(v)])[-5:].mean(), raw=True),
 'illiq': np.log((r.abs() / A).rolling(**m).mean()),
 'ov20': np.log1p(ov).rolling(**m).sum(),
 'oc20': np.log1p(oc).rolling(**m).sum(),
 'pvcorr': -r.rolling(**m).corr(np.log(W)),
}
def rz(v):
    k = v.rank(pct=True); return (k - k.mean()) / k.std()
def neut(y, mv):
    ok = y.notna() & mv.notna(); D = pd.get_dummies(pd.Series(grp)).astype(float)
    X = np.column_stack([D[ok].values, mv[ok].values]); b = np.linalg.lstsq(X, y[ok].values, rcond=None)[0]
    e = pd.Series(np.nan, index=y.index); e[ok] = y[ok].values - X @ b; return e
def nw(v, lag):
    e = v - v.mean(); n = len(e); s = e @ e / n
    for l in range(1, lag + 1): s += 2 * (1 - l / (lag + 1)) * (e[l:] @ e[:-l]) / n
    return v.mean() / np.sqrt(s / n)
out = {'factors': {}, 'neutral': {}}
clean = lambda s: [None if not np.isfinite(v) else float(v) for v in s]
for k, v in f.items(): out['factors'][k] = {str(t): clean(v.iloc[t]) for t in (60, 180, 299)}
out['neutral'] = clean(neut(rz(f['vol20'].iloc[299]), np.log(M.iloc[299])))
nxt = r.shift(-1)
ic = pd.Series({t: f['vol20'].iloc[t].where(nxt.iloc[t].notna()).rank().corr(nxt.iloc[t].where(f['vol20'].iloc[t].notna()).rank()) for t in range(40, 299)})
out['ic'], out['nw_t4'] = clean(ic), float(nw(ic.values, 4))
print(json.dumps(out))
