"""生成 Picus 事件 RED 演练用的 OpenMetrics 历史样本，不连接任何服务。"""

import argparse
from pathlib import Path
import sys


STEP = 10
WINDOW = 300
# 每 10 秒的错误数和落在各个非累积延迟区间的请求数。延迟单位为秒。
BOUNDS = ("0.05", "0.1", "0.5", "1", "2")
CHECKOUT = (10, (0, 750, 50, 0, 0))
DEGRADED = (100, (0, 0, 0, 275, 25))
CART = (0, (200, 0, 0, 0, 0))
STAGING = (0, (2000, 0, 0, 0, 0))


def samples(start):
    services = (
        ("qa", "POST /checkout", CHECKOUT, DEGRADED),
        ("qa", "GET /cart", CART, CART),
        ("staging", "POST /checkout", STAGING, STAGING),
    )
    # 每个时间戳记录刚结束的区间。T 的样本属于基线，T+300 的样本仍属于故障。
    for elapsed in range(-WINDOW, 2 * WINDOW + STEP, STEP):
        bad = min(WINDOW, max(0, elapsed)) // STEP
        normal = (elapsed + WINDOW) // STEP - bad
        at = start + elapsed
        for env, endpoint, baseline, fault in services:
            labels = (f'service="rc27-checkout",service_namespace="acceptance",deployment_environment="{env}",'
                      f'span_kind="SPAN_KIND_SERVER",span_name="{endpoint}",service_instance_id="rc27-{env}-1",'
                      'job="tempo-metrics-generator"')
            errors = normal * baseline[0] + bad * fault[0]
            bins = [normal * a + bad * b for a, b in zip(baseline[1], fault[1])]
            total = sum(bins)
            for status, count in (("OK", total - errors), ("ERROR", errors)):
                yield f'traces_spanmetrics_calls_total{{{labels},status_code="STATUS_CODE_{status}"}} {count} {at}'
            cumulative = 0
            for bound, count in zip(BOUNDS, bins):
                cumulative += count
                yield f'traces_spanmetrics_latency_bucket{{{labels},le="{bound}"}} {cumulative} {at}'
            yield f'traces_spanmetrics_latency_bucket{{{labels},le="+Inf"}} {total} {at}'
            yield f'traces_spanmetrics_latency_count{{{labels}}} {total} {at}'
            seconds = sum(float(bound) * count for bound, count in zip(BOUNDS, bins))
            yield f'traces_spanmetrics_latency_sum{{{labels}}} {seconds:g} {at}'
    yield "# EOF"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--start", type=int, required=True, help="事件开始时间，Unix 秒")
    parser.add_argument("--output", type=Path, help="新建 .om 文件，默认输出到 stdout")
    args = parser.parse_args()
    if not WINDOW <= args.start <= 253402300799 - 2 * WINDOW:
        parser.error("--start 应为 Unix 秒，并为前后窗口留出时间")
    if args.output:
        with args.output.open("x", encoding="ascii", newline="\n") as output:
            for line in samples(args.start):
                print(line, file=output)
    else:
        sys.stdout.reconfigure(newline="\n")
        for line in samples(args.start):
            print(line)
