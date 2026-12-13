"""在隔离的演练网络提供 1,000 个模拟服务的 Prometheus 计数器。"""

import time
from http.server import BaseHTTPRequestHandler, HTTPServer


def samples(now, elapsed):
    yield "# TYPE traces_spanmetrics_calls_total counter"
    for i in range(1000):
        # 同名跨命名空间。混入无流量、延迟上报、仅客户端、降级和异常样本。
        namespace = "payments" if i < 500 else "orders"
        kind = "CLIENT" if i % 17 == 0 else "SERVER"
        timestamp = f" {int((now - 180) * 1000)}" if i % 19 == 0 else ""
        rate = 0 if i % 7 == 0 else i % 47 + 1
        errors = 0.32 if i % 11 == 0 else 0.045 if i % 5 == 0 else 0
        for status, fraction in (("OK", 1 - errors), ("ERROR", errors)):
            labels = (f'service="checkout-{i % 500:03}",service_namespace="{namespace}",'
                      f'deployment_environment="lab",span_kind="{kind}",'
                      f'status_code="{status}",service_instance_id="sim-{i}"')
            yield f"traces_spanmetrics_calls_total{{{labels}}} {int(elapsed * rate * fraction)}{timestamp}"


class Metrics(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/metrics":
            self.send_error(404)
            return
        body = ("\n".join(samples(time.time(), time.monotonic() - start + 40)) + "\n").encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; version=0.0.4")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    start = time.monotonic()
    with HTTPServer(("", 8100), Metrics) as server:
        server.serve_forever()
