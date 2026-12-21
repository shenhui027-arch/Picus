package logeval

import (
	"fmt"
	"math"
	"strings"
	"time"
)

func (g *scenarioWriter) rare(services []string) {
	levels := []string{"warn", "error", "warn", "error", "info", "error"}
	for k, level := range levels {
		service := services[k%len(services)]
		count := g.n(2, 8)
		for i := 0; i < count; i++ {
			t := g.at(g.s.Start, g.s.End)
			var text string
			if g.s.Name == "s6" {
				switch k {
				case 0:
					text = fmt.Sprintf("证书将在 %d 天后过期，域名：api.example.com", g.n(1, 30))
				case 1:
					text = "证书续期失败，域名：api.example.com，原因：签发频率受限"
				case 2:
					text = fmt.Sprintf("磁盘使用率超过85%%，挂载点：/data，剩余：%dGB", g.n(1, 30))
				case 3:
					text = "磁盘写入失败，挂载点：/data，原因：空间不足"
				case 4:
					text = fmt.Sprintf("配置已重新加载，版本：%d，变更项：%d", g.n(1, 99), g.n(1, 20))
				case 5:
					text = "配置重新加载被拒绝，原因：limits 段校验和不一致"
				}
			} else {
				switch k {
				case 0:
					text = fmt.Sprintf("cert for api.example.com expires in %d days", g.n(1, 30))
				case 1:
					text = "cert for api.example.com renewal failed: acme rate limited"
				case 2:
					text = fmt.Sprintf("disk usage above 85%% on /data free=%dGB", g.n(1, 30))
				case 3:
					text = "disk write failed on /data: no space left on device"
				case 4:
					text = fmt.Sprintf("config reloaded version=%d changed=%d keys", g.n(1, 99), g.n(1, 20))
				case 5:
					text = "config reload rejected: checksum mismatch for section limits"
				}
			}
			lv := level
			if g.s.Name == "s7" || g.s.Name == "s13" || g.s.Name == "s14" {
				lv = ""
			}
			switch g.s.Name {
			case "s11", "s12", "s15", "s18":
				text = stamp(t) + " " + strings.ToUpper(level) + " " + text
			case "s13":
				// Keep distractors in the access format without inventing severity labels.
				text = fmt.Sprintf("%s - - [%s] \"GET /static/health.js HTTP/1.1\" 200 %d \"-\" \"%s\" rt=0.001", g.ip(), accessStamp(t), g.n(120, 9000), text)
			case "s14":
				text = g.serilog(t, level, text, text, 0)
			case "s17":
				lv = "info"
				text = stamp(t) + " " + text
			}
			g.add(t, service, fmt.Sprintf("rare-%d", k+1), lv, text)
		}
	}
}

const payStack = "\n\tat com.example.order.client.PayClient.charge(PayClient.java:88)" +
	"\n\tat com.example.order.service.OrderService.create(OrderService.java:142)" +
	"\n\tat com.example.order.web.OrderController.create(OrderController.java:57)" +
	"\n\tat java.base/jdk.internal.reflect.DirectMethodHandleAccessor.invoke(DirectMethodHandleAccessor.java:103)" +
	"\n\tat org.springframework.web.servlet.FrameworkServlet.service(FrameworkServlet.java:885)" +
	"\n\tat org.apache.tomcat.util.threads.TaskThread$WrappingRunnable.run(TaskThread.java:63)"

