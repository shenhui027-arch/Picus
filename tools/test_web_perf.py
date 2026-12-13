"""服务首屏历史覆盖率回归。使用与 web-perf.py 相同的 Python 环境执行。"""

import runpy
import unittest
from pathlib import Path

perf = runpy.run_path(str(Path(__file__).with_name("web-perf.py")))
coverage = perf["history_coverage"]


class LatencyTest(unittest.TestCase):
    def test_nearest_rank_preserves_slow_outliers(self):
        tail = perf["tail_latency"]
        rows = [{"data_ms": value} for value in [2723] + list(range(1, 20))]
        self.assertEqual(tail(rows), {"p95_data_ms": 19, "peak_data_ms": 2723})
        self.assertEqual(tail(rows[:13])["p95_data_ms"], 2723)
        self.assertEqual(tail([]), {})


def history(samples):
    series = [{"metric": {}, "values": samples}] if samples else []
    return {"status": "success", "data": {"resultType": "matrix", "result": series}}


class HistoryTest(unittest.TestCase):
    def test_six_hours_require_every_bucket(self):
        samples = [[end, "1000"] for end in range(300, 21601, 300)]
        for values, covered in [(samples, 72), (samples[-3:], 3), ([], 0), (samples[:-1] + [[21600, "999"]], 71)]:
            with self.subTest(covered=covered):
                result = coverage(history(values), 21600, 1000)
                self.assertEqual(result["covered_buckets"], covered)
                self.assertEqual(result["passed"], covered == 72)
                self.assertEqual(len(result["buckets"]), 72)
                if covered == 3:
                    self.assertIsNone(result["buckets"][-4]["services"])
                    self.assertEqual(result["buckets"][-3], {"end": 21000, "services": 1000})

    def test_invalid_samples_and_partial_results(self):
        for extra in [[300, "1000"], [601, "1000"], [21900, "1000"], [600, "NaN"], [600, "-1"], [600, "999.9"]]:
            with self.subTest(extra=extra), self.assertRaises(ValueError):
                coverage(history([[300, "1000"], extra]), 21600, 1000)
        with self.assertRaises(ValueError):
            coverage({**history([]), "warnings": ["partial"]}, 21600, 1000)


if __name__ == "__main__":
    unittest.main()
