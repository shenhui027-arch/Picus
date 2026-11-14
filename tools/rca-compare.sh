#!/usr/bin/env bash
# Phase 2 RCA comparison: investigate the same incident N times before and after root cause candidates.
# Configure both environments with the same real model as the default investigation model.
#
# 【未用真实模型验证】 Only tools/fakellm has been used to exercise this workflow; real-model figures remain unverified.
#
# Usage:
#   1. Start a pre-Phase-2 stack and a current stack, with the same demo fault mode and one matching incident each.
#      The default PICUS_DEMO_FAULT=pool injects order-api pool exhaustion during the first 3 minutes of every 10.
#   2. Run once per environment:
#        tools/rca-compare.sh run <label> <compose-project> <console-url> <incident-id> <count> '<root-cause-regex>' > before.tsv
#      e.g. tools/rca-compare.sh run before picus-old http://127.0.0.1:5450 3 5 '连接池|连接耗尽|connection pool' > before.tsv
#           tools/rca-compare.sh run after  picus-new http://127.0.0.1:5460 3 5 '连接池|连接耗尽|connection pool' > after.tsv
#      Export PICUS_ADMIN_PASSWORD instead of putting it on the command line; PICUS_ADMIN_USER defaults to admin.
#   3. Summarize: tools/rca-compare.sh report before.tsv after.tsv
#
# Metrics:
#   - Tokens and tool calls come from agent_runs; repeated calls have the same tool name and arguments within a run.
#   - Legacy log_bytes sums result lengths for query_logql, log_overview, log_samples, log_stats and read_result.
#   - root_ok requires pending status and a root_cause or object matching the supplied regular expression.
#   - rca_prefetched detects get_rca_candidates before the first model step; rca_bytes measures that result in bytes.
#   - candidate is blank on old schemas; object_is_top and candidate_is_top compare against the first successful prefetched candidate.
#   - Empty top-candidate comparisons mean no usable candidate; percentages exclude these rows, and candidate choices are counted by ID.
#   - service_anomalies_calls and trace_error_summary_calls count all recorded calls; other summary values are per-run averages.
set -euo pipefail

need() { command -v "$1" >/dev/null || { echo "需要 $1" >&2; exit 2; }; }

run() {
  local label=$1 project=$2 base=$3 incident=$4 times=$5 pattern=$6
  need curl; need docker
  : "${PICUS_ADMIN_PASSWORD:?请先 export PICUS_ADMIN_PASSWORD=<管理员密码>}"
  local user=${PICUS_ADMIN_USER:-admin} jar; jar=$(mktemp); trap 'rm -f "$jar"' RETURN
  local body; body=$(printf '{"username":"%s","password":"%s"}' "$user" "$PICUS_ADMIN_PASSWORD")
  curl -fsS -c "$jar" -H 'Content-Type: application/json' -d "$body" "$base/api/v1/auth/login" >/dev/null
  psql() { docker compose -p "$project" exec -T postgres psql -U picus -d picus -At -F $'\t' -c "$1"; }

  printf 'label\treport\tstatus\tinput_tokens\toutput_tokens\tmodel_turns\ttool_calls\trepeated_calls\tlog_bytes\tduration_s\troot_ok\troot_cause\trca_prefetched\trca_bytes\tcandidate\tobject_is_top\tservice_anomalies_calls\ttrace_error_summary_calls\tcandidate_is_top\n'
  for i in $(seq 1 "$times"); do
    local report
    report=$(curl -fsS -b "$jar" -X POST "$base/api/v1/investigations/incident/$incident/run" | sed -n 's/.*"id":\([0-9]*\).*/\1/p' | head -1)
    [ -n "$report" ] || { echo "第 $i 次：发起调查失败" >&2; exit 1; }
    local status=investigating
    for _ in $(seq 1 240); do   # Allow extra time beyond the 15-minute investigation limit.
      status=$(psql "SELECT status FROM investigation_reports WHERE id = $report")
      case $status in queued|investigating) sleep 5 ;; *) break ;; esac
    done
    psql "
      WITH r AS (SELECT * FROM investigation_reports WHERE id = $report),
           calls AS (SELECT s.seq, s.name, s.status, s.result, s.arguments::text AS args, length(s.result) AS bytes
                       FROM agent_steps s, r WHERE s.run_id = r.run_id AND s.kind = 'tool' AND s.ref <> ''),
           dup AS (SELECT COALESCE(sum(n - 1), 0) AS repeated FROM (SELECT count(*) AS n FROM calls GROUP BY name, args) g),
           opening_candidates AS (
             SELECT c.* FROM calls c, r
              WHERE c.name = 'get_rca_candidates'
                AND NOT EXISTS (SELECT 1 FROM agent_steps m WHERE m.run_id = r.run_id AND m.kind = 'model' AND m.seq < c.seq)
              ORDER BY c.seq LIMIT 1),
           top_candidate AS (
             SELECT substring(result from '(?s)[{].*[}]')::jsonb -> 'candidates' -> 0 AS data
               FROM opening_candidates WHERE status = 'ok')
      SELECT '$label', r.id, r.status, a.input_tokens, a.output_tokens, a.steps, a.tool_calls, dup.repeated,
             (SELECT COALESCE(sum(bytes), 0) FROM calls WHERE name IN ('query_logql','log_overview','log_samples','log_stats','read_result')),
             round(r.duration_ms / 1000.0),
             CASE WHEN r.status = 'pending' AND (r.root_cause ~* '$pattern' OR r.object ~* '$pattern') THEN 1 ELSE 0 END,
             replace(replace(r.root_cause, E'\t', ' '), E'\n', ' '),
             (EXISTS (SELECT 1 FROM opening_candidates))::int,
             COALESCE((SELECT octet_length(result) FROM opening_candidates), 0),
             COALESCE(to_jsonb(r) ->> 'candidate', ''),
             (r.object = (t.data ->> 'object'))::int,
             (SELECT count(*) FROM calls WHERE name = 'service_anomalies'),
             (SELECT count(*) FROM calls WHERE name = 'trace_error_summary'),
             CASE WHEN t.data ->> 'id' IS NOT NULL
                  THEN (COALESCE(to_jsonb(r) ->> 'candidate', '') = (t.data ->> 'id'))::int END
        FROM r LEFT JOIN agent_runs a ON a.id = r.run_id LEFT JOIN top_candidate t ON true, dup"
  done
}