func (g *scenarioWriter) pythonScenario() []string {
	services := []string{"gateway", "order-svc", "user-svc", "pay-svc", "inventory-svc"}
	for i := 0; i < 2000*int(g.s.End.Sub(g.s.Start)/time.Minute); i++ {
		t := g.at(g.s.Start, g.s.End)
		x := g.r.IntN(100)
		switch {
		case x < 35:
			g.gateway(t)
		case x < 60:
			g.order(t)
		case x < 78:
			g.user(t)
		case x < 90:
			g.pay(t, "pay-svc")
		default:
			g.inventory(t)
		}
	}
	f, e := g.s.FaultAt, g.s.End
	if !g.s.ResolvedAt.IsZero() {
		e = g.s.ResolvedAt
	}
	switch g.s.Name {
	case "s2":
		g.meta("延迟升高", "pay-svc 调用银行网关变慢，order-svc 与 gateway 超时是下游表现", "gateway", "pay-svc", "bank-gw response slow", "bank-slow")
		g.burst(300, f, e, "pay-svc", "bank-slow", "warn", func(t time.Time) string {
			return fmt.Sprintf("ts=%s level=warn caller=bankgw.go:204 msg=\"bank-gw response slow\" channel=unionpay cost_ms=%d threshold_ms=2000 trace_id=%s", stamp(t), g.n(2800, 9000), g.hex(32))
		})
		g.burst(450, f.Add(20*time.Second), e, "order-svc", "pay-timeout", "error", func(t time.Time) string {
			return fmt.Sprintf("%s ERROR [http-nio-8080-exec-%d] c.e.order.client.PayClient - 调用 pay-svc 失败 orderId=%d: java.net.SocketTimeoutException: Read timed out%s", javaStamp(t), g.n(1, 40), g.n(100000, 999999), payStack)
		})
		g.burst(600, f.Add(25*time.Second), e, "gateway", "upstream-timeout", "error", func(t time.Time) string {
			return fmt.Sprintf("%s [error] 31#31: *%d upstream timed out (110: Connection timed out) while reading response header from upstream, client: %s, server: api.example.com, request: \"POST /api/pay HTTP/1.1\", upstream: \"http://%s:8080/api/pay\"", goStamp(t), g.n(10000, 99999), g.ip(), g.ip())
		})
	case "s3", "s16":
		g.meta("依赖故障", "user-svc 连接 Redis 异常，故障波及 order-svc 与 gateway", "gateway", "user-svc", "connection refused", "redis-down")
		minutes := int(e.Sub(f) / time.Minute)
		if g.s.Name == "s16" {
			g.s.Kind, g.s.Note = "延迟调查", "依赖故障已经恢复，调查时间比日志结束晚两个多小时"
		}
		g.burst(80*minutes, f, e, "user-svc", "redis-down", "error", func(t time.Time) string {
			return jsonText(map[string]any{"ts": stamp(t), "level": "error", "logger": "user.cache", "msg": "redis command failed", "error": "dial tcp 10.0.3.7:6379: connect: connection refused", "cmd": g.pick("GET", "SETEX"), "uid": g.n(1, 50000), "trace_id": g.hex(32)})
		})
		g.burst(50*minutes, f.Add(5*time.Second), e, "order-svc", "user-unavailable", "error", func(t time.Time) string {
			return fmt.Sprintf("%s ERROR [http-nio-8080-exec-%d] c.e.order.client.UserClient - 调用 user-svc 失败 userId=%d status=503 body=service unavailable", javaStamp(t), g.n(1, 40), g.n(1, 50000))
		})
		g.burst(120*minutes, f.Add(5*time.Second), e, "gateway", "profile-502", "error", func(t time.Time) string {
			return fmt.Sprintf("%s - - [%s] \"GET /api/users/%d/profile HTTP/1.1\" 502 166 \"-\" \"okhttp/4.9.3\" rt=0.012 uct=0.001 urt=0.011 upstream=%s:8080", g.ip(), accessStamp(t), g.n(1, 50000), g.ip())
		})
	case "s4":
		g.meta("日志突增", "inventory-svc 配置重载失败（全程只有 2 行），order-svc 重试风暴是结果", "order-svc", "inventory-svc", "config reload failed", "config-failed")
		g.s.StormTruth = "order-svc/inventory-retry"
		for _, t := range []time.Time{f.Add(-20 * time.Second), f.Add(240 * time.Second)} {
			g.add(t, "inventory-svc", "config-failed", "error", goStamp(t)+" config.go:57: config reload failed: invalid value for max_connections: \"0\", keeping 0 connections")
		}
		g.burst(4000, f, e, "inventory-svc", "reserve-failed", "error", func(t time.Time) string {
			return fmt.Sprintf("%s reserve.go:93: reserve failed sku=SKU-%05d err=\"no available connection\"", goStamp(t), g.n(1, 9999))
		})
		g.burst(80000, f, e, "order-svc", "inventory-retry", "warn", func(t time.Time) string {
			return fmt.Sprintf("%s WARN  [retry-pool-%d] c.e.order.client.InventoryClient - 重试锁定库存 orderId=%d attempt=%d 上次错误=503", javaStamp(t), g.n(1, 16), g.n(100000, 999999), g.n(1, 5))
		})
		g.burst(3000, f.Add(10*time.Second), e, "order-svc", "inventory-unavailable", "error", func(t time.Time) string {
			return fmt.Sprintf("%s ERROR [http-nio-8080-exec-%d] c.e.order.OrderService - 下单失败，库存服务不可用 orderId=%d 已重试=5", javaStamp(t), g.n(1, 40), g.n(100000, 999999))
		})
	}
	return services
}

