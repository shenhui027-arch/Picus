"""用 shell 替身验证采样流程。可选的 SQL 用例只在内存 PostgreSQL 中执行。"""

import json
import os
from pathlib import Path
import subprocess
import unittest

SCRIPT = Path(__file__).with_name("lab-linux-check.sh").read_text(encoding="utf-8")
STUB = r"""
tick=1
curl() {
  for url do :; done
  code=200
  case "$url" in
    */healthz) body='{"status":"ok"}' ;;
    */readyz)
      case "$fault" in
        down) body='{"status":"not_ready"}'; code=503 ;;
        degraded) body='{"status":"degraded"}' ;;
        console) body='<html>Picus</html>' ;;
        *) body='{"status":"ready"}' ;;
      esac ;;
    */api/v1/system/public) body='{"site":{"name":"test"}}' ;;
    */) body='<div id="root"></div>' ;;
    *) return 93 ;;
  esac
  printf '%s\n\n%s 0.012\n' "$body" "$code"
}
sleep() {
  [ "$1" = 45 ] || exit 90
  if [ "$fault:$tick" = interrupted_wait:1 ]; then
    kill -TERM "$$"
  fi
  tick=$((tick + 1))
}
app_id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
pg_id=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
df() {
  [ "$#" = 2 ] && [ "$1" = -Pk ] && [ "$2" = "/lab data" ] || return 91
  fs=/dev/test
  case "$tick" in 1) free=1234;; 2) free=0;; 3) free=8888;; *) free=2048;; esac
  case "$fault:$tick" in
    rising:*|plateau:*) free=$((1000 - tick * 20));;
    disk_error:2) return 9;;
    disk_empty:2) return 0;;
    disk_bad:2) free=-10;;
    remount:2) fs=/dev/other;;
  esac
  echo 'Filesystem 1024-blocks Used Available Capacity Mounted on'
  echo "$fs 10000 $((10000 - free)) $free 80% /lab data"
}
docker() {
  case "$1" in
    inspect)
      [ "$6" = picus ] && [ "$7" = pg ] || return 92
      case "$5" in
        *max-size*)
          echo "$app_id|json-file|50m|3"
          case "$fault" in
            log_missing) echo "$pg_id|json-file||3";;
            log_unsupported) echo "$pg_id|journald|50m|3";;
            log_changed) echo "$app_id|json-file|50m|3";;
            log_error) return 27;;
            *) echo "$pg_id|local|20m|5";;
          esac
          return 0;;
      esac
      status=running
      started=2026-12-14T01:02:03.456789123Z
      case "$fault:$tick" in
        stopped:2) status=exited;;
        replaced:2) app_id=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc;;
        db_replaced:2) pg_id=dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd;;
        restart:2) started=2026-12-14T01:03:00Z;;
        no_id:1) app_id='';;
        no_time:1) started='';;
        same:1) pg_id=$app_id;;
        inspect_error:1) return 18;;
      esac
      echo "$app_id $status $started"
      [ "$fault" != no_pg ] || return 0
      echo "$pg_id running 2026-12-13T01:02:03Z"
      return 0;;
    stats)
      [ "$5" = "$app_id" ] || return 93
      case "$fault:$tick" in
        mixed:*) echo "$((10 - tick))% $((tick * 4))MiB / 2GiB";;
        plateau:2) echo '1% 4MiB / 2GiB';;
        rising:*|plateau:*) echo "$tick% $((tick * 4))MiB / 2GiB";;
        empty:2) return 0;;
        malformed:2) echo '-- / --';;
        no_cpu:2) echo '-- 1MiB / 2GiB';;
        no_memory:2) echo '0.00% -- / 2GiB';;
        no_limit:2) echo '0.00% 0B / 0B';;
        negative:2) echo '-1.00% 4MiB / 2GiB';;
        multi:2) printf '1%% 4MiB / 2GiB\n2%% 1MiB / 2GiB\n';;
        stats_error:2) echo '1% 2MiB / 2GiB'; return 8;;
        *:1) echo '0.00% 0B / 2GiB';;
        *:2) echo '175.50% 1.5GiB / 2GiB';;
        *:3) echo '1.25% 256MiB / 2GiB';;
        *) echo '4.55% 1536KiB / 2GiB';;
      esac
      return 0;;
    exec) ;;
    *) return 94;;
  esac
  cat >/dev/null
  echo "sample=$tick mode=$9" >&2
  device=101
  agent=201
  case "$fault:$tick" in
    device:3) device=301;;
    agent:3|final_agent:4) agent=401;;
    truncated:1) echo all_fresh=t; return 0;;
    query:3) return 17;;
  esac
  if [ "${11}" = true ]; then
    case "$fault:$tick" in
      backlog_missing:2) ;;
      backlog_bad:2) echo "backlog pending=0 retrying=1 oldest_seconds=-5 overdue_cycles=0";;
      backlog_cleared:2) echo "backlog pending=0 retrying=0 oldest_seconds=0 overdue_cycles=0";;
      backlog_aging:*) echo "backlog pending=1 retrying=1 oldest_seconds=$((15 * tick)) overdue_cycles=$((tick - 1))";;
      *) echo "backlog pending=$tick retrying=1 oldest_seconds=30 overdue_cycles=2";;
    esac
  fi
  echo "hadoop101 id=$device agent=$agent matches=1"
  echo "hadoop102 id=102 agent=202 matches=1"
  if [ "${11}" = true ]; then
    case "$fault:$tick" in
      no_size:2) ;;
      bad_size:2) echo "database_bytes=0";;
      *:2) echo "database_bytes=8192";;
      *) echo "database_bytes=$((4096 - tick))";;
    esac
  fi
  echo "hadoop103 id=103 agent=203 matches=1"
  if [ -n "${10}" ]; then
    echo stale_baseline=t
  elif [ "$fault:$tick" = stale:3 ]; then
    echo all_fresh=f
  else
    echo all_fresh=t
  fi
}
"""


