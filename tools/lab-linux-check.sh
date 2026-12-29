#!/bin/sh
# Run locally on an approved lab host. No SSH, writes, restarts or credential output.
set -eu
usage() {
  echo "usage: sh lab-linux-check.sh edge | platform [port] | heartbeats [postgres-container] | continuity|collection postgres-container expected-edge-version | recovery postgres-container expected-edge-version hadoop10[123] | soak postgres-container expected-edge-version rounds | resources|endurance postgres-container expected-edge-version rounds platform-container /absolute/disk-path" >&2
  exit 2
}

case "${1:-}" in
  edge)
    [ "$#" = 1 ] || usage
    systemctl is-active --quiet picus-edge || { echo 'picus-edge inactive' >&2; exit 1; }
    pid=$(systemctl show picus-edge -p MainPID | cut -d= -f2)
    case "$pid" in ''|0|*[!0-9]*) echo 'Missing Edge PID' >&2; exit 1;; esac
    ps -p "$pid" -o pid,etime,rss,comm
    ;;
  platform)
    [ "$#" -le 2 ] || usage
    port=${2-5280}
    case "$port" in ''|0*|*[!0-9]*|??????*) usage;; esac
    [ "$port" -le 65535 ] || usage
    for path in /healthz /readyz /api/v1/system/public /; do
      response=$(curl -q -sS --noproxy '*' --max-time 5 -w '\n%{http_code} %{time_total}' "http://127.0.0.1:$port$path")
      result=$(printf '%s\n' "$response" | tail -n 1)
      echo "$path $result"
      [ "${result%% *}" = 200 ] || exit 1
      # A reverse proxy may return its landing page with HTTP 200 for every path.
      case "$path" in
        /healthz) pattern='^[[:space:]]*\{[[:space:]]*"status"[[:space:]]*:[[:space:]]*"ok"[[:space:]]*\}[[:space:]]*$' ;;
        /readyz)
          case "$(printf '%s\n' "$response" | sed '$d')" in
            '{"status":"ready"}') ;;
            '{"status":"degraded"}') echo '[DEGRADED] optional data sources unavailable' ;;
            *) echo "Unexpected Picus response at $path" >&2; exit 1 ;;
          esac
          continue ;;
        /api/v1/system/public) pattern='"site"[[:space:]]*:[[:space:]]*\{[[:space:]]*"name"[[:space:]]*:' ;;
        /) pattern='id="root"' ;;
      esac
      printf '%s\n' "$response" | grep -Eq "$pattern" || { echo "Unexpected Picus response at $path" >&2; exit 1; }
    done
    ;;
  heartbeats|continuity|collection|recovery|soak|resources|endurance)
    recovering=''
    soaking=''
    resources=''
    endurance=false
    rotation_ok=yes
    rounds=2
    if [ "$1" = recovery ]; then
      [ "$#" = 4 ] || usage
      case "$4" in hadoop10[123]) recovering=$4;; *) usage;; esac
      set -- collection "$2" "$3"
    elif [ "$1" = soak ] || [ "$1" = resources ] || [ "$1" = endurance ]; then
      if [ "$1" != soak ]; then
        if [ "$1" = endurance ]; then endurance=true; fi
        [ "$#" = 6 ] || usage
        resources=1
        platform=$5
        disk_path=$6
        case "$platform" in ''|-*|*[!a-zA-Z0-9_.-]*) usage;; esac
        [ "$platform" != "$2" ] || usage
        case "$disk_path" in /*) ;; *) usage;; esac
        export LC_ALL=C
      else
        [ "$#" = 4 ] || usage
      fi
      rounds=$4
      case "$rounds" in ''|0*|*[!0-9]*|?????*) usage;; esac
      [ "$rounds" -ge 2 ] && [ "$rounds" -le 1921 ] || usage
      soaking=1
      set -- collection "$2" "$3"
    fi
    version=''
    if [ "$1" != heartbeats ]; then
      [ "$#" = 3 ] || usage
      version=$3
      case "$version" in ''|*[!a-zA-Z0-9_.+-]*) usage;; esac
    else
      [ "$#" -le 2 ] || usage
    fi
    db=${2-postgres}
    case "$db" in ''|-*|*[!a-zA-Z0-9_.-]*) usage;; esac
    mode=$1
    round=1
    if [ -n "$soaking" ]; then
      completed=0
      stage=collection
      last_sample=''
      trap '
        status=$?
        if [ "$status" -ne 0 ]; then
          printf "observation incomplete=yes round=%s/%s completed=%s stage=%s exit=%s\n" "$round" "$rounds" "$completed" "$stage" "$status" >&2 || :
          if [ -n "$last_sample" ]; then printf "%s\n" "$last_sample" >&2 || :; fi
          if [ -n "$resources" ]; then
            printf "resource_trend incomplete=yes round=%s/%s\n" "$round" "$rounds" >&2 || :
          fi
        fi
        exit "$status"
      ' EXIT
      trap 'exit 129' HUP
      trap 'exit 130' INT
      trap 'exit 143' TERM
    fi
    container_ids=''
    disk_source=''
    check_rotation() {
      rotation=$(docker inspect --type container --format '{{.Id}}|{{.HostConfig.LogConfig.Type}}|{{with .HostConfig.LogConfig.Config}}{{index . "max-size"}}|{{index . "max-file"}}{{else}}|{{end}}' "$platform" "$db") || {
        echo 'Could not inspect platform/Postgres log rotation' >&2
        return 1
      }
      rotation_result=$(printf '%s\n' "$rotation" | awk -F '[|]' -v containers="$container_ids" '
        function valid_size(size,   unit, power, bytes) {
          size = tolower(size)
          if (size !~ /^[+]?([0-9]+([.][0-9]*)?|[.][0-9]+) ?(b|[kmgtp](i?b)?)?$/) return 0
          unit = size
          sub(/^[+0-9. ]+/, "", unit)
          power = unit == "" || unit == "b" ? 0 : index("kmgtp", substr(unit, 1, 1))
          bytes = (size + 0) * 1000 ^ power
          return bytes >= 1 && bytes < 9223372036854775808
        }
        BEGIN { split(containers, expected, /[ \n]/) }
        NR > 2 || ("id=" $1) != ("id=" expected[3 * NR - 2]) {
          error = "Container identity changed during log rotation check"
          exit 1
        }
        { role = NR == 1 ? "platform" : "postgres" }
        NF != 4 || ($2 != "json-file" && $2 != "local") {
          error = "Missing or unsupported logging driver for " role
          exit 1
        }
        !valid_size($3) {
          error = "Missing or invalid log rotation max-size for " role
          exit 1
        }
        $4 !~ /^[+]?[0-9]+$/ || $4 + 0 <= 0 {
          error = "Missing or invalid log rotation max-file for " role
          exit 1
        }
        { result[NR] = "log_rotation role=" role " driver=" $2 " max_size=" $3 " max_file=" $4 }
        END {
          if (error != "") { print error; exit 1 }
          if (NR != 2) { print "Missing platform/Postgres log rotation record"; exit 1 }
          print result[1]
          print result[2]
        }
      ') || { printf '%s\n' "$rotation_result" >&2; return 1; }
      printf '%s\n' "$rotation_result"
    }
    inspect_containers() {
      stage=containers
      inspected=$(docker inspect --type container --format '{{.Id}} {{.State.Status}} {{.State.StartedAt}}' "$platform" "$db")
      current_containers=$(printf '%s\n' "$inspected" | awk '
        NF != 3 || length($1) != 64 || $1 ~ /[^0-9a-f]/ || $2 != "running" { exit 1 }
        $3 !~ /^[1-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]([.][0-9]+)?Z$/ { exit 1 }
        NR == 1 { first = $1 }
        NR == 2 && ("id=" $1) == ("id=" first) { exit 1 }
        { print $1, $2, $3 }
        END { if (NR != 2) exit 1 }
      ') || { echo 'Invalid or inactive platform/Postgres container' >&2; return 1; }
      if [ -z "$container_ids" ]; then
        container_ids=$current_containers
      elif [ "$current_containers" != "$container_ids" ]; then
        echo 'Container identity or start time changed between samples' >&2
        return 1
      fi
    }
    sample_resources() {
      stage=stats
      raw_stats=$(docker stats --no-stream --format '{{.CPUPerc}} {{.MemUsage}}' "${container_ids%% *}")
      inspect_containers
      stage=stats
      stats=$(printf '%s\n' "$raw_stats" | awk '
        function mib(value,   unit) {
          if (value !~ /^[0-9]+([.][0-9]+)?(B|KiB|MiB|GiB|TiB)$/)
            return -1
          unit = value
          sub(/^[0-9.]+/, "", unit)
          return (value + 0) * scale[unit]
        }
        BEGIN {
          scale["B"] = 1 / 1048576
          scale["KiB"] = 1 / 1024
          scale["MiB"] = 1
          scale["GiB"] = 1024
          scale["TiB"] = 1048576
        }
        NF == 4 && $1 ~ /^[0-9]+([.][0-9]+)?%$/ && $3 == "/" {
          memory = mib($2)
          limit = mib($4)
          if (memory >= 0 && limit > 0) {
            cpu = $1
            sub(/%$/, "", cpu)
            valid = 1
          }
        }
        END {
          if (NR != 1 || !valid) exit 1
          printf "%s %.17g\n", cpu, memory
        }
      ') || { echo 'Invalid platform CPU or memory stats' >&2; return 1; }
      stage=disk
      raw_disk=$(df -Pk "$disk_path")
      disk=$(printf '%s\n' "$raw_disk" | awk '
        NR == 2 && match($0, /[[:blank:]]+[0-9]+[[:blank:]]+[0-9]+[[:blank:]]+[0-9]+[[:blank:]]+[0-9]+%[[:blank:]]+/) {
          source = substr($0, 1, RSTART - 1)
          mount = substr($0, RSTART + RLENGTH)
          split(substr($0, RSTART + 1, RLENGTH - 1), fields)
        }
        END {
          if (NR != 2 || source !~ /[^[:blank:]]/ || mount !~ /^\//) exit 1
          print fields[3], source
        }
      ') || { echo 'Invalid disk space sample' >&2; return 1; }
      available=${disk%% *}
      source=${disk#* }
      if [ -z "$disk_source" ]; then
        disk_source=$source
      elif [ "$source" != "$disk_source" ]; then
        echo 'Disk filesystem source changed between samples' >&2
        return 1
      fi
      if [ "$round" = 1 ]; then
        resource_start="$stats $available"
        # Fields 1..3 hold peaks, 4 the disk minimum, 5..7 the unbroken trend flags.
        resource_aggregate="$resource_start $available yes yes yes"
      else
        resource_aggregate=$(awk -v current="$stats $available" -v previous="$resource_end" -v aggregate="$resource_aggregate" 'BEGIN {
          split(current, c)
          split(previous, prev)
          split(aggregate, p)
          for (i = 1; i <= 3; i++) if (c[i] + 0 > p[i] + 0) p[i] = c[i]
          if (c[3] + 0 < p[4] + 0) p[4] = c[3]
          if (c[1] + 0 <= prev[1] + 0) p[5] = "no"
          if (c[2] + 0 <= prev[2] + 0) p[6] = "no"
          if (c[3] + 0 >= prev[3] + 0) p[7] = "no"
          print p[1], p[2], p[3], p[4], p[5], p[6], p[7]
        }') || return 1
      fi
      resource_end="$stats $available"
      resource_line=$(awk -v current="$resource_end" 'BEGIN {
        split(current, c)
        printf "resources cpu_pct=%.2f memory_mib=%.2f disk_available_kib=%s\n", c[1], c[2], c[3]
      }')
      printf '%s\n' "$resource_line"
    }
    sample() {
    if [ -n "$soaking" ]; then
      printf 'round=%s/%s\n' "$round" "$rounds"
    fi
    if [ -n "$resources" ]; then
      inspect_containers
      if [ "$endurance" = true ] && [ "$round" = 1 ]; then
        if ! check_rotation; then
          rotation_ok=no
          echo 'log_rotation verified=no; continuing resource checks' >&2
        fi
      fi
    fi
    stage=query
    result=$(docker exec -i "$db" sh -ec 'exec psql -Xq -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v expected="$1" -v mode="$2" -v recovering="$3" -v endurance="$4"' sh "$version" "$mode" "$recovering" "$endurance" <<'SQL'
\set ON_ERROR_STOP on
BEGIN READ ONLY;
SET LOCAL statement_timeout = '5s';
WITH expected(name) AS (VALUES ('hadoop101'), ('hadoop102'), ('hadoop103')),
host AS (
  SELECT d.name, count(*) AS agents, max(a.id) AS agent_id,
         bool_and(a.edge_version = :'expected' AND a.last_seen_at <= now() - interval '45 seconds') AS was_stale,
         bool_and(coalesce(a.edge_version = :'expected'
             AND a.last_seen_at > now() - interval '45 seconds' AND a.last_seen_at <= now()
             AND (a.metrics->>'at')::timestamptz > now() - interval '45 seconds'
             AND (a.metrics->>'at')::timestamptz <= now()
             AND jsonb_typeof(a.metrics->'cpu_percent') = 'number'
             AND a.metrics->'cpu_percent' BETWEEN '0'::jsonb AND '100'::jsonb
             AND jsonb_typeof(a.metrics->'memory_percent') = 'number'
             AND a.metrics->'memory_percent' BETWEEN '0'::jsonb AND '100'::jsonb
             AND jsonb_typeof(a.metrics->'disk_percent') = 'number'
             AND a.metrics->'disk_percent' BETWEEN '0'::jsonb AND '100'::jsonb, false)) AS sampled
  FROM devices d JOIN edge_agents a ON a.device_id = d.id AND a.runtime = 'host'
  JOIN expected e ON e.name = d.name
  WHERE :'mode' = 'collection'
  GROUP BY d.name
), checks AS (
  SELECT e.name, count(d.id) AS matches, max(d.id) AS device_id, max(d.last_seen_at) AS last_seen,
         max(d.edge_version) AS version,
         (:'expected' = '' OR coalesce(max(d.edge_version) = :'expected', false)) AS version_ok,
         count(d.id) = 1 AND coalesce(max(d.last_seen_at) > now() - interval '45 seconds'
                                     AND max(d.last_seen_at) <= now(), false) AS fresh
  FROM expected e LEFT JOIN devices d ON d.name = e.name GROUP BY e.name
)
SELECT string_agg(format('%s id=%s agent=%s matches=%s last_seen=%s fresh=%s version=%s collected=%s',
                         name, device_id, agent_id, matches, coalesce(last_seen::text, 'missing'), fresh, version,
                         CASE WHEN :'mode' = 'collection' THEN coalesce(agents = 1 AND sampled, false)::text ELSE 'unchecked' END),
                  E'\n' ORDER BY name) AS summary, bool_and(version_ok AND CASE
                    WHEN name = :'recovering' THEN coalesce(matches = 1 AND agents = 1 AND was_stale
                         AND last_seen <= now() - interval '45 seconds', false)
                    ELSE fresh AND (:'mode' <> 'collection' OR coalesce(agents = 1 AND sampled, false)) END) AS sample_ok,
       (:'recovering' <> '') AS baseline
FROM checks LEFT JOIN host USING (name) \gset
\if :endurance
SELECT count(*) FILTER (WHERE status = 'pending') AS pending,
       count(*) FILTER (WHERE status = 'retrying') AS retrying,
       coalesce(floor(extract(epoch FROM now() - min(created_at))), 0) AS oldest_seconds,
       (SELECT count(*) FROM incident_alert_cycles
        WHERE status = 'resolving' AND resolve_after <= now()) AS overdue
FROM notify_deliveries WHERE status IN ('pending', 'retrying') \gset
SELECT pg_database_size(current_database()) AS database_bytes \gset
\echo database_bytes=:database_bytes
\echo backlog pending=:pending retrying=:retrying oldest_seconds=:oldest_seconds overdue_cycles=:overdue
\endif
ROLLBACK;
\echo :summary
\if :baseline
\echo stale_baseline=:sample_ok
\else
\echo all_fresh=:sample_ok
\endif
SQL
    )
    printf '%s\n' "$result"
    stage=collection
    case "$result" in *all_fresh=t|*stale_baseline=t) ;; *) exit 1;; esac
    if [ -n "$soaking" ]; then
      # Require all three identities even if the client returned only the final SQL flag.
      printf '%s\n' "$result" | awk '
        /^hadoop10[123] / {
          if (seen[$1]++ || $2 !~ /^id=[0-9]+$/ || $3 !~ /^agent=[0-9]+$/) exit 1
          count++
        }
        END { if (count != 3) exit 1 }
      ' || { echo 'Incomplete collection identities' >&2; exit 1; }
    fi
    if [ -n "$resources" ]; then
      if [ "$endurance" = true ]; then
        stage=backlog
        backlog=$(printf '%s\n' "$result" | awk -F '[ =]' '
          /^backlog / {
            if (++found > 1 || NF != 9 || $2 != "pending" || $4 != "retrying" ||
                $6 != "oldest_seconds" || $8 != "overdue_cycles") exit 1
            for (i = 3; i <= 9; i += 2) if ($i !~ /^[0-9]+$/) exit 1
            printf "%.0f %s %s\n", $3 + $5, $7, $9
          }
          END { if (!found) exit 1 }
        ') || { echo 'Missing or invalid backlog sample' >&2; exit 1; }
        if [ "$round" = 1 ]; then
          backlog_start=$backlog
          backlog_aggregate="$backlog yes yes yes"
        else
          backlog_aggregate=$(awk -v current="$backlog" -v previous="$backlog_end" -v aggregate="$backlog_aggregate" 'BEGIN {
            split(current, c)
            split(previous, prev)
            split(aggregate, p)
            for (i = 1; i <= 3; i++) {
              if (c[i] + 0 > p[i] + 0) p[i] = c[i]
              if (c[i] + 0 <= prev[i] + 0) p[i + 3] = "no"
            }
            print p[1], p[2], p[3], p[4], p[5], p[6]
          }')
        fi
        backlog_end=$backlog
        stage=database_size
        database_end=$(printf '%s\n' "$result" | awk -F= '
          /^database_bytes=/ {
            if (++found > 1 || NF != 2 || $2 !~ /^[1-9][0-9]*$/) exit 1
            print $2
          }
          END { if (!found) exit 1 }
        ') || { echo 'Missing or invalid database size' >&2; exit 1; }
        if [ "$round" = 1 ]; then
          database_start=$database_end
          database_peak=$database_end
        elif [ "$database_end" -gt "$database_peak" ]; then
          database_peak=$database_end
        fi
      fi
      sample_resources
    fi
    }
    identities() {
      printf '%s\n' "$result" | awk '/^hadoop10[123] / {print $1, $2, $3}'
    }
    complete_sample() {
      # Save diagnostics only after the whole round, including identity comparison.
      if [ -n "$resources" ]; then
        if [ "$endurance" = true ]; then
          set -- $backlog_end
          last_sample="last_$resource_line
last_backlog notifications=$1 oldest_seconds=$2 overdue_cycles=$3
last_database_bytes=$database_end"
        else
          last_sample="last_$resource_line"
        fi
      fi
      completed=$round
    }
    if [ -n "$recovering" ]; then
      echo "Checking stale heartbeat for $recovering before recovery"
      sample
      previous=$(identities)
      recovering=''
      echo 'Waiting 45 seconds for recovery'
      sleep 45
      sample
      [ "$previous" = "$(identities)" ] || { echo 'Identity changed during recovery' >&2; exit 1; }
    else
      sample
    fi
    if [ "$1" != heartbeats ]; then
      # Non-overlapping freshness windows require every heartbeat to advance.
      ids=$(identities)
      complete_sample
      while [ "$round" -lt "$rounds" ]; do
        stage=wait
        sleep 45
        round=$((round + 1))
        sample
        stage=identity
        [ "$ids" = "$(identities)" ] ||
          { echo 'Device identity changed between samples' >&2; exit 1; }
        complete_sample
      done
    fi
    stage=summary
    if [ "$endurance" = true ]; then
      printf "database_summary samples=%s start_bytes=%s end_bytes=%s peak_bytes=%s delta_bytes=%s\n" \
        "$round" "$database_start" "$database_end" "$database_peak" "$((database_end - database_start))"
      awk -v start="$backlog_start" -v current="$backlog_end" -v aggregate="$backlog_aggregate" -v samples="$round" 'BEGIN {
        split(start, s)
        split(current, c)
        split(aggregate, p)
        printf "backlog_summary notifications_start=%s notifications_end=%s notifications_peak=%s overdue_cycles_peak=%s oldest_seconds_start=%s oldest_seconds_end=%s oldest_seconds_peak=%s overdue_cycles_start=%s overdue_cycles_end=%s\n", s[1], c[1], p[1], p[3], s[2], c[2], p[2], s[3], c[3]
        if (samples < 3) p[4] = p[5] = p[6] = "unknown"
        printf "backlog_trend samples=%s notifications_delta=%.0f oldest_seconds_delta=%.0f overdue_cycles_delta=%.0f notifications_rising=%s oldest_rising=%s overdue_cycles_rising=%s\n", samples, c[1] - s[1], c[2] - s[2], c[3] - s[3], p[4], p[5], p[6]
      }'
    fi
    if [ -n "$resources" ]; then
      awk -v start="$resource_start" -v current="$resource_end" -v aggregate="$resource_aggregate" -v samples="$round" 'BEGIN {
        split(start, s)
        split(current, c)
        split(aggregate, p)
        minimum = p[4]
        printf "resource_summary cpu_pct_start=%.2f cpu_pct_end=%.2f cpu_pct_peak=%.2f memory_mib_start=%.2f memory_mib_end=%.2f memory_mib_peak=%.2f disk_available_kib_start=%s disk_available_kib_end=%s disk_available_kib_peak=%s disk_available_kib_min=%s\n", s[1], c[1], p[1], s[2], c[2], p[2], s[3], c[3], p[3], minimum
        if (samples < 3) p[5] = p[6] = p[7] = "unknown"
        printf "resource_trend samples=%s cpu_delta_pp=%.2f memory_delta_mib=%.2f disk_available_delta_kib=%.0f cpu_rising=%s memory_rising=%s disk_falling=%s\n", samples, c[1] - s[1], c[2] - s[2], c[3] - s[3], p[5], p[6], p[7]
      }'
    fi
    if [ "$rotation_ok" = no ]; then
      trap - EXIT
      exit 3
    fi
    ;;
  *) usage;;
esac
