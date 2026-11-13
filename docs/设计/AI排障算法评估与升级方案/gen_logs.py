"""向实验环境的 Loki 推送带标注的合成故障日志。

用法：python gen_logs.py <场景> [每分钟基线行数] [总分钟数] [故障分钟数]
场景：s2 延迟升高、s3 依赖故障、s4 日志突增、scale 只有基线（量级测试）。
（s1 错误率升高直接用演示负载 picus-demo 自带的 order-api 连接池故障。）

五个服务、五种日志格式（nginx access/error、Java logback 带堆栈、JSON、logfmt、Go 标准库风格），
基线里带稳定出现的「背景错误」，故障段叠加各场景的异常日志。每个场景的根因日志与开始时间写入
数据/truth-<场景>.json，供 measure.py 判断是否命中。
"""
import json
import random
import sys
import time
import uuid
from datetime import datetime

from rcaexp import TZ, loki_push

scenario = sys.argv[1]
RATE = int(sys.argv[2]) if len(sys.argv) > 2 else 2000   # 基线每分钟行数
TOTAL_MIN = int(sys.argv[3]) if len(sys.argv) > 3 else 30
FAULT_MIN = int(sys.argv[4]) if len(sys.argv) > 4 else 10
rnd = random.Random(hash(scenario) & 0xFFFF)

end = time.time() - 60
start = end - TOTAL_MIN * 60
fault_at = end - FAULT_MIN * 60


def dt(t):
    return datetime.fromtimestamp(t, TZ)


def ip():
    return f"10.{rnd.randint(0, 9)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"


def tid():
    return uuid.UUID(int=rnd.getrandbits(128)).hex


STACK = ("\n\tat com.example.order.client.PayClient.charge(PayClient.java:88)"
         "\n\tat com.example.order.service.OrderService.create(OrderService.java:142)"
         "\n\tat com.example.order.web.OrderController.create(OrderController.java:57)"
         "\n\tat java.base/jdk.internal.reflect.DirectMethodHandleAccessor.invoke(DirectMethodHandleAccessor.java:103)"
         "\n\tat org.springframework.web.servlet.FrameworkServlet.service(FrameworkServlet.java:885)"
         "\n\tat org.apache.tomcat.util.threads.TaskThread$WrappingRunnable.run(TaskThread.java:63)")

# ---- 各服务的正常日志 ----


def gateway(t):
    path = rnd.choice([f"/api/orders/{rnd.randint(100000, 999999)}", "/api/orders", "/api/pay", f"/api/users/{rnd.randint(1, 50000)}/profile",
                       "/api/cart", f"/api/items/{rnd.randint(1, 9999)}"])
    status = rnd.choices([200, 201, 304, 404, 499], [90, 4, 3, 2, 1])[0]
    rt = rnd.lognormvariate(-3.3, 0.5)
    line = (f'{ip()} - - [{dt(t).strftime("%d/%b/%Y:%H:%M:%S +0800")}] "{rnd.choice(["GET", "GET", "POST"])} {path} HTTP/1.1" {status} '
            f'{rnd.randint(120, 9000)} "-" "okhttp/4.9.3" rt={rt:.3f} uct=0.001 urt={rt * 0.95:.3f} upstream={ip()}:8080')
    return "info", line


def order_svc(t):
    ts = dt(t).strftime("%Y-%m-%d %H:%M:%S.") + f"{int(t * 1000) % 1000:03d}"
    th = f"http-nio-8080-exec-{rnd.randint(1, 40)}"
    r = rnd.random()
    if r < 0.55:
        return "info", f"{ts} INFO  [{th}] c.e.order.OrderService - 订单创建成功 orderId={rnd.randint(100000, 999999)} userId={rnd.randint(1, 50000)} amount={rnd.uniform(9, 999):.2f} 耗时={rnd.randint(18, 90)}ms"
    if r < 0.85:
        return "info", f"{ts} INFO  [{th}] c.e.order.OrderQuery - 查询订单 orderId={rnd.randint(100000, 999999)} 命中缓存={rnd.choice(['true', 'false'])} 耗时={rnd.randint(1, 20)}ms"
    if r < 0.97:
        return "debug", f"{ts} DEBUG [{th}] c.e.order.cache.LocalCache - evict key=order:{rnd.randint(100000, 999999)} size={rnd.randint(8000, 9999)}"
    if r < 0.995:
        return "warn", f"{ts} WARN  [{th}] c.e.order.OrderService - 库存不足，下单被拒绝 sku=SKU-{rnd.randint(1, 9999):05d} userId={rnd.randint(1, 50000)}"
    # 背景错误：一直都有的偶发死锁重试
    return "error", f"{ts} ERROR [{th}] c.e.order.dao.OrderDao - Deadlock found when trying to get lock; try restarting transaction orderId={rnd.randint(100000, 999999)}"