def run_check(*args, fault=""):
    return subprocess.run(["sh", "-s", "--", *args], input=STUB + SCRIPT, text=True,
                          capture_output=True, timeout=15, env=dict(os.environ, fault=fault))


class PlatformTest(unittest.TestCase):
    def test_readiness(self):
        for fault in ("", "degraded", "down", "console"):
            with self.subTest(fault=fault):
                result = run_check("platform", fault=fault)
                self.assertIn("/readyz ", result.stdout)
                self.assertEqual(result.returncode == 0, fault in ("", "degraded"), result.stderr)
                self.assertEqual("[DEGRADED]" in result.stdout, fault == "degraded")


class ResourceTest(unittest.TestCase):
    args = ("resources", "pg", "rc.29", "4", "picus", "/lab data")

    def test_resource_trends(self):
        result = run_check(*self.args)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stderr.count("mode=collection"), 4)
        lines = result.stdout.splitlines()
        self.assertEqual([s for s in lines if s.startswith("resources ")], [
            "resources cpu_pct=0.00 memory_mib=0.00 disk_available_kib=1234",
            "resources cpu_pct=175.50 memory_mib=1536.00 disk_available_kib=0",
            "resources cpu_pct=1.25 memory_mib=256.00 disk_available_kib=8888",
            "resources cpu_pct=4.55 memory_mib=1.50 disk_available_kib=2048",
        ])
        self.assertEqual(lines[-2], "resource_summary cpu_pct_start=0.00 cpu_pct_end=4.55 cpu_pct_peak=175.50 "
                         "memory_mib_start=0.00 memory_mib_end=1.50 memory_mib_peak=1536.00 "
                         "disk_available_kib_start=1234 disk_available_kib_end=2048 "
                         "disk_available_kib_peak=8888 disk_available_kib_min=0")

        self.assertEqual(lines[-1], "resource_trend samples=4 cpu_delta_pp=4.55 memory_delta_mib=1.50 "
                         "disk_available_delta_kib=814 cpu_rising=no memory_rising=no disk_falling=no")

    def test_continuous_growth_requires_three_samples_and_strict_steps(self):
        for count, fault, rising, falling in [(2, "rising", "unknown", "unknown"),
                                              (3, "rising", "yes", "yes"),
                                              (4, "plateau", "no", "yes")]:
            with self.subTest(count=count, fault=fault):
                result = run_check(*self.args[:3], str(count), *self.args[4:], fault=fault)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout.splitlines()[-1],
                                 f"resource_trend samples={count} cpu_delta_pp={count - 1:.2f} "
                                 f"memory_delta_mib={(count - 1) * 4:.2f} "
                                 f"disk_available_delta_kib={-20 * (count - 1)} "
                                 f"cpu_rising={rising} memory_rising={rising} disk_falling={falling}")

    def test_memory_increases_independently_of_falling_cpu(self):
        result = run_check(*self.args, fault="mixed")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.splitlines()[-1],
                         "resource_trend samples=4 cpu_delta_pp=-3.00 memory_delta_mib=12.00 "
                         "disk_available_delta_kib=814 cpu_rising=no memory_rising=yes disk_falling=no")

    def test_no_summary_when_observation_breaks(self):
        for fault in ["truncated", "no_id", "no_time", "same", "no_pg", "inspect_error", "stopped", "replaced",
                      "db_replaced", "restart", "empty", "malformed", "no_cpu", "no_memory", "no_limit",
                      "negative", "multi", "stats_error", "disk_error", "disk_empty", "disk_bad", "remount",
                      "agent", "stale", "query"]:
            with self.subTest(fault=fault):
                result = run_check(*self.args, fault=fault)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertNotIn("resource_summary", result.stdout)
                self.assertNotIn("round=4/4", result.stdout)
                self.assertNotIn("resource_trend", result.stdout)
                last = [s for s in result.stdout.splitlines() if s.startswith("round=")][-1]
                self.assertEqual(result.stderr.splitlines()[-1], f"resource_trend incomplete=yes {last}")
                if fault == "query":
                    self.assertEqual(result.returncode, 17)

    def test_last_identity_precedes_summary(self):
        result = run_check(*self.args, fault="final_agent")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("round=4/4", result.stdout)
        self.assertIn("resource_trend incomplete=yes round=4/4", result.stderr)
        self.assertNotIn("resource_trend", result.stdout)
        self.assertNotIn("resource_summary", result.stdout)

    def test_invalid_arguments(self):
        for tail in [(), ("picus",), ("-bad", "/"), ("pg", "/"), ("picus", "relative"), ("picus", "/", "more")]:
            with self.subTest(tail=tail):
                result = run_check(*self.args[:4], *tail)
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertNotIn("sample=", result.stderr)
                self.assertNotIn("resource_trend", result.stderr)