func (g *scenarioWriter) gateway(t time.Time) {
	paths := []string{fmt.Sprintf("/api/orders/%d", g.n(100000, 999999)), "/api/orders", "/api/pay", fmt.Sprintf("/api/users/%d/profile", g.n(1, 50000)), "/api/cart", fmt.Sprintf("/api/items/%d", g.n(1, 9999))}
	path := paths[g.r.IntN(len(paths))]
	x, status := g.r.IntN(100), 200
	switch {
	case x >= 99:
		status = 499
	case x >= 97:
		status = 404
	case x >= 94:
		status = 304
	case x >= 90:
		status = 201
	}
	rt := math.Exp(-3.3 + 0.5*g.r.NormFloat64())
	g.add(t, "gateway", "access", "info", fmt.Sprintf("%s - - [%s] \"%s %s HTTP/1.1\" %d %d \"-\" \"okhttp/4.9.3\" rt=%.3f uct=0.001 urt=%.3f upstream=%s:8080", g.ip(), accessStamp(t), g.pick("GET", "GET", "POST"), path, status, g.n(120, 9000), rt, rt*0.95, g.ip()))
}

func (g *scenarioWriter) order(t time.Time) {
	ts, th := javaStamp(t), fmt.Sprintf("http-nio-8080-exec-%d", g.n(1, 40))
	r := g.r.Float64()
	switch {
	case r < 0.55:
		g.add(t, "order-svc", "created", "info", fmt.Sprintf("%s INFO  [%s] c.e.order.OrderService - 订单创建成功 orderId=%d userId=%d amount=%.2f 耗时=%dms", ts, th, g.n(100000, 999999), g.n(1, 50000), 9+g.r.Float64()*990, g.n(18, 90)))
	case r < 0.85:
		g.add(t, "order-svc", "query", "info", fmt.Sprintf("%s INFO  [%s] c.e.order.OrderQuery - 查询订单 orderId=%d 命中缓存=%s 耗时=%dms", ts, th, g.n(100000, 999999), g.pick("true", "false"), g.n(1, 20)))
	case r < 0.97:
		g.add(t, "order-svc", "evict", "debug", fmt.Sprintf("%s DEBUG [%s] c.e.order.cache.LocalCache - evict key=order:%d size=%d", ts, th, g.n(100000, 999999), g.n(8000, 9999)))
	case r < 0.995:
		g.add(t, "order-svc", "insufficient-stock", "warn", fmt.Sprintf("%s WARN  [%s] c.e.order.OrderService - 库存不足，下单被拒绝 sku=SKU-%05d userId=%d", ts, th, g.n(1, 9999), g.n(1, 50000)))
	default:
		g.add(t, "order-svc", "deadlock", "error", fmt.Sprintf("%s ERROR [%s] c.e.order.dao.OrderDao - Deadlock found when trying to get lock; try restarting transaction orderId=%d", ts, th, g.n(100000, 999999)))
	}
}

func (g *scenarioWriter) user(t time.Time) {
	r := g.r.Float64()
	b := map[string]any{"ts": stamp(t), "trace_id": g.hex(32)}
	level, short := "info", "profile"
	switch {
	case r < 0.7:
		b["logger"], b["msg"], b["uid"], b["cost_ms"], b["cache"] = "user.handler", "get profile", g.n(1, 50000), g.n(1, 15), "hit"
	case r < 0.93:
		short = "verified"
		b["logger"], b["msg"], b["uid"], b["cost_ms"] = "user.auth", "token verified", g.n(1, 50000), g.n(1, 5)
	case r < 0.99:
		level, short = "debug", "refresh"
		b["logger"], b["msg"], b["keys"], b["cost_ms"] = "user.cache", "cache refresh", g.n(10, 300), g.n(2, 40)
	default:
		level, short = "warn", "not-found"
		b["logger"], b["msg"], b["uid"] = "user.handler", "user not found", g.n(50001, 99999)
	}
	b["level"] = level
	g.add(t, "user-svc", short, level, jsonText(b))
}

func (g *scenarioWriter) pay(t time.Time, service string) {
	ts, r := stamp(t), g.r.Float64()
	switch {
	case r < 0.8:
		g.add(t, service, "charge", "info", fmt.Sprintf("ts=%s level=info caller=charge.go:132 msg=\"charge ok\" order=%d channel=%s cost_ms=%d trace_id=%s", ts, g.n(100000, 999999), g.pick("alipay", "wechat", "unionpay"), g.n(60, 220), g.hex(32)))
	case r < 0.97:
		g.add(t, service, "callback", "info", fmt.Sprintf("ts=%s level=info caller=notify.go:61 msg=\"callback delivered\" order=%d attempts=1 trace_id=%s", ts, g.n(100000, 999999), g.hex(32)))
	case r < 0.995:
		g.add(t, service, "declined", "warn", fmt.Sprintf("ts=%s level=warn caller=charge.go:140 msg=\"charge declined\" order=%d reason=insufficient_funds trace_id=%s", ts, g.n(100000, 999999), g.hex(32)))
	default:
		g.add(t, service, "callback-failed", "error", fmt.Sprintf("ts=%s level=error caller=notify.go:77 msg=\"callback failed\" order=%d err=\"merchant endpoint returned 500\" attempts=%d trace_id=%s", ts, g.n(100000, 999999), g.n(1, 3), g.hex(32)))
	}
}

