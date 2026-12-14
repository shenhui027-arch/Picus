from pathlib import Path
import re
import subprocess
import sys
import unittest


SCRIPT = Path(__file__).with_name("lab-red.py")
START = 1770000017  # Deliberately off the minute boundary.


class RedHistoryTest(unittest.TestCase):
    def test_exported_windows_and_scope(self):
        body = subprocess.check_output([sys.executable, str(SCRIPT), "--start", str(START)])
        self.assertTrue(body.endswith(b"\n# EOF\n"))
        self.assertNotIn(b"\r", body)
        series = {}
        for line in body.decode("ascii").splitlines()[:-1]:
            identity, value, timestamp = line.rsplit(" ", 2)
            metric, labels = identity.split("{")
            labels = dict(re.findall(r'(\w+)="([^"]*)"', labels))
            self.assertEqual(labels["service"], "rc27-checkout")
            self.assertEqual(labels["service_namespace"], "acceptance")
            self.assertEqual(labels["span_kind"], "SPAN_KIND_SERVER")
            key = (labels["deployment_environment"], labels["span_name"], metric,
                   labels.get("le") or labels.get("status_code"))
            points = series.setdefault(key, {})
            self.assertNotIn(int(timestamp), points)
            points[int(timestamp)] = float(value)
        self.assertEqual(len(series), 30)
        for points in series.values():
            self.assertEqual(list(points), list(range(START - 300, START + 601, 10)))
            self.assertEqual(list(points.values()), sorted(points.values()))

        def delta(end, env, metric, label=None, endpoint=None):
            return sum(points[end] - points[end - 300]
                       for (scope, route, name, dim), points in series.items()
                       if scope == env and (endpoint is None or endpoint == route)
                       and name == "traces_spanmetrics_" + metric and (label is None or dim == label))

        for i, (requests, errors, p95) in enumerate([(30000, 300, "0.1"), (15000, 3000, "1"), (30000, 300, "0.1")]):
            end = START + 300 * i
            self.assertEqual(delta(end, "qa", "calls_total"), requests)
            self.assertEqual(delta(end, "qa", "calls_total", "STATUS_CODE_ERROR"), errors)
            self.assertEqual(delta(end, "qa", "calls_total", endpoint="GET /cart"), 6000)
            self.assertEqual(delta(end, "qa", "latency_count"), requests)
            buckets = [delta(end, "qa", "latency_bucket", bound)
                       for bound in ("0.05", "0.1", "0.5", "1", "2", "+Inf")]
            self.assertEqual(buckets, sorted(buckets))
            self.assertEqual(buckets[-1], requests)
            self.assertEqual(delta(end, "qa", "latency_bucket", p95), requests * 0.95)
            self.assertEqual(delta(end, "staging", "calls_total", endpoint="POST /checkout"), 60000)
            self.assertEqual(delta(end, "staging", "calls_total", "STATUS_CODE_ERROR"), 0)


if __name__ == "__main__":
    unittest.main()