class EnduranceTest(unittest.TestCase):
    args = ("endurance", "pg", "rc.30", "4", "picus", "/lab data")

    def test_rotation_and_backlog(self):
        result = run_check(*self.args)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.count("log_rotation role="), 2)
        self.assertIn("role=platform driver=json-file max_size=50m max_file=3", result.stdout)
        self.assertEqual(result.stdout.count("backlog pending="), 4)
        self.assertIn("backlog_summary notifications_start=2 notifications_end=5 notifications_peak=5 "
                      "overdue_cycles_peak=2", result.stdout)

    def test_database_growth_requires_complete_samples(self):
        result = run_check(*self.args)
        self.assertIn("database_summary samples=4 start_bytes=4095 end_bytes=4092 peak_bytes=8192 delta_bytes=-3", result.stdout)
        for fault in ("no_size", "bad_size"):
            result = run_check(*self.args, fault=fault)
            self.assertEqual(result.returncode, 1)
            self.assertIn("completed=1 stage=database_size", result.stderr)
            self.assertNotIn("database_summary", result.stdout)

    def test_unverified_rotation_keeps_observations(self):
        for fault in ("log_missing", "log_changed", "log_error", "log_unsupported"):
            with self.subTest(fault=fault):
                result = run_check(*self.args, fault=fault)
                self.assertEqual(result.returncode, 3, result.stderr)
                self.assertIn("log_rotation verified=no", result.stderr)
                self.assertIn("resource_trend samples=4", result.stdout)
                self.assertNotIn("incomplete=yes", result.stderr)

    def test_interruption_has_no_summary(self):
        for fault in ("backlog_missing", "backlog_bad", "stale", "query", "final_agent"):
            with self.subTest(fault=fault):
                result = run_check(*self.args, fault=fault)
                self.assertEqual(result.returncode, 17 if fault == "query" else 1, result.stderr)
                self.assertNotIn("_summary", result.stdout)
                self.assertIn("incomplete=yes", result.stderr)

    def test_interruption_details(self):
        for fault, failed_round, stage, code in [
            ("query", 3, "query", 17),
            ("final_agent", 4, "identity", 1),
            ("disk_error", 2, "disk", 9),
            ("inspect_error", 1, "containers", 18),
        ]:
            with self.subTest(fault=fault):
                result = run_check(*self.args, fault=fault)
                completed = failed_round - 1
                self.assertEqual(result.returncode, code, result.stderr)
                self.assertIn(f"observation incomplete=yes round={failed_round}/4 completed={completed} "
                              f"stage={stage} exit={code}", result.stderr.splitlines())
                self.assertNotIn("_summary", result.stdout)
                self.assertNotIn("_trend", result.stdout)
                if completed == 0:
                    self.assertNotIn("last_resources", result.stderr)
                    self.assertNotIn("last_backlog", result.stderr)
                    continue
                resources = (
                    "cpu_pct=0.00 memory_mib=0.00 disk_available_kib=1234",
                    "cpu_pct=175.50 memory_mib=1536.00 disk_available_kib=0",
                    "cpu_pct=1.25 memory_mib=256.00 disk_available_kib=8888",
                )
                self.assertIn(f"last_resources {resources[completed - 1]}", result.stderr.splitlines())
                self.assertIn(f"last_backlog notifications={completed + 1} oldest_seconds=30 overdue_cycles=2",
                              result.stderr.splitlines())

    def test_backlog_trend(self):
        for fault, count, deltas, rising in [
            ("", 4, (3, 0, 0), ("yes", "no", "no")),
            ("", 2, (1, 0, 0), ("unknown", "unknown", "unknown")),
            ("backlog_cleared", 4, (3, 0, 0), ("no", "no", "no")),
            ("backlog_aging", 4, (0, 45, 3), ("no", "yes", "yes")),
        ]:
            with self.subTest(fault=fault, count=count):
                result = run_check(*self.args[:3], str(count), *self.args[4:], fault=fault)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(f"backlog_trend samples={count} notifications_delta={deltas[0]} "
                              f"oldest_seconds_delta={deltas[1]} overdue_cycles_delta={deltas[2]} "
                              f"notifications_rising={rising[0]} oldest_rising={rising[1]} "
                              f"overdue_cycles_rising={rising[2]}", result.stdout.splitlines())


