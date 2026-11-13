#!/usr/bin/env bash
# 真实模型的升级前后对比：对同一个事件各跑 N 次调查，比较输入 token、工具调用次数、重复调用比例、
# 根因是否正确。需要先在两套环境里各配好同一个真实模型（设置 → 模型 → 事件调查的默认模型）。
#
# 【未验证】这个脚本没有连过真实模型，只用 tools/fakellm 走通过流程；数字要由配好模型的人来跑。
#
# 用法：
#   1. 升级前的环境（v2 上一版的镜像）和升级后的环境各起一套 compose，演示负载都开着，等同一类故障
#      各出现一次并生成事件（演示负载每 10 分钟的前 3 分钟是 order-api 连接池耗尽）。
#   2. 每套环境跑一次 run：
#        tools/rca-compare.sh run <标签> <compose 项目名> <控制台地址> <事件 ID> <次数> '<根因正则>' > before.tsv
#      例： tools/rca-compare.sh run before picus-old http://127.0.0.1:5450 3 5 '连接池|连接耗尽|connection pool' > before.tsv
#           tools/rca-compare.sh run after  picus-new http://127.0.0.1:5460 3 5 '连接池|连接耗尽|connection pool' > after.tsv
#      管理员密码从环境变量 PICUS_ADMIN_PASSWORD 读（不写进命令行）；用户名默认 admin，可用 PICUS_ADMIN_USER 改。
#   3. 汇总： tools/rca-compare.sh report before.tsv after.tsv
#
# 口径：
#   - 输入 token、输出 token、工具调用次数取 agent_runs 里模型提供方报的数和引擎记的数。
#   - 重复调用 = 同一次运行里工具名和参数完全相同的调用（第二次起算重复）占全部工具调用的比例。
#   - 日志部分字节 = 日志类工具（query_logql、log_overview、log_samples、log_stats、read_result）给模型的结果字节数之和。
#   - 根因正确 = 报告给出了根因（状态 pending）且 root_cause 或 object 匹配给定的正则；「命中率不能下降」看这一列。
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

  printf 'label\treport\tstatus\tinput_tokens\toutput_tokens\tmodel_turns\ttool_calls\trepeated_calls\tlog_bytes\tduration_s\troot_ok\troot_cause\n'
  for i in $(seq 1 "$times"); do
    local report
    report=$(curl -fsS -b "$jar" -X POST "$base/api/v1/investigations/incident/$incident/run" | sed -n 's/.*"id":\([0-9]*\).*/\1/p' | head -1)
    [ -n "$report" ] || { echo "第 $i 次：发起调查失败" >&2; exit 1; }
    local status=investigating
    for _ in $(seq 1 240); do   # 调查最长 15 分钟，多等一会儿
      status=$(psql "SELECT status FROM investigation_reports WHERE id = $report")
      case $status in queued|investigating) sleep 5 ;; *) break ;; esac
    done
    psql "
      WITH r AS (SELECT * FROM investigation_reports WHERE id = $report),
           calls AS (SELECT s.name, s.arguments::text AS args, length(s.result) AS bytes
                       FROM agent_steps s, r WHERE s.run_id = r.run_id AND s.kind = 'tool' AND s.ref <> ''),
           dup AS (SELECT COALESCE(sum(n - 1), 0) AS repeated FROM (SELECT count(*) AS n FROM calls GROUP BY name, args) g)
      SELECT '$label', r.id, r.status, a.input_tokens, a.output_tokens, a.steps, a.tool_calls, dup.repeated,
             (SELECT COALESCE(sum(bytes), 0) FROM calls WHERE name IN ('query_logql','log_overview','log_samples','log_stats','read_result')),
             round(r.duration_ms / 1000.0),
             CASE WHEN r.status = 'pending' AND (r.root_cause ~* '$pattern' OR r.object ~* '$pattern') THEN 1 ELSE 0 END,
             replace(replace(r.root_cause, E'\t', ' '), E'\n', ' ')
        FROM r LEFT JOIN agent_runs a ON a.id = r.run_id, dup"
  done
}

report() {
  need awk
  awk -F'\t' '
    FNR == 1 { next }
    { l = $1; if (!(l in n)) order[++k] = l
      n[l]++; in_tok[l] += $4; out_tok[l] += $5; turns[l] += $6; calls[l] += $7; rep[l] += $8; logb[l] += $9; dur[l] += $10; ok[l] += $11 }
    END {
      printf "%-10s %5s %12s %12s %8s %8s %10s %12s %8s %10s\n", "标签", "次数", "输入token", "输出token", "轮数", "调用", "重复调用", "日志字节", "耗时s", "根因正确"
      for (i = 1; i <= k; i++) { l = order[i]; c = n[l]
        printf "%-10s %5d %12.0f %12.0f %8.1f %8.1f %9.1f%% %12.0f %8.0f %7d/%d\n", l, c, in_tok[l]/c, out_tok[l]/c, turns[l]/c, calls[l]/c,
               (calls[l] ? 100*rep[l]/calls[l] : 0), logb[l]/c, dur[l]/c, ok[l], c }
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
