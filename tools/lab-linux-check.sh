#!/bin/sh
# Run locally on an approved lab host. No SSH, writes, restarts or credential output.
set -eu
usage() {
  echo "usage: sh lab-linux-check.sh edge | platform [port] | heartbeats [postgres-container] | continuity|collection postgres-container expected-edge-version | recovery postgres-container expected-edge-version hadoop10[123] | soak postgres-container expected-edge-version rounds" >&2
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
    for path in /healthz /api/v1/system/public /; do
      response=$(curl -q -sS --noproxy '*' --max-time 5 -w '\n%{http_code} %{time_total}' "http://127.0.0.1:$port$path")
      result=$(printf '%s\n' "$response" | tail -n 1)
      echo "$path $result"
      [ "${result%% *}" = 200 ] || exit 1
      # A reverse proxy may return its landing page with HTTP 200 for every path.
      case "$path" in
        /healthz) pattern='^[[:space:]]*\{[[:space:]]*"status"[[:space:]]*:[[:space:]]*"ok"[[:space:]]*\}[[:space:]]*$' ;;
        /api/v1/system/public) pattern='"site"[[:space:]]*:[[:space:]]*\{[[:space:]]*"name"[[:space:]]*:' ;;
        /) pattern='id="root"' ;;
      esac
      printf '%s\n' "$response" | grep -Eq "$pattern" || { echo "Unexpected Picus response at $path" >&2; exit 1; }
    done
    ;;
  heartbeats|continuity|collection|recovery|soak)
    recovering=''
    soaking=''
    rounds=2
    if [ "$1" = recovery ]; then
      [ "$#" = 4 ] || usage
      case "$4" in hadoop10[123]) recovering=$4;; *) usage;; esac
      set -- collection "$2" "$3"
    elif [ "$1" = soak ]; then
      [ "$#" = 4 ] || usage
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
    sample() {
    if [ -n "$soaking" ]; then
      printf 'round=%s/%s\n' "$round" "$rounds"
    fi
    result=$(docker exec -i "$db" sh -ec 'exec psql -Xq -w -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v expected="$1" -v mode="$2" -v recovering="$3"' sh "$version" "$mode" "$recovering" <<'SQL'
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
    case "$result" in *all_fresh=t|*stale_baseline=t) ;; *) exit 1;; esac
    }
    identities() {
      printf '%s\n' "$result" | awk '/^hadoop10[123] / {print $1, $2, $3}'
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
      while [ "$round" -lt "$rounds" ]; do
        sleep 45
        round=$((round + 1))
        sample
        [ "$ids" = "$(identities)" ] ||
          { echo 'Device identity changed between samples' >&2; exit 1; }
      done
    fi
    ;;
  *) usage;;
esac