def user_svc(t):
    r = rnd.random()
    base = {"ts": dt(t).isoformat(timespec="milliseconds"), "trace_id": tid()}
    if r < 0.7:
        base.update(level="info", logger="user.handler", msg="get profile", uid=rnd.randint(1, 50000), cost_ms=rnd.randint(1, 15), cache="hit")
    elif r < 0.93:
        base.update(level="info", logger="user.auth", msg="token verified", uid=rnd.randint(1, 50000), cost_ms=rnd.randint(1, 5))
    elif r < 0.99:
        base.update(level="debug", logger="user.cache", msg="cache refresh", keys=rnd.randint(10, 300), cost_ms=rnd.randint(2, 40))
    else:
        base.update(level="warn", logger="user.handler", msg="user not found", uid=rnd.randint(50001, 99999))
    return base["level"], json.dumps(base, ensure_ascii=False)


def pay_svc(t):
    ts = dt(t).isoformat(timespec="milliseconds")
    r = rnd.random()
    if r < 0.8:
        return "info", f'ts={ts} level=info caller=charge.go:132 msg="charge ok" order={rnd.randint(100000, 999999)} channel={rnd.choice(["alipay", "wechat", "unionpay"])} cost_ms={rnd.randint(60, 220)} trace_id={tid()}'
    if r < 0.97:
        return "info", f'ts={ts} level=info caller=notify.go:61 msg="callback delivered" order={rnd.randint(100000, 999999)} attempts=1 trace_id={tid()}'
    if r < 0.995:
        return "warn", f'ts={ts} level=warn caller=charge.go:140 msg="charge declined" order={rnd.randint(100000, 999999)} reason=insufficient_funds trace_id={tid()}'
    return "error", f'ts={ts} level=error caller=notify.go:77 msg="callback failed" order={rnd.randint(100000, 999999)} err="merchant endpoint returned 500" attempts={rnd.randint(1, 3)} trace_id={tid()}'


def inventory_svc(t):
    ts = dt(t).strftime("%Y/%m/%d %H:%M:%S")
    r = rnd.random()
    if r < 0.6:
        return "info", f"{ts} reserve.go:88: reserved sku=SKU-{rnd.randint(1, 9999):05d} qty={rnd.randint(1, 5)} warehouse=wh-{rnd.randint(1, 6)}"
    if r < 0.9:
        return "info", f"{ts} release.go:41: released sku=SKU-{rnd.randint(1, 9999):05d} qty={rnd.randint(1, 5)} reason=timeout"
    return "info", f"{ts} health.go:19: heartbeat ok seq={int(t)} goroutines={rnd.randint(40, 90)}"


SERVICES = [("gateway", gateway, 35), ("order-svc", order_svc, 25), ("user-svc", user_svc, 18), ("pay-svc", pay_svc, 12), ("inventory-svc", inventory_svc, 10)]

events = []  # (t, service, level, line)
n_base = RATE * TOTAL_MIN
weights = [w for _, _, w in SERVICES]
for _ in range(n_base):
    t = rnd.uniform(start, end)
    name, fn, _ = rnd.choices(SERVICES, weights)[0]
    lv, line = fn(t)
    events.append((t, name, lv, line))

truth = {"scenario": scenario, "start": start, "fault_at": fault_at, "end": end, "rate_per_min": RATE}


def burst(n, t0, t1, name, fn):
    for _ in range(n):
        t = rnd.uniform(t0, t1)
        lv, line = fn(t)
        events.append((t, name, lv, line))


fault_scale = RATE / 2000 * FAULT_MIN  # 故障日志量随基线规模与故障时长放大

if scenario == "s2":  # 延迟升高：pay-svc 调银行网关变慢，上游超时
    def slow(t):
        return "warn", f'ts={dt(t).isoformat(timespec="milliseconds")} level=warn caller=bankgw.go:204 msg="bank-gw response slow" channel=unionpay cost_ms={rnd.randint(2800, 9000)} threshold_ms=2000 trace_id={tid()}'

    def order_to(t):
        ts = dt(t).strftime("%Y-%m-%d %H:%M:%S.") + f"{int(t * 1000) % 1000:03d}"
        return "error", f"{ts} ERROR [http-nio-8080-exec-{rnd.randint(1, 40)}] c.e.order.client.PayClient - 调用 pay-svc 失败 orderId={rnd.randint(100000, 999999)}: java.net.SocketTimeoutException: Read timed out{STACK}"

    def gw_to(t):
        return "error", (f'{dt(t).strftime("%Y/%m/%d %H:%M:%S")} [error] 31#31: *{rnd.randint(10000, 99999)} upstream timed out (110: Connection timed out) while reading response header from upstream, '
                         f'client: {ip()}, server: api.example.com, request: "POST /api/pay HTTP/1.1", upstream: "http://{ip()}:8080/api/pay"')
    burst(int(30 * fault_scale), fault_at, end, "pay-svc", slow)
    burst(int(45 * fault_scale), fault_at + 20, end, "order-svc", order_to)
    burst(int(60 * fault_scale), fault_at + 25, end, "gateway", gw_to)
    truth.update(root_service="pay-svc", root_pattern="bank-gw response slow", kind="延迟升高",
                 alert_service="gateway", note="pay-svc 调用银行网关变慢，order-svc 与 gateway 超时是下游表现")