report() {
  need awk
  awk -F'\t' '
    FNR == 1 { next }
    { l = $1; if (!(l in n)) order[++k] = l
      n[l]++; in_tok[l] += $4; out_tok[l] += $5; turns[l] += $6; calls[l] += $7; rep[l] += $8; logb[l] += $9; dur[l] += $10; ok[l] += $11
      prefetched[l] += $13; rcab[l] += $14; anomalies[l] += $17; traces[l] += $18
      if ($16 != "") { object_n[l]++; object_ok[l] += $16 }
      if ($19 != "") { top_n[l]++; top_ok[l] += $19 }
      candidate = ($15 == "" ? "空" : $15); key = l SUBSEP candidate
      if (!(key in choices)) candidate_order[l] = candidate_order[l] (candidate_order[l] == "" ? "" : ",") candidate
      choices[key]++ }
    END {
      printf "%-10s %5s %12s %12s %8s %8s %10s %12s %8s %10s %12s %12s %-20s %20s %18s %20s %20s\n", "标签", "次数", "输入token", "输出token", "轮数", "调用", "重复调用", "日志字节", "耗时s", "根因正确", "候选预取", "候选字节", "报告candidate", "对象等于首名", "service_anomalies", "trace_error_summary", "模型选首名"
      for (i = 1; i <= k; i++) { l = order[i]; c = n[l]
        candidate_summary = ""; count = split(candidate_order[l], ids, ",")
        for (j = 1; j <= count; j++) candidate_summary = candidate_summary (j == 1 ? "" : ",") ids[j] "=" choices[l SUBSEP ids[j]]
        object_ratio = object_n[l] ? sprintf("%.1f%% (%d/%d)", 100*object_ok[l]/object_n[l], object_ok[l], object_n[l]) : "—"
        top_ratio = top_n[l] ? sprintf("%.1f%% (%d/%d)", 100*top_ok[l]/top_n[l], top_ok[l], top_n[l]) : "—"
        printf "%-10s %5d %12.0f %12.0f %8.1f %8.1f %9.1f%% %12.0f %8.0f %7d/%d %9d/%d %12.0f %-20s %20s %18.1f %20.1f %20s\n", l, c, in_tok[l]/c, out_tok[l]/c, turns[l]/c, calls[l]/c,
               (calls[l] ? 100*rep[l]/calls[l] : 0), logb[l]/c, dur[l]/c, ok[l], c, prefetched[l], c, rcab[l]/c, candidate_summary, object_ratio, anomalies[l]/c, traces[l]/c, top_ratio }
      if (k == 2) { a = order[1]; b = order[2]
        printf "\n输入 token：%+.0f%%；工具调用：%+.0f%%；根因正确：%d/%d → %d/%d", 100*(in_tok[b]/n[b]-in_tok[a]/n[a])/(in_tok[a]/n[a]),
               100*(calls[b]/n[b]-calls[a]/n[a])/(calls[a]/n[a]), ok[a], n[a], ok[b], n[b]
        if (ok[b]/n[b] < ok[a]/n[a]) printf "  ← 命中率下降，不满足验收的硬条件"
        printf "\n" } }' "$@"
}

case ${1:-} in
  run) [ $# -eq 7 ] || { sed -n '2,24p' "$0"; exit 2; }; shift; run "$@" ;;
  report) shift; report "$@" ;;
  *) sed -n '2,24p' "$0"; exit 2 ;;
esac
