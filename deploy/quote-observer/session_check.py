"""按上海时间检查只读采集器盘中证据。只读容器日志或离线 gzip 文件，不访问业务接口。"""
import argparse,json,datetime as dt,collections,gzip,sys,subprocess
from pathlib import Path
p=argparse.ArgumentParser()
p.add_argument("day",type=dt.date.fromisoformat)
p.add_argument("--file",type=Path,help="提供 bj-YYYY-MM-DD.jsonl.gz 或导出的容器日志")
args=p.parse_args()
zone=dt.timezone(dt.timedelta(hours=8))
day=dt.datetime.combine(args.day,dt.time(),zone)
if args.file:
 data=gzip.open(args.file,"rt",encoding="utf8") if args.file.suffix=='.gz' else args.file.open(encoding='utf-8-sig')
else:
 data=subprocess.run(["docker","logs","--since",day.isoformat(),"--until",(day+dt.timedelta(days=1)).isoformat(),"nt-quote-observer"],capture_output=True,check=True,encoding="utf8").stdout.splitlines()
windows=[(34200,41400),(46800,54000)]
groups=[[],[]]
bad=[];sources=collections.Counter();accepted=0;changes=0
last=None
def parse(s):return dt.datetime.fromisoformat(s).astimezone(zone)
for line in data:
 if not line.strip():continue
 try:
  obj=json.loads(line);r=obj.get("Round",obj)
  now=parse(r["At"]);elapsed=r["ElapsedMs"]*.001;finish=now+dt.timedelta(seconds=elapsed)
 except (ValueError,KeyError,TypeError):
  bad.append(["parse",str(line)[:25]]);continue
 t=(now-day).total_seconds()
 indices=[i for i,(a,b)in enumerate(windows)if a<=t<b]
 if not indices:continue
 if r["Mode"]!="session" or r["TradingEnabled"] or r.get("Fault") or r["UniverseDate"]!=str(args.day) or not r["Accepted"] or not r["Source"] or r["Expected"]<3000 or r["Fresh"]<.95*r["Expected"] or r["BJ"]<=0 or r["Error"] or not r["Digest"]:
  bad.append([r["At"],r.get("Error") or "invalid-round"]);continue
 age=(finish-parse(r["Oldest"])).total_seconds()
 if age>10.2 or (parse(r["Newest"])-finish).total_seconds()>1 or elapsed>10:
  bad.append([r["At"],"age"]);continue
 if "BJ"in obj:
  names={s["Symbol"] for s in obj["BJ"] if s["Symbol"].endswith(".BJ") and not s["Stale"] and s["Last"]>0 and -1<=(finish-parse(s["Time"])).total_seconds()<=10.2}
  if len(names)!=r["BJ"]:bad.append([r["At"],"bj"]);continue
 if last and r["Source"]!=last:changes+=1
 last=r["Source"];accepted+=1;sources[last]+=1
 groups[indices[0]].append((finish-day).total_seconds())
gaps=[];slots=0;longest=0
for (a,b),times in zip(windows,groups):
 ts=[a]+sorted(times)+[b]
 for lo,hi in zip(ts,ts[1:]):
  if hi-lo>10:gaps.append([round(lo,3),round(hi,3)])
  longest=max(longest,hi-lo)
 slots+=len({int((v-a)//3) for v in times if a<=v<b})
ok=not bad and not gaps and all(groups)
print(json.dumps(dict(day=str(args.day),samples=accepted,sources=dict(sources),source_changes=changes,slots_3s=slots,total_slots=4800,max_gap_s=round(longest,3),gaps_over_10s=len(gaps),first_gaps=gaps[:8],rejected=len(bad),first_errors=bad[:8],continuous_10s=ok),ensure_ascii=False,indent=2))
sys.exit(0 if ok else 1)