class SamplingTest(unittest.TestCase):
    def test_soak(self):
        result = run_check("soak", "pg", "rc.25", "4")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn("resources ", result.stdout)
        self.assertEqual(result.stderr.splitlines(), [f"sample={i} mode=collection" for i in range(1, 5)])
        self.assertEqual([s for s in result.stdout.splitlines() if s.startswith("round=")],
                         [f"round={i}/4" for i in range(1, 5)])

    def test_stop_at_first_failure(self):
        for fault in ["agent", "device", "stale", "query"]:
            with self.subTest(fault=fault):
                result = run_check("soak", "pg", "rc.25", "1921", fault=fault)
                self.assertEqual(result.returncode, 17 if fault == "query" else 1, result.stderr)
                self.assertEqual(result.stderr.count("sample="), 3)
                self.assertNotIn("resource_trend", result.stderr)

    def test_missing_soak_identities(self):
        result = run_check("soak", "pg", "rc.31", "3", fault="truncated")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("observation incomplete=yes round=1/3 completed=0 stage=collection exit=1",
                      result.stderr.splitlines())
        self.assertNotIn("round=2", result.stdout)

    def test_interrupted_wait(self):
        for args in [("soak", "pg", "rc.25", "4"), EnduranceTest.args]:
            with self.subTest(mode=args[0]):
                result = run_check(*args, fault="interrupted_wait")
                self.assertEqual(result.returncode, 143, result.stderr)
                self.assertIn("observation incomplete=yes round=1/4 completed=1 stage=wait exit=143",
                              result.stderr.splitlines())
                self.assertEqual(result.stderr.count("sample="), 1)
                self.assertNotIn("_summary", result.stdout)
                self.assertNotIn("_trend", result.stdout)

    def test_invalid_rounds_before_query(self):
        for args in [(), ("",), ("0",), ("1",), ("02",), ("-2",), ("2.5",), ("1922",),
                     ("999999999999999999999",), ("2", "3")]:
            with self.subTest(args=args):
                result = run_check("soak", "pg", "rc.25", *args)
                self.assertEqual(result.returncode, 2)
                self.assertNotIn("sample=", result.stderr)
                self.assertNotIn("resource_trend", result.stderr)

    def test_existing_modes(self):
        for args, samples in [(("heartbeats",), 1), (("continuity", "pg", "rc.25"), 2),
                              (("collection", "pg", "rc.25"), 2),
                              (("recovery", "pg", "rc.25", "hadoop102"), 3)]:
            with self.subTest(args=args):
                result = run_check(*args)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stderr.count("sample="), samples)
                self.assertNotIn("round=", result.stdout)


