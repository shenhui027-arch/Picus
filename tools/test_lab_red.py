from pathlib import Path
import re
import subprocess
import sys
import unittest


SCRIPT = Path(__file__).with_name("lab-red.py")
START = 1770000017  # Deliberately off the minute boundary.


class RedHistoryTest(unittest.TestCase):
    def export(self, *options, end=600):
        body = subprocess.check_output([sys.executable, str(SCRIPT), "--start", str(START), *options])
        self.assertTrue(body.endswith(b"\n# EOF\n"))
        self.assertNotIn(b"\r", body)
        series = {}
        for line in body.decode("ascii").splitlines()[:-1]:
            identity, value, timestamp = line.rsplit(" ", 2)
            metric, labels = identity.split("{")
            labels = dict(re.findall(r'(\w+)="([^"]*)"', labels))
            self.assertEqual(labels["service_namespace"], "acceptance")
            self.assertEqual(labels["span_kind"], "SPAN_KIND_SERVER")
            key = (labels["service"], labels["deployment_environment"], labels["span_name"], metric,
                   labels.get("le") or labels.get("status_code"))
            points = series.setdefault(key, {})
            self.assertNotIn(int(timestamp), points)
            points[int(timestamp)] = float(value)
        for points in series.values():
            self.assertEqual(list(points), list(range(START - 300, START + end + 1, 10)))
            self.assertEqual(list(points.values()), sorted(points.values()))

        def delta(end, env, metric, label=None, endpoint=None, service="rc27-checkout"):
            return sum(points[end] - points[end - 300]
                       for (entry, scope, route, name, dim), points in series.items()
                       if entry == service and scope == env and (endpoint is None or endpoint == route)
                       and name == "traces_spanmetrics_" + metric and (label is None or dim == label))

        return series, delta

    def test_exported_windows_and_scope(self):
        series, delta = self.export()
        self.assertEqual(len(series), 30)
        self.assertEqual({key[0] for key in series}, {"rc27-checkout"})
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

    def test_last_five_minutes_at_each_recheck(self):
        main = "rc28-checkout"
        series, delta = self.export("--service", main, "--recovery", end=2100)
        self.assertEqual(len(series), 50)
        self.assertEqual({key[0] for key in series}, {main, "storefront-gateway", "tiny-gateway"})
        # Include intervening buckets so an extended relapse cannot pass on the three checkpoints alone.
        for minute in range(-5, 31, 5):
            end = START + 300 + minute * 60
            requests, errors, p95 = (15000, 3000, "1") if minute in (0, 15) else (30000, 300, "0.1")
            self.assertEqual(delta(end, "qa", "calls_total", service=main), requests)
            self.assertEqual(delta(end, "qa", "calls_total", "STATUS_CODE_ERROR", service=main), errors)
            self.assertEqual(delta(end, "qa", "latency_bucket", p95, service=main), requests * 0.95)
            self.assertEqual(delta(end, "staging", "calls_total", service=main), 60000)
            for service, total in (("storefront-gateway", 12000), ("tiny-gateway", 5)):
                self.assertEqual(delta(end, "qa", "calls_total", service=service), total)
                self.assertEqual(delta(end, "qa", "calls_total", "STATUS_CODE_ERROR", service=service), 0)
                self.assertEqual(delta(end, "qa", "latency_count", service=service), total)
            self.assertEqual(delta(end, "qa", "latency_bucket", "0.1", service="storefront-gateway"), 11400)


if __name__ == "__main__":
    unittest.main()
