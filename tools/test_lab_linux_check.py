"""用 shell 替身验证采样流程。可选的 SQL 用例只在内存 PostgreSQL 中执行。"""

import json
import os
from pathlib import Path
import subprocess
import unittest

SCRIPT = Path(__file__).with_name("lab-linux-check.sh").read_text(encoding="utf-8")
STUB = r"""
tick=1
sleep() {
  [ "$1" = 45 ] || exit 90
  tick=$((tick + 1))
}
docker() {
  cat >/dev/null
  echo "sample=$tick mode=$9" >&2
  device=101
  agent=201
  case "$fault:$tick" in
    device:3) device=301;;
    agent:3) agent=401;;
    query:3) return 17;;
  esac
  echo "hadoop101 id=$device agent=$agent matches=1"
  echo "hadoop102 id=102 agent=202 matches=1"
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


class SamplingTest(unittest.TestCase):
    def test_soak(self):
        result = run_check("soak", "pg", "rc.25", "4")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stderr.splitlines(), [f"sample={i} mode=collection" for i in range(1, 5)])
        self.assertEqual([s for s in result.stdout.splitlines() if s.startswith("round=")],
                         [f"round={i}/4" for i in range(1, 5)])

    def test_stop_at_first_failure(self):
        for fault in ["agent", "device", "stale", "query"]:
            with self.subTest(fault=fault):
                result = run_check("soak", "pg", "rc.25", "1921", fault=fault)
                self.assertEqual(result.returncode, 17 if fault == "query" else 1, result.stderr)
                self.assertEqual(result.stderr.count("sample="), 3)

    def test_invalid_rounds_before_query(self):
        for args in [(), ("",), ("0",), ("1",), ("02",), ("-2",), ("2.5",), ("1922",),
                     ("999999999999999999999",), ("2", "3")]:
            with self.subTest(args=args):
                result = run_check("soak", "pg", "rc.25", *args)
                self.assertEqual(result.returncode, 2)
                self.assertNotIn("sample=", result.stderr)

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
        self.assertEqual(json.loads(result.stdout), {name: name == "valid" for name in cases})


if __name__ == "__main__":
    unittest.main()