@unittest.skipUnless(os.environ.get("PICUS_PGLITE_DIR"), "未指定隔离的 PGlite 测试目录")
class CollectionSQLTest(unittest.TestCase):
    def test_samples(self):
        sql = SCRIPT.split("WITH expected", 1)[1].split(r"\gset", 1)[0]
        sql = ("WITH expected" + sql).replace(":'mode'", "'collection'").replace(
            ":'expected'", "'rc.25'").replace(":'recovering'", "''")
        devices = """(SELECT n AS id, 'hadoop'||n AS name, now() AS last_seen_at,
          'rc.25' AS edge_version FROM generate_series(101,103) n)"""
        agents = """(SELECT n AS id, n AS device_id, 'host' AS runtime, now() AS last_seen_at,
          'rc.25' AS edge_version, jsonb_build_object('at', now(), 'cpu_percent', 0,
          'memory_percent', 50.25, 'disk_percent', 100) AS metrics FROM generate_series(101,103) n)"""
        sql = sql.replace("LEFT JOIN devices d", f"LEFT JOIN {devices} d").replace(
            "FROM devices d JOIN edge_agents a", f"FROM {devices} d JOIN {agents} a")
        cases = {"valid": sql}
        for key, value in [("cpu_percent", "0"), ("memory_percent", "50.25"), ("disk_percent", "100")]:
            for bad in ["-0.01", "100.01", "null", "'25'::text", "false"]:
                cases[f"{key}={bad}"] = sql.replace(f"'{key}', {value}", f"'{key}', {bad}")
        for field in ["'at', now()", "name, now() AS last_seen_at", "runtime, now() AS last_seen_at"]:
            for offset in ["-45", "1"]:
                cases[f"{field} {offset}"] = sql.replace(field, field.replace(
                    "now()", f"now() + interval '{offset} seconds'"))
        cases["missing timestamp"] = sql.replace("'at', now(), ", "")
        cases["duplicate agent"] = sql.replace("AS metrics FROM generate_series(101,103) n",
                                               "AS metrics FROM generate_series(101,103) n CROSS JOIN generate_series(1,2)")
        cases["missing"] = sql.replace(", 'disk_percent', 100", "")
        cases["missing host"] = sql.replace("AS metrics FROM generate_series(101,103)",
                                            "AS metrics FROM generate_series(101,102)")
        cases["runtime"] = sql.replace("'host' AS runtime", "'k8s' AS runtime")
        cases["agent version"] = sql.replace("'rc.25' AS edge_version, jsonb", "'old' AS edge_version, jsonb")
        cases["device version"] = sql.replace("'rc.25' AS edge_version FROM", "'old' AS edge_version FROM")
        backlog = SCRIPT.split(r"\if :endurance", 1)[1].split(r"\gset", 1)[0]
        cases["backlog"] = """
          WITH notify_deliveries(status, created_at) AS (VALUES
            ('pending', now() - interval '1 second'), ('retrying', now() - interval '45 seconds'),
            ('sent', now() - interval '2 hours'), ('held', now() - interval '3 hours')),
          incident_alert_cycles(status, resolve_after) AS (VALUES
            ('resolving', now()), ('resolving', now() + interval '1 hour'), ('resolved', now()))
          SELECT pending = 1 AND retrying = 1 AND oldest_seconds = 45 AND overdue = 1 AS sample_ok
          FROM (""" + backlog + ") b"
        runner = """
          const { PGlite } = require('@electric-sql/pglite');
          (async () => {
            const db = new PGlite();
            const results = {};
            await db.exec("BEGIN READ ONLY");
            for (const [name, sql] of Object.entries(JSON.parse(require('fs').readFileSync(0, 'utf8'))))
              results[name] = (await db.query(sql)).rows[0].sample_ok;
            await db.exec("ROLLBACK");
            await db.close();
            console.log(JSON.stringify(results));
          })().catch(e => { console.error(e.message); process.exitCode = 1; });
        """
        result = subprocess.run(["node", "-e", runner], cwd=os.environ["PICUS_PGLITE_DIR"],
                                input=json.dumps(cases), text=True, capture_output=True, timeout=60)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), {name: name in {"valid", "backlog"} for name in cases})


if __name__ == "__main__":
    unittest.main()