elif scenario == "s3":  # 依赖故障：redis 不可用，user-svc 报错并向上游扩散
    def redis_down(t):
        return "error", json.dumps({"ts": dt(t).isoformat(timespec="milliseconds"), "level": "error", "logger": "user.cache", "msg": "redis command failed",
                                    "error": "dial tcp 10.0.3.7:6379: connect: connection refused", "cmd": rnd.choice(["GET", "SETEX"]), "uid": rnd.randint(1, 50000), "trace_id": tid()})

    def order_user(t):
        ts = dt(t).strftime("%Y-%m-%d %H:%M:%S.") + f"{int(t * 1000) % 1000:03d}"
        return "error", f"{ts} ERROR [http-nio-8080-exec-{rnd.randint(1, 40)}] c.e.order.client.UserClient - 调用 user-svc 失败 userId={rnd.randint(1, 50000)} status=503 body=service unavailable"

    def gw_502(t):
        return "error", (f'{ip()} - - [{dt(t).strftime("%d/%b/%Y:%H:%M:%S +0800")}] "GET /api/users/{rnd.randint(1, 50000)}/profile HTTP/1.1" 502 '
                         f'166 "-" "okhttp/4.9.3" rt=0.012 uct=0.001 urt=0.011 upstream={ip()}:8080')
    burst(int(80 * fault_scale), fault_at, end, "user-svc", redis_down)
    burst(int(50 * fault_scale), fault_at + 5, end, "order-svc", order_user)
    burst(int(120 * fault_scale), fault_at + 5, end, "gateway", gw_502)
    truth.update(root_service="user-svc", root_pattern="connection refused", kind="依赖故障",
                 alert_service="gateway", note="user-svc 连不上 redis，order-svc 与 gateway 的错误是扩散")

elif scenario == "s4":  # 日志突增：一条配置加载失败，引发重试风暴
    def cfg(t):
        return "error", f'{dt(t).strftime("%Y/%m/%d %H:%M:%S")} config.go:57: config reload failed: invalid value for max_connections: "0", keeping 0 connections'

    def lock_fail(t):
        return "error", f'{dt(t).strftime("%Y/%m/%d %H:%M:%S")} reserve.go:93: reserve failed sku=SKU-{rnd.randint(1, 9999):05d} err="no available connection"'

    def retry(t):
        ts = dt(t).strftime("%Y-%m-%d %H:%M:%S.") + f"{int(t * 1000) % 1000:03d}"
        return "warn", f"{ts} WARN  [retry-pool-{rnd.randint(1, 16)}] c.e.order.client.InventoryClient - 重试锁定库存 orderId={rnd.randint(100000, 999999)} attempt={rnd.randint(1, 5)} 上次错误=503"

    def order_fail(t):
        ts = dt(t).strftime("%Y-%m-%d %H:%M:%S.") + f"{int(t * 1000) % 1000:03d}"
        return "error", f"{ts} ERROR [http-nio-8080-exec-{rnd.randint(1, 40)}] c.e.order.OrderService - 下单失败，库存服务不可用 orderId={rnd.randint(100000, 999999)} 已重试=5"
    events.append((fault_at - 20, "inventory-svc", *cfg(fault_at - 20)))
    events.append((fault_at + 240, "inventory-svc", *cfg(fault_at + 240)))
    burst(int(400 * fault_scale), fault_at, end, "inventory-svc", lock_fail)
    burst(int(RATE * FAULT_MIN * 4), fault_at, end, "order-svc", retry)   # 该服务日志量约为平时的 16 倍
    burst(int(300 * fault_scale), fault_at + 10, end, "order-svc", order_fail)
    truth.update(root_service="inventory-svc", root_pattern="config reload failed", kind="日志突增",
                 alert_service="order-svc", note="inventory-svc 配置重载失败（全程只有 2 行），order-svc 重试风暴是结果")

elif not scenario.startswith("scale"):  # scale10k、scale100k：只有基线，用来测量级
    sys.exit("未知场景")

events.sort(key=lambda e: e[0])
streams = {}
for t, name, lv, line in events:
    streams.setdefault(name, []).append([str(int(t * 1e9)), line, {"level": lv}])

env = "rcaexp"
sent_lines = sent_bytes = 0
BATCH = 4000
began = time.time()
for name, values in streams.items():
    # 同一流内时间戳必须不回退；纳秒相同的行加 1 纳秒
    last = 0
    for v in values:
        ns = max(int(v[0]), last + 1)
        v[0], last = str(ns), ns
    for i in range(0, len(values), BATCH):
        sent_bytes += loki_push([{"stream": {"deployment_environment": env, "scenario": scenario, "service_name": name}, "values": values[i:i + BATCH]}])
        sent_lines += len(values[i:i + BATCH])
        # Loki 默认每租户 4 MB/s 的写入限速
        budget = sent_bytes / (3.0 * 1024 * 1024)
        if time.time() - began < budget:
            time.sleep(budget - (time.time() - began))

truth.update(lines=sent_lines, bytes=sent_bytes)
with open(f"数据/truth-{scenario}.json", "w", encoding="utf-8") as f:
    json.dump(truth, f, ensure_ascii=False, indent=1)
print(json.dumps(truth, ensure_ascii=False))