func (g *scenarioWriter) inventory(t time.Time) {
	r, ts := g.r.Float64(), goStamp(t)
	switch {
	case r < 0.6:
		g.add(t, "inventory-svc", "reserved", "info", fmt.Sprintf("%s reserve.go:88: reserved sku=SKU-%05d qty=%d warehouse=wh-%d", ts, g.n(1, 9999), g.n(1, 5), g.n(1, 6)))
	case r < 0.9:
		g.add(t, "inventory-svc", "released", "info", fmt.Sprintf("%s release.go:41: released sku=SKU-%05d qty=%d reason=timeout", ts, g.n(1, 9999), g.n(1, 5)))
	default:
		g.add(t, "inventory-svc", "heartbeat", "info", fmt.Sprintf("%s health.go:19: heartbeat ok seq=%d goroutines=%d", ts, t.Unix(), g.n(40, 90)))
	}
}

func (g *scenarioWriter) errorRate() []string {
	g.s.Start, g.s.FaultAt = g.s.End.Add(-40*time.Minute), g.s.End.Add(-3*time.Minute)
	g.meta("错误率升高", "order-api 连接池周期性耗尽，前三轮故障不应进入健康基线", "checkout-web", "order-api", "连接池已满", "pool-full")
	services := []string{"checkout-web", "order-api", "cart-api", "payment-api", "inventory-api", "report-job", "erp-sync"}
	for i := 0; i < 1250*40; i++ {
		t := g.at(g.s.Start, g.s.End)
		svc := services[g.r.IntN(5)]
		if svc == "payment-api" && g.r.Float64() < 0.01 {
			g.add(t, svc, "gateway-timeout", "error", "支付网关超时，渠道 alipay 无响应")
			g.add(t, "order-api", "payment-failed", "warn", "支付失败，订单未创建")
			continue
		}
		path, method := "/checkout", g.pick("GET", "POST")
		switch svc {
		case "order-api":
			path = "/api/orders"
			if method == "GET" {
				path = fmt.Sprintf("/api/orders/%d", g.n(10000, 99999))
			}
		case "cart-api":
			path, method = "/api/cart", "GET"
		case "payment-api":
			path, method = "/api/pay", "POST"
		case "inventory-api":
			path = fmt.Sprintf("/api/items/%d", g.n(1, 9999))
		}
		level, status := "info", 200
		if g.r.Float64() < 0.015 {
			level, status = "warn", 404
		}
		g.add(t, svc, "request", level, fmt.Sprintf("%s %s %d %dms", method, path, status, g.n(3, 160)))
	}
	g.burst(1000, g.s.Start, g.s.End, "report-job", "report-done", "info", func(time.Time) string { return "日报生成完成，耗时 8421ms" })
	g.burst(100, g.s.Start, g.s.End, "report-job", "report-slow", "warn", func(time.Time) string { return "日报生成耗时 12.3 秒，超过 10 秒阈值" })
	g.burst(850, g.s.Start, g.s.End, "erp-sync", "sync-done", "info", func(time.Time) string { return "ERP 同步完成，处理 233 条记录" })
	g.burst(120, g.s.Start, g.s.End, "erp-sync", "sync-slow", "warn", func(time.Time) string { return "ERP 接口响应缓慢，耗时 5.3 秒，稍后重试" })
	for _, minutesBack := range []int{30, 20, 10, 0} {
		from := g.s.FaultAt.Add(-time.Duration(minutesBack) * time.Minute)
		to := from.Add(3 * time.Minute)
		if minutesBack != 0 {
			g.s.Busy = append(g.s.Busy, [2]time.Time{from, to})
		}
		g.burst(180, from, to, "order-api", "pool-full", "error", func(time.Time) string { return "连接池已满，等待 2.3 秒后超时" })
		g.burst(108, from, to, "order-api", "create-timeout", "error", func(time.Time) string { return "创建订单失败: 获取数据库连接超时" })
		g.burst(72, from, to, "order-api", "query-timeout", "error", func(time.Time) string { return "查询订单失败: 获取数据库连接超时" })
		g.burst(270, from, to, "checkout-web", "upstream-500", "error", func(time.Time) string { return "上游 order-api 返回 500: 数据库连接池耗尽" })
		g.burst(180, from, to, "order-api", "request", "error", func(time.Time) string {
			return fmt.Sprintf("GET /api/orders/%d 500 %dms", g.n(10000, 99999), g.n(2000, 5000))
		})
		g.burst(270, from, to, "checkout-web", "request", "error", func(time.Time) string {
			return fmt.Sprintf("%s /checkout 502 %dms", g.pick("GET", "POST"), g.n(2000, 5000))
		})
	}
	return services
}
