"""在隔离的演练网络提供 1,000 个模拟服务的 Prometheus 计数器。"""

import argparse
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer


def samples(now, elapsed, *, history=False):
    for i in range(1000):
        # 同名跨命名空间。混入无流量、延迟上报、仅客户端、降级和异常样本。
        namespace = "payments" if i < 500 else "orders"
        kind = "CLIENT" if i % 17 == 0 else "SERVER"
        delayed = i % 19 == 0
        if history:
            # OpenMetrics 时间戳用秒。标签与下方实时抓取的目标保持一致。
            timestamp = f" {now - (180 if delayed else 0)}"
        else:
            timestamp = f" {int((now - 180) * 1000)}" if delayed else ""
        rate = 0 if i % 7 == 0 else i % 47 + 1
        errors = 0.32 if i % 11 == 0 else 0.045 if i % 5 == 0 else 0
        for status, fraction in (("OK", 1 - errors), ("ERROR", errors)):
            labels = (f'service="checkout-{i % 500:03}",service_namespace="{namespace}",'
                      f'deployment_environment="lab",span_kind="{kind}",'
                      f'status_code="{status}",service_instance_id="sim-{i}"')
            if history:
                labels += ',job="picus-perf",instance="picus-perf-exporter:8100"'
            yield f"traces_spanmetrics_calls_total{{{labels}}} {int(elapsed * rate * fraction)}{timestamp}"


def history(end):
    # 多留一个完整时间桶和导入时间。分批输出，避免常驻百万条样本。
    for at in range(end - 6 * 3600 - 900, end + 1, 30):
        sys.stdout.write("\n".join(samples(at, at, history=True)) + "\n")
    sys.stdout.write("# EOF\n")


class Metrics(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/metrics":
            self.send_error(404)
            return
        now = time.time()
        elapsed = now if args.replay else time.monotonic() - start + 40
        body = ("# TYPE traces_spanmetrics_calls_total counter\n" + "\n".join(samples(now, elapsed)) + "\n").encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; version=0.0.4")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--history", action="store_true", help="向标准输出写入 6 小时 15 分钟的合成 OpenMetrics 样本")
    mode.add_argument("--replay", action="store_true", help="使用与 --history 连续的计数器进行实时抓取")
    args = parser.parse_args()
    if args.history:
        sys.stdout.reconfigure(newline="\n")
        history(int(time.time()))
        sys.exit()
    start = time.monotonic()
    with HTTPServer(("", 8100), Metrics) as server:
        server.serve_forever()
