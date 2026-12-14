"""生成 Picus 事件 RED 演练用的 OpenMetrics 历史样本，不连接任何服务。"""

import argparse
from pathlib import Path
import re
import sys


STEP = 10
WINDOW = 300
DEFAULT_SERVICE = "rc27-checkout"
# 每次计数的错误数和落在各个非累积延迟区间的请求数。延迟单位为秒。
BOUNDS = ("0.05", "0.1", "0.5", "1", "2")
CHECKOUT = (10, (0, 750, 50, 0, 0))
DEGRADED = (100, (0, 0, 0, 275, 25))
CART = (0, (200, 0, 0, 0, 0))
STAGING = (0, (2000, 0, 0, 0, 0))
STOREFRONT = (0, (0, 380, 20, 0, 0))
TINY = (0, (0, 1, 0, 0, 0))


def history_end(recovery):
    return WINDOW + (1800 if recovery else WINDOW)


def samples(start, service=DEFAULT_SERVICE, recovery=False):
    services = [
        (service, "qa", "POST /checkout", STEP, CHECKOUT, DEGRADED),
        (service, "qa", "GET /cart", STEP, CART, CART),
        (service, "staging", "POST /checkout", STEP, STAGING, STAGING),
    ]
    if recovery:
        services.extend([
            ("storefront-gateway", "qa", "GET /storefront", STEP, STOREFRONT, STOREFRONT),
            ("tiny-gateway", "qa", "GET /tiny", 60, TINY, TINY),
        ])
    # 每个时间戳记录刚结束的区间。组结束 E=T+300，第二次恶化在 (E+10min, E+15min]。
    for elapsed in range(-WINDOW, history_end(recovery) + STEP, STEP):
        degraded = min(WINDOW, max(0, elapsed)) + min(WINDOW, max(0, elapsed - WINDOW - 600))
        at = start + elapsed
        for name, env, endpoint, interval, baseline, fault in services:
            # 低流量入口每分钟仅发生一次请求，其他入口每 10 秒累加一次。
            bad = degraded // interval
            normal = (elapsed + WINDOW) // interval - bad
            instance = "rc27" if name == DEFAULT_SERVICE else name
            labels = (f'service="{name}",service_namespace="acceptance",deployment_environment="{env}",'
                      f'span_kind="SPAN_KIND_SERVER",span_name="{endpoint}",service_instance_id="{instance}-{env}-1",'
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
    parser.add_argument("--service", default=DEFAULT_SERVICE, help="主服务名称，默认 rc27-checkout")
    parser.add_argument("--recovery", action="store_true", help="扩展到组结束后 30 分钟，增加稳定和低样本入口")
    parser.add_argument("--output", type=Path, help="新建 .om 文件，默认输出到 stdout")
    args = parser.parse_args()
    if not re.fullmatch(r"[A-Za-z0-9_.-]+", args.service):
        parser.error("--service 仅支持英文字母、数字、点、下划线和连字符")
    if args.recovery and args.service in {"storefront-gateway", "tiny-gateway"}:
        parser.error("--service 不能与对照入口同名")
    if not WINDOW <= args.start <= 253402300799 - history_end(args.recovery):
        parser.error("--start 应为 Unix 秒，并为前后窗口留出时间")
    if args.output:
        with args.output.open("x", encoding="ascii", newline="\n") as output:
            for line in samples(args.start, args.service, args.recovery):
                print(line, file=output)
    else:
        sys.stdout.reconfigure(newline="\n")
        for line in samples(args.start, args.service, args.recovery):
            print(line)
