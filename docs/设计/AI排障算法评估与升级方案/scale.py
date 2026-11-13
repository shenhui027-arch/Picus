"""量级测试：日志量变大后，各种取数方式要花多少时间。

用法：python scale.py scale10k|scale100k
先用 gen_logs.py 推同名场景（只有基线日志）。结果写入 数据/scale-<场景>.json。
单机 Loki（镜像自带配置、单进程），数字只说明量级和相对关系。
"""
import json
import sys
import time

from rcaexp import Miner, count_total, loki_get, query_all_lines, query_lines

sc = sys.argv[1]
truth = json.load(open(f"数据/truth-{sc}.json", encoding="utf-8"))
NS = 10**9
end = int(truth["end"] * NS)
scope = f'{{scenario="{sc}"}}'
out = {"scenario": sc, "rate_per_min": truth["rate_per_min"], "lines": truth["lines"], "bytes": truth["bytes"]}


def timed(fn):
    t = time.time()
    v = fn()
    return v, round(time.time() - t, 2)


# 1. 下推统计总行数（不取原文）
for minutes in (1, 10):
    n, dt = timed(lambda: count_total(scope, end - minutes * 60 * NS, end))
    out[f"count_{minutes}m"] = {"lines": n, "seconds": dt}

# 2. 取原文：翻页取 2 万行
(rows, _), dt = timed(lambda: query_all_lines(scope, end - 10 * 60 * NS, end, cap=20000))
nbytes = sum(len(l.encode()) for _, l, _ in rows)
out["fetch_20k"] = {"lines": len(rows), "bytes": nbytes, "seconds": dt, "lines_per_s": round(len(rows) / dt)}

# 3. 原型的模板提取速度（Python，单线程；Go 实现会快一个量级，这里只当下限）
m = Miner()
_, dt = timed(lambda: [m.add(ns, l, lb) for ns, l, lb in rows])
out["mine_20k"] = {"templates": len(m.clusters), "seconds": dt, "lines_per_s": round(len(rows) / max(dt, 1e-6))}

# 4. 下推到 Loki 做「粗模板」计数：数字换成 N、截前 80 字符后按它分组，不取原文
tpl = '| label_format tpl=`{{ regexReplaceAll "[0-9]+" __line__ "N" | trunc 80 }}`'
for minutes in (1, 10):
    q = f'sum by (service_name, tpl) (count_over_time({scope} {tpl} [{minutes}m]))'
    try:
        d, dt = timed(lambda: loki_get("/loki/api/v1/query", {"query": q, "time": str(end)}, timeout=300))
        out[f"pushdown_{minutes}m"] = {"series": len(d["data"]["result"]), "seconds": dt}
    except Exception as e:  # 超过序列上限或超时都如实记下
        body = getattr(e, "read", lambda: b"")()[:200]
        out[f"pushdown_{minutes}m"] = {"error": f"{e} {body!r}"}

# 5. 原型的分片采样：10 分钟窗口，每分钟 150 行
def sample():
    rows = []
    for k in range(10):
        rows += query_lines(scope, end - (k + 1) * 60 * NS, end - k * 60 * NS, 150)
    return rows


rows, dt = timed(sample)
out["sliced_sample_10m"] = {"lines": len(rows), "seconds": dt}

# 6. 只取 warn 以上（行过滤由 Loki 做）
q = scope + ' | detected_level=~"error|warn"'
n, dt1 = timed(lambda: count_total(q, end - 10 * 60 * NS, end))
(rows, full), dt2 = timed(lambda: query_all_lines(q, end - 10 * 60 * NS, end, cap=20000))
out["warn_plus_10m"] = {"matching": n, "count_seconds": dt1, "fetched": len(rows), "complete": full, "fetch_seconds": dt2}

json.dump(out, open(f"数据/scale-{sc}.json", "w", encoding="utf-8"), ensure_ascii=False, indent=1)
print(json.dumps(out, ensure_ascii=False, indent=1))
