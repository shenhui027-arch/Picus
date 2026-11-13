"""量化对比：现有 query_logql 的「最新 N 行原文」 vs 方案里的「日志概览」原型。

用法：python measure.py s1|s2|s3|s4
s1 用演示负载 picus-demo（order-api 连接池耗尽，每 10 分钟的前 3 分钟）；s2–s4 用 gen_logs.py 推的合成场景。
结果写入 数据/result-<场景>.json。
"""
import json
import re
import sys
import time

from rcaexp import (Miner, count_total, est_tokens, loki_get, mask, overview_json, query_all_lines, query_lines,
                    rank_templates, tool_query_logql)

sc = sys.argv[1]
NS = 10**9

if sc == "s1":
    now = time.time()
    # 最近一个已结束的故障窗口：每 10 分钟的前 3 分钟
    fault_at = (int(now) // 600) * 600
    if now - fault_at < 240:
        fault_at -= 600
    truth = {"scenario": "s1", "kind": "错误率升高", "start": fault_at - 420, "fault_at": fault_at, "end": fault_at + 180,
             "root_service": "order-api", "root_pattern": "连接池已满", "alert_service": "checkout-web",
             "note": "演示负载：order-api 数据库连接池耗尽，checkout-web 的 502 是表现。基线取故障前 7 分钟（更早有上一轮故障）"}
    scope = '{deployment_environment="demo"}'
    sel = lambda svc: f'{{deployment_environment="demo",service_name="{svc}"}}'
    deps = ["order-api", "cart-api", "payment-api"]
else:
    truth = json.load(open(f"数据/truth-{sc}.json", encoding="utf-8"))
    scope = f'{{scenario="{sc}"}}'
    sel = lambda svc: f'{{scenario="{sc}",service_name="{svc}"}}'
    deps = [s for s in ["gateway", "order-svc", "user-svc", "pay-svc", "inventory-svc"] if s != truth["alert_service"]][:3]

start, fault, end = int(truth["start"] * NS), int(truth["fault_at"] * NS), int(truth["end"] * NS)
root_rx = re.compile(re.escape(truth["root_pattern"]))
A = truth["alert_service"]
ERR = ' | detected_level=~"error|fatal|critical"'
WARN = ' | detected_level=~"error|warn|fatal|critical"'

# ---------- 现状：模型常见的一组日志查询 ----------
plan = [
    ("告警服务的错误日志（默认 50 行）", sel(A) + ERR, 50),
    ("告警服务的错误与警告（加到 200 行）", sel(A) + WARN, 200),
    ("告警服务的全部日志（100 行）", sel(A), 100),
] + [(f"依赖 {d} 的错误日志（100 行）", sel(d) + ERR, 100) for d in deps]

calls, all_seen = [], []
for i, (label, q, limit) in enumerate(plan, 1):
    r = tool_query_logql(q, start, end, limit, ref=f"E{i}")
    total = count_total(q, start, end)
    m = Miner()
    for ns, line, labels in r["seen_rows"]:
        m.add(ns, line, labels)
    seen = len(r["seen_rows"])
    hit = any(root_rx.search(line) for _, line, _ in r["seen_rows"])
    all_seen.extend(r["seen_rows"])
    calls.append({"label": label, "query": q, "limit": limit, "matching_in_window": total, "returned": r["returned"],
                  "seen_after_cut": seen, "raw_bytes": r["raw_bytes"], "model_bytes": r["model_bytes"], "cut": r["cut"],
                  "tokens": est_tokens(r["model_bytes"]), "templates": len(m.clusters),
                  "dup_share": round(1 - len(m.clusters) / seen, 3) if seen else None, "root_cause_seen": hit})

m_all = Miner()
for ns, line, labels in all_seen:
    m_all.add(ns, line, labels)
scope_total = count_total(scope, start, end)
base = {
    "calls": calls,
    "log_calls": len(calls),
    "lines_seen": len(all_seen),
    "model_bytes": sum(c["model_bytes"] for c in calls),
    "tokens": sum(c["tokens"] for c in calls),
    "templates": len(m_all.clusters),
    "dup_share": round(1 - len(m_all.clusters) / max(1, len(all_seen)), 3),
    "scope_lines_in_window": scope_total,
    "coverage": round(len(all_seen) / max(1, scope_total), 5),
    "root_cause_seen": any(c["root_cause_seen"] for c in calls),
    "root_cause_first_call": next((i for i, c in enumerate(calls, 1) if c["root_cause_seen"]), None),
}

# ---------- 原型：日志概览（一次调用覆盖告警服务及其依赖）----------
#
# 做法（第一版只做「warn 以上取最新 2 万行 + 其余采样」，在 s4 里被重试风暴占满额度、漏掉了根因，所以改成下面这样）：
#   1. 故障窗向前多取 LEAD 秒：先兆日志常常出现在指标异常之前。
#   2. 每个窗口、每个级别档先问 Loki 要总行数（下推统计，不取原文）。
#   3. 总数不超过 FULL_CAP 就全量取；超过就先按分钟分片采样，找出占大头的模板，
#      用它们的常量词做行过滤把它们排除掉（!= "…"），剩下的全量取——稀有日志因此不会被刷屏的模板挤掉；
#      大头模板的精确行数再用 |= "…" 下推统计。
#   4. info 及以下只采样加权，不做全量。
LEAD = 120 * NS
FULL_CAP = 20000
SLICE_LIMIT = 150
t0 = time.time()
stat = {"queries": 0, "scanned": 0, "peeled": [], "complete": True}
miner = Miner()
fault_from = fault - LEAD


def sliced_sample(q, a, b):
    slices = max(1, (b - a) // (60 * NS))
    rows = []
    for k in range(slices):
        rows += query_lines(q, a + k * (b - a) // slices, a + (k + 1) * (b - a) // slices, SLICE_LIMIT)
        stat["queries"] += 1
    return rows


def anchor_of(cluster):
    """模板里最长的常量词，用作 Loki 行过滤。"""
    words = [t for t in cluster.tokens if "<" not in t and '"' not in t and "`" not in t and len(t) >= 6]
    return max(words, key=len) if words else None


def ingest(q, a, b, win, full_allowed):
    total = count_total(q, a, b)
    stat["queries"] += 1
    if total == 0:
        return
    if full_allowed and total <= FULL_CAP:
        rows, full = query_all_lines(q, a, b, cap=FULL_CAP)
        stat["queries"] += max(1, -(-len(rows) // 5000))
        stat["scanned"] += len(rows)
        for ns, line, labels in rows:
            miner.add(ns, line, labels, win)
        return
    sample = sliced_sample(q, a, b)
    stat["scanned"] += len(sample)
    if not full_allowed:
        w = total / max(1, len(sample))
        for ns, line, labels in sample:
            miner.add(ns, line, labels, win, w)
        return
    # 找出刷屏的模板并剥掉
    probe = Miner()
    for ns, line, labels in sample:
        probe.add(ns, line, labels)
    anchors, covered = [], 0
    for c in sorted(probe.clusters, key=lambda c: -c.count)[:6]:
        if covered >= 0.95 * len(sample):
            break
        an = anchor_of(c)
        if an:
            anchors.append(an)
            covered += c.count
    rest_q = q + "".join(f' != "{an}"' for an in anchors)
    rest, full = query_all_lines(rest_q, a, b, cap=FULL_CAP)
    stat["queries"] += max(1, -(-len(rest) // 5000))
    stat["scanned"] += len(rest)
    stat["complete"] &= full
    for ns, line, labels in rest:
        miner.add(ns, line, labels, win)
    for an in anchors:
        exact = count_total(q + f' |= "{an}"', a, b)
        stat["queries"] += 1
        mine = [r for r in sample if an in r[1]]
        stat["peeled"].append({"window": win, "anchor": an, "lines": exact})
        for ns, line, labels in mine:
            miner.add(ns, line, labels, win, exact / len(mine))


OTHER = ' | detected_level!~"error|warn|fatal|critical"'
for win, a, b in (("base", start, fault_from), ("fault", fault_from, end)):
    ingest(scope + WARN, a, b, win, True)
    ingest(scope + OTHER, a, b, win, False)
queries = stat["queries"]
scan = {"warn_plus": stat["scanned"], "sampled": 0}
complete = stat["complete"]

ranked = rank_templates(miner, (end - fault_from) / NS, (fault_from - start) / NS)
meta = {"selector": scope, "fault_window": [truth["fault_at"] - LEAD / NS, truth["end"]], "baseline_window": [truth["start"], truth["fault_at"] - LEAD / NS],
        "peeled": stat["peeled"],
        "lines_in_window": scope_total, "lines_scanned": scan["warn_plus"] + scan["sampled"],
        "warn_plus_complete": complete, "other_levels": "按分钟分片采样后加权估计",
        "templates_total": len(miner.clusters)}
ov = overview_json(ranked, top=12, meta=meta)
elapsed = time.time() - t0
root_rank = next((i for i, (_, _, _, c) in enumerate(ranked, 1) if any(root_rx.search(l) for _, l in c.samples)), None)
root = ranked[root_rank - 1] if root_rank else None
# 下钻：按模板取 5 条样本（估算体积）
drill = 0
if root:
    drill = len(json.dumps({"id": f"T{root[3].id}", "samples": [" ".join(l.split())[:500] for _, l in root[3].samples] * 3}, ensure_ascii=False).encode())
wrap = 90  # 结果外面那句「[E1] 工具 … 的结果」的字节数量级
proto = {
    "calls": 2, "loki_queries": queries, "lines_scanned": meta["lines_scanned"], "elapsed_s": round(elapsed, 2),
    "templates_total": len(miner.clusters), "overview_bytes": len(ov.encode()) + wrap, "drilldown_bytes": drill + wrap,
    "tokens": est_tokens(len(ov.encode()) + wrap + drill + wrap),
    "root_cause_rank": root_rank, "root_cause_kind": root[1] if root else None,
    "top": [{"rank": i, "kind": k, "ratio": None if k == "new" else round(r, 1), "level": max(c.levels, key=c.levels.get),
             "service": max(c.services, key=c.services.get), "fault": round(c.win.get("fault", 0)), "base": round(c.win.get("base", 0)),
             "template": c.template[:160]} for i, (s, k, r, c) in enumerate(ranked[:8], 1)],
}

out = {"truth": truth, "current": base, "prototype": proto,
       "reduction": {"tokens": round(1 - proto["tokens"] / max(1, base["tokens"]), 3), "calls": f'{base["log_calls"]} -> {proto["calls"]}'}}
with open(f"数据/result-{sc}.json", "w", encoding="utf-8") as f:
    json.dump(out, f, ensure_ascii=False, indent=1)
with open(f"数据/overview-{sc}.json", "w", encoding="utf-8") as f:
    f.write(ov)

print(f"== {sc} {truth['kind']}：根因在 {truth['root_service']}（{truth['root_pattern']}），窗口内共 {scope_total} 行")
for c in calls:
    print(f"  现状 {c['label']}: 匹配 {c['matching_in_window']} 行, 返回 {c['returned']}, 截断后可见 {c['seen_after_cut']}, "
          f"{c['model_bytes']} 字节≈{c['tokens']} token, 模板 {c['templates']}, 重复 {c['dup_share']}, 见到根因={c['root_cause_seen']}")
print(f"  现状合计: {base['log_calls']} 次, 可见 {base['lines_seen']} 行, {base['model_bytes']} 字节≈{base['tokens']} token, "
      f"去重后模板 {base['templates']}（重复 {base['dup_share']}）, 覆盖 {base['coverage']:.3%}, 见到根因={base['root_cause_seen']}")
print(f"  原型: 2 次调用, Loki 查询 {queries} 次, 扫描 {meta['lines_scanned']} 行, {elapsed:.1f}s, 模板 {len(miner.clusters)}, "
      f"概览 {proto['overview_bytes']} 字节 + 下钻 {proto['drilldown_bytes']} 字节≈{proto['tokens']} token, 根因模板排第 {root_rank}")
for t in proto["top"][:6]:
    print(f"    #{t['rank']} {t['kind']:6} x{t['ratio']} {t['level']:5} {t['service']:13} 故障{t['fault']}/基线{t['base']}  {t['template'][:110]}")
