package logeval

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strings"
	"time"
)

type scenarioWriter struct {
	s        Scenario
	r        *rand.Rand
	previous map[string]int64
}

var logZone = time.FixedZone("UTC+8", 8*60*60)

func build(name string, end time.Time) Scenario {
	seedName := name
	if name == "s18" {
		// Identical surrounding logs isolate whether a one-off cause reaches the model.
		seedName = "s15"
	}
	seed := sha256.Sum256([]byte(seedName))
	g := scenarioWriter{
		s: Scenario{Name: name, Start: end.Add(-30 * time.Minute), FaultAt: end.Add(-10 * time.Minute), End: end},
		r: rand.New(rand.NewPCG(binary.LittleEndian.Uint64(seed[:8]), binary.LittleEndian.Uint64(seed[8:16]))),
	}
	var services []string
	switch name {
	case "s1":
		services = g.errorRate()
	case "s2", "s3", "s4":
		services = g.pythonScenario()
	case "s5":
		services = g.stacks()
	case "s6":
		services = g.chinese()
	case "s7":
		services = g.noLevels()
	case "s8":
		services = g.longSQL()
	case "s9":
		services = g.firstVariable()
	case "s10":
		services = g.noise()
	case "s11":
		services = g.sharedPhrase()
	case "s12":
		services = g.longTailInfo()
	case "s13":
		services = g.accessOnly()
	case "s14":
		services = g.structuredJSON()
	case "s15":
		services = g.noisyRoot(false)
	case "s16":
		g.s.Start, g.s.FaultAt = end.Add(-210*time.Minute), end.Add(-3*time.Hour)
		g.s.End, g.s.Now = end.Add(-160*time.Minute), end
		g.s.ResolvedAt = g.s.FaultAt.Add(15 * time.Minute)
		services = g.pythonScenario()
		// Pin the historical span while leaving healthy traffic after recovery.
		g.gateway(g.s.Start)
		g.inventory(g.s.End)
	case "s17":
		services = g.exitCode()
	case "s18":
		services = g.noisyRoot(true)
	case "s19":
		services = g.quietChange()
	case "s20":
		services = g.roleChange()
	default:
		panic("logeval: unknown scenario " + name)
	}
	// s12 includes shared rare lines in its exact total rather than adding to its budget.
	if name != "s12" {
		g.rare(services)
	}
	// Stable ties preserve physical stack order; s9 deliberately exercises equal timestamps.
	sort.SliceStable(g.s.Lines, func(i, j int) bool { return g.s.Lines[i].NS < g.s.Lines[j].NS })
	last := make(map[string]int64)
	for i := range g.s.Lines {
		line := &g.s.Lines[i]
		if ns, ok := last[line.Service]; ok && line.NS <= ns && name != "s9" {
			line.NS = ns + 1
		}
		last[line.Service] = line.NS
	}
	sort.SliceStable(g.s.Lines, func(i, j int) bool { return g.s.Lines[i].NS < g.s.Lines[j].NS })
	if name == "s16" {
		g.s.End = time.Unix(0, g.s.Lines[len(g.s.Lines)-1].NS).In(end.Location())
	}
	return g.s
}

func (g *scenarioWriter) n(lo, hi int) int { return lo + g.r.IntN(hi-lo+1) }

func (g *scenarioWriter) pick(values ...string) string { return values[g.r.IntN(len(values))] }

func (g *scenarioWriter) host() string {
	return g.pick("web-alpha", "web-bravo", "web-charlie", "web-delta", "web-echo", "web-foxtrot", "web-golf", "web-hotel", "web-india", "web-juliet", "web-kilo", "web-lima")
}

func (g *scenarioWriter) tenant() string {
	return g.pick("acme", "globex", "initech", "umbrella", "hooli", "soylent", "stark", "wayne", "wonka", "oscorp", "aperture", "massive")
}

func (g *scenarioWriter) at(from, to time.Time) time.Time {
	return from.Add(time.Duration(g.r.Int64N(int64(to.Sub(from)))))
}

func (g *scenarioWriter) add(t time.Time, service, short, level, text string) {
	// Only baseline kinds gain word variables, leaving root evidence and Truth identities intact.
	switch g.s.Name + ":" + service + "/" + short {
	case "s2:pay-svc/charge", "s3:pay-svc/charge", "s16:pay-svc/charge", "s5:cart-svc/cart-loaded", "s8:report-svc/report-done", "s9:item-svc/loaded":
		text += " tenant=" + g.tenant()
	case "s2:inventory-svc/reserved", "s3:inventory-svc/reserved", "s16:inventory-svc/reserved", "s5:db-proxy/pool-status", "s8:db-audit/statement-ok", "s9:auth-svc/verified":
		text += " host=" + g.host()
	}
	ns := t.UnixNano()
	if g.s.Name == "s9" && level == "info" {
		if g.previous == nil {
			g.previous = make(map[string]int64)
		}
		if previous, ok := g.previous[service]; ok && g.r.IntN(100) == 0 {
			// Baseline pairs share a stream timestamp without duplicating their messages.
			ns = previous
		}
		g.previous[service] = ns
	}
	g.s.Lines = append(g.s.Lines, Line{NS: ns, Service: service, Level: level, Text: text, Truth: service + "/" + short})
}

func (g *scenarioWriter) burst(count int, from, to time.Time, service, short, level string, text func(time.Time) string) {
	for i := 0; i < count; i++ {
		t := g.at(from, to)
		g.add(t, service, short, level, text(t))
	}
}

func (g *scenarioWriter) meta(kind, note, alert, root, pattern, short string) {
	g.s.Kind, g.s.Note = kind, note
	g.s.AlertService, g.s.RootService, g.s.RootPattern = alert, root, pattern
	g.s.RootTruth = root + "/" + short
}

func stamp(t time.Time) string {
	return t.In(logZone).Format("2006-01-02T15:04:05.000-07:00")
}

func javaStamp(t time.Time) string {
	return t.In(logZone).Format("2006-01-02 15:04:05.000")
}

func goStamp(t time.Time) string {
	return t.In(logZone).Format("2006/01/02 15:04:05")
}

func accessStamp(t time.Time) string {
	return t.In(logZone).Format("02/Jan/2006:15:04:05 -0700")
}

func (g *scenarioWriter) ip() string {
	return fmt.Sprintf("10.%d.%d.%d", g.n(0, 9), g.n(0, 255), g.n(1, 254))
}

func (g *scenarioWriter) hex(n int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = digits[g.r.IntN(len(digits))]
	}
	return string(b)
}

func jsonText(fields map[string]any) string {
	// encoding/json sorts string keys, so JSON field order cannot depend on map iteration.
	b, _ := json.Marshal(fields)
	return string(b)
}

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
		g.meta("依赖故障", "user-svc 连不上 redis，order-svc 与 gateway 的错误是扩散", "gateway", "user-svc", "connection refused", "redis-down")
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

func (g *scenarioWriter) stacks() []string {
	services := []string{"order-svc", "cart-svc", "db-proxy"}
	g.meta("多行堆栈", "连接池异常被采集器拆成物理行，db-proxy 的健康检查失败先于业务报错", "order-svc", "db-proxy", "marked down", "backend-down")
	for i := 0; i < 1200*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		switch g.r.IntN(3) {
		case 0:
			g.add(t, "order-svc", "created", "info", fmt.Sprintf("%s INFO  [http-nio-8080-exec-%d] c.e.order.OrderService - 订单创建成功 orderId=%d 耗时=%dms", javaStamp(t), g.n(1, 40), g.n(100000, 999999), g.n(10, 90)))
		case 1:
			g.add(t, "cart-svc", "cart-loaded", "info", fmt.Sprintf("%s INFO  [http-nio-8080-exec-%d] c.e.cart.CartService - 购物车加载完成 userId=%d items=%d", javaStamp(t), g.n(1, 40), g.n(1, 50000), g.n(0, 15)))
		case 2:
			g.add(t, "db-proxy", "pool-status", "info", fmt.Sprintf("%s INFO  [health-checker] c.e.proxy.BackendPool - backend mysql-0 healthy active=%d idle=%d", javaStamp(t), g.n(1, 30), g.n(1, 20)))
		}
	}
	frames := []struct{ class, method string }{
		{"OrderService", "create"}, {"OrderService", "validate"}, {"OrderService", "persist"},
		{"OrderController", "create"}, {"OrderController", "submit"}, {"OrderDao", "insert"},
		{"OrderDao", "getConnection"}, {"OrderRepository", "save"}, {"OrderRepository", "flush"},
		{"TransactionManager", "begin"}, {"TransactionManager", "execute"}, {"ConnectionPool", "borrow"},
		{"ConnectionPool", "await"}, {"DatabaseClient", "connect"}, {"DatabaseClient", "execute"},
		{"RequestHandler", "handle"}, {"RequestHandler", "dispatch"}, {"OrderFacade", "placeOrder"},
		{"OrderFacade", "checkout"}, {"StockClient", "reserve"}, {"PaymentClient", "charge"},
		{"RetryExecutor", "run"}, {"TraceInterceptor", "invoke"}, {"AuthFilter", "filter"}, {"WebDispatcher", "service"},
	}
	for i := 0; i < 40*10; i++ {
		// Reserve room for the physical tail so it remains inside the scenario window.
		t := g.at(g.s.FaultAt, g.s.End.Add(-25*time.Microsecond))
		g.add(t, "order-svc", "connection-stack", "error", fmt.Sprintf("%s ERROR [http-nio-8080-exec-%d] c.e.order.OrderService - 创建订单失败 orderId=%d", javaStamp(t), g.n(1, 40), g.n(100000, 999999)))
		tail := []string{"java.sql.SQLTransientConnectionException: HikariPool-1 - Connection is not available, request timed out after 30000ms."}
		n := g.n(8, 15)
		for j := 0; j < n; j++ {
			f := frames[g.r.IntN(len(frames))]
			tail = append(tail, fmt.Sprintf("\tat com.example.order.%s.%s(%s.java:%d)", f.class, f.method, f.class, g.n(20, 350)))
		}
		tail = append(tail, "Caused by: java.net.ConnectException: Connection refused (Connection refused)", fmt.Sprintf("\t... %d more", g.n(2, 18)))
		g.continueStack(t, "order-svc", "connection-stack", tail)
	}
	for i := 0; i < 10; i++ {
		t := g.at(g.s.Start, g.s.End.Add(-10*time.Microsecond))
		g.add(t, "cart-svc", "null-stack", "error", fmt.Sprintf("%s ERROR [http-nio-8080-exec-%d] c.e.cart.CartService - 购物车计算失败 userId=%d", javaStamp(t), g.n(1, 40), g.n(1, 50000)))
		g.continueStack(t, "cart-svc", "null-stack", []string{
			"java.lang.NullPointerException: Cannot invoke getPrice() because item is null",
			"\tat com.example.cart.CartService.total(CartService.java:91)",
			"\tat com.example.cart.CartController.get(CartController.java:47)",
			fmt.Sprintf("\t... %d more", g.n(2, 8)),
		})
	}
	for _, offset := range []time.Duration{-15 * time.Second, 2 * time.Second, 20 * time.Second} {
		t := g.s.FaultAt.Add(offset)
		g.add(t, "db-proxy", "backend-down", "error", javaStamp(t)+" ERROR [health-checker] c.e.proxy.BackendPool - backend mysql-0 marked down: 3 consecutive health check failures")
	}
	return services
}

func (g *scenarioWriter) continueStack(head time.Time, service, short string, tail []string) {
	for k, text := range tail {
		g.s.Lines = append(g.s.Lines, Line{NS: head.Add(time.Duration(k+1) * time.Microsecond).UnixNano(), Service: service, Text: text, Truth: service + "/" + short, Continued: true})
	}
}

func (g *scenarioWriter) product() string {
	return g.pick("茶杯", "耳机", "无线鼠标", "机械键盘", "蓝牙音箱", "便携充电器", "智能扫地机器", "护眼台灯", "书包", "保温水杯")
}

func (g *scenarioWriter) person() string {
	return g.pick("张伟", "李娜", "王芳", "刘洋", "陈晨", "欧阳雪", "张子涵", "李思远", "王小明", "赵一诺")
}

func (g *scenarioWriter) chinese() []string {
	services := []string{"trade-core", "stock-core", "sms-gateway"}
	g.meta("纯中文日志", "中文姓名和商品名作为变量，库存数据库主库切换导致交易失败", "trade-core", "stock-core", "主库切换中", "primary-switch")
	for i := 0; i < 1498*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		switch x := g.r.IntN(100); {
		case x < 38:
			g.add(t, "trade-core", "created", "info", fmt.Sprintf("订单创建成功，订单号：%s%06d，用户：%s，金额：%.2f元", t.In(logZone).Format("20060102"), g.n(1, 999999), g.person(), float64(g.n(100, 99999))/100))
		case x < 68:
			g.add(t, "stock-core", "deducted", "info", fmt.Sprintf("库存扣减完成，商品：%s，数量：%d，仓库：%s", g.product(), g.n(1, 8), g.pick("华东一号仓", "华南二号仓", "华北中心仓")))
		case x < 88:
			g.add(t, "sms-gateway", "sent", "info", fmt.Sprintf("短信已发送，手机尾号：%04d，模板：%s", g.n(0, 9999), g.pick("发货通知", "支付提醒", "登录验证")))
		case x < 95:
			g.add(t, "trade-core", "balance-low", "warn", "用户余额不足，支付被拒绝，用户："+g.person())
		default:
			g.add(t, "trade-core", "coupon-expired", "warn", fmt.Sprintf("优惠券已过期，无法使用，券码：ZK%s%02d", t.In(logZone).Format("200601"), g.n(1, 28)))
		}
	}
	g.burst(60, g.s.Start, g.s.End, "trade-core", "logistics-timeout", "error", func(time.Time) string { return "查询物流信息超时，已使用缓存结果" })
	g.burst(250, g.s.FaultAt, g.s.End, "stock-core", "primary-switch", "error", func(time.Time) string {
		return fmt.Sprintf("数据库主库切换中，写入被拒绝，已重试%d次", g.n(1, 5))
	})
	g.burst(800, g.s.FaultAt, g.s.End, "trade-core", "stock-failed", "error", func(time.Time) string {
		return fmt.Sprintf("扣减库存失败，库存服务返回异常，订单号：%d，商品：%s", g.n(100000, 999999), g.product())
	})
	g.burst(300, g.s.FaultAt, g.s.End, "sms-gateway", "sms-delayed", "warn", func(time.Time) string {
		return fmt.Sprintf("短信发送延迟超过阈值，当前排队：%d条", g.n(100, 9000))
	})
	return services
}

func (g *scenarioWriter) noLevels() []string {
	services := []string{"events-worker", "mq-proxy", "thumb-svc"}
	g.meta("无级别日志", "没有任何级别标签，少量代理断连日志先于发布重试出现", "events-worker", "mq-proxy", "connect to broker", "broker-eof")
	for i := 0; i < 1200*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		switch g.r.IntN(5) {
		case 0:
			g.add(t, "events-worker", "job-done", "", fmt.Sprintf("%s job %d finished in %dms", stamp(t), g.n(1, 99999), g.n(5, 180)))
		case 1:
			g.add(t, "mq-proxy", "consumed", "", fmt.Sprintf("%s consumed offset %d partition %d lag %d", stamp(t), g.n(100000, 999999), g.n(0, 7), g.n(0, 30)))
		case 2:
			g.add(t, "thumb-svc", "resized", "", fmt.Sprintf("%s resized image %d to %s in %dms", stamp(t), g.n(1, 99999), g.pick("320x240", "640x480", "128x128"), g.n(5, 80)))
		case 3:
			g.add(t, "mq-proxy", "heartbeat", "", fmt.Sprintf("%s heartbeat seq %d", stamp(t), g.n(10000, 999999)))
		case 4:
			g.add(t, "thumb-svc", "source-missing", "", fmt.Sprintf("%s thumbnail source missing for image %d, skipped", stamp(t), g.n(1, 99999)))
		}
	}
	for _, offset := range []time.Duration{-10 * time.Second, 0, 15 * time.Second, 45 * time.Second} {
		t := g.s.FaultAt.Add(offset)
		g.add(t, "mq-proxy", "broker-eof", "", stamp(t)+" kafka: connect to broker kafka-2:9092 failed: EOF")
	}
	g.burst(2000, g.s.FaultAt, g.s.End, "events-worker", "publish-failed", "", func(t time.Time) string {
		return fmt.Sprintf("%s publish order-event failed: no brokers available, retry %d", stamp(t), g.n(1, 100))
	})
	g.burst(200, g.s.FaultAt, g.s.End, "thumb-svc", "queue-full", "", func(t time.Time) string {
		return fmt.Sprintf("%s queue depth %d exceeds limit 1000, dropping low priority jobs", stamp(t), g.n(1001, 9999))
	})
	return services
}

func (g *scenarioWriter) numbers(lo, hi, count int) string {
	parts := make([]string, count)
	for i := range parts {
		parts[i] = fmt.Sprint(g.n(lo, hi))
	}
	return strings.Join(parts, ", ")
}

func (g *scenarioWriter) sql(t time.Time) string {
	columns := []string{"o.id", "o.user_id", "o.amount", "o.status", "o.created_at", "u.name", "u.email", "o.sku", "o.qty", "o.currency", "o.updated_at", "o.warehouse_id"}
	perm := g.r.Perm(len(columns))
	selected := make([]string, g.n(3, 12))
	for i := range selected {
		selected[i] = columns[perm[i]]
	}
	var b strings.Builder
	b.WriteString("SELECT " + strings.Join(selected, ", ") + " FROM orders o")
	joins := []string{" JOIN users u ON u.id = o.user_id", " LEFT JOIN inventory i ON i.order_id = o.id", " LEFT JOIN payments p ON p.order_id = o.id"}
	for _, join := range joins[:g.n(1, 3)] {
		b.WriteString(join)
	}
	date := t.Add(-time.Duration(g.n(1, 30)) * 24 * time.Hour).In(logZone).Format("2006-01-02")
	conditions := []string{fmt.Sprintf("o.id IN (%s)", g.numbers(1, 999999, g.n(2, 9))), "o.created_at >= '" + date + "'", fmt.Sprintf("o.amount > %d", g.n(10, 500)), "o.status = 'paid'"}
	// A single predicate can carry both the date and the variable-length IN expression.
	if n := g.n(1, 4); n == 1 {
		b.WriteString(fmt.Sprintf(" WHERE CASE WHEN o.created_at >= '%s' THEN o.id ELSE NULL END IN (%s)", date, g.numbers(1, 999999, g.n(2, 9))))
	} else {
		b.WriteString(" WHERE " + strings.Join(conditions[:n], " AND "))
	}
	if g.r.IntN(2) == 0 {
		b.WriteString(" ORDER BY " + g.pick("o.created_at DESC", "o.amount DESC", "o.id ASC"))
	}
	if g.r.IntN(2) == 0 {
		b.WriteString(fmt.Sprintf(" LIMIT %d", g.n(10, 500)))
	}
	return b.String()
}

func (g *scenarioWriter) longSQL() []string {
	services := []string{"report-svc", "api-gw", "db-audit"}
	g.meta("变长 SQL", "慢查询始终存在，故障根因为库存更新锁等待超时", "api-gw", "report-svc", "Lock wait timeout", "lock-timeout")
	for i := 0; i < 985*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		switch g.r.IntN(3) {
		case 0:
			g.add(t, "report-svc", "report-done", "info", fmt.Sprintf("report generated id=%d rows=%d ms=%d", g.n(1, 99999), g.n(10, 9000), g.n(30, 900)))
		case 1:
			g.add(t, "db-audit", "statement-ok", "info", fmt.Sprintf("statement ok user=report rows=%d ms=%d", g.n(1, 9000), g.n(1, 300)))
		case 2:
			g.add(t, "api-gw", "access", "info", fmt.Sprintf("%s - - [%s] \"GET /reports/daily HTTP/1.1\" 200 %d \"-\" \"Mozilla/5.0\" rt=%.3f", g.ip(), accessStamp(t), g.n(120, 9000), float64(g.n(10, 900))/1000))
		}
	}
	g.burst(450, g.s.Start, g.s.End, "report-svc", "slow-query", "warn", func(t time.Time) string {
		return fmt.Sprintf("slow query (%dms): %s", g.n(500, 9000), g.sql(t))
	})
	g.burst(40, g.s.FaultAt, g.s.End, "report-svc", "lock-timeout", "error", func(time.Time) string {
		return fmt.Sprintf("Lock wait timeout exceeded; try restarting transaction: UPDATE inventory SET qty = qty - %d WHERE sku = 'SKU-%d' AND warehouse_id IN (%s)", g.n(1, 9), g.n(1, 99999), g.numbers(1, 30, g.n(1, 6)))
	})
	g.burst(300, g.s.FaultAt, g.s.End, "api-gw", "report-timeout", "error", func(time.Time) string {
		return "upstream report-svc timed out after 30000ms path=/reports/daily request_id=" + g.hex(32)
	})
	return services
}

func (g *scenarioWriter) firstVariable() []string {
	services := []string{"edge-gw", "item-svc", "auth-svc"}
	g.meta("首词为变量", "请求标识位于行首，签名密钥过期导致未授权请求扩散", "edge-gw", "auth-svc", "signing key expired", "key-expired")
	for i := 0; i < 1500*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		switch g.r.IntN(3) {
		case 0:
			level, status := "info", 200
			if g.r.Float64() < 0.02 {
				level, status = "warn", 404
			}
			g.add(t, "edge-gw", "access", level, fmt.Sprintf("req-%s GET /v1/items %d %dms", g.hex(10), status, g.n(2, 50)))
		case 1:
			id := g.hex(8)
			switch g.r.IntN(3) {
			case 0:
				g.add(t, "item-svc", "cache-miss", "info", fmt.Sprintf("[%s] cache miss key=item:%d", id, g.n(1, 99999)))
			case 1:
				g.add(t, "item-svc", "cache-hit", "info", fmt.Sprintf("[%s] cache hit key=item:%d", id, g.n(1, 99999)))
			case 2:
				g.add(t, "item-svc", "loaded", "info", fmt.Sprintf("[%s] loaded item %d from db in %dms", id, g.n(1, 99999), g.n(1, 60)))
			}
		case 2:
			g.add(t, "auth-svc", "verified", "info", fmt.Sprintf("%s token verified sub=u%d ttl=%ds", g.hex(8), g.n(1, 99999), g.n(60, 7200)))
		}
	}
	g.burst(60, g.s.FaultAt, g.s.End, "auth-svc", "key-expired", "error", func(time.Time) string {
		return g.hex(8) + " jwt verify failed: signing key expired kid=k17"
	})
	g.burst(2000, g.s.FaultAt, g.s.End, "edge-gw", "access", "warn", func(time.Time) string {
		return "req-" + g.hex(10) + " GET /v1/items 401 3ms"
	})
	g.burst(400, g.s.FaultAt, g.s.End, "item-svc", "unauthenticated", "error", func(time.Time) string {
		return "[" + g.hex(8) + "] rejected unauthenticated call from edge-gw"
	})
	return services
}

func (g *scenarioWriter) words(count int) string {
	words := make([]string, count)
	for i := range words {
		b := make([]byte, g.n(3, 9))
		for j := range b {
			b[j] = byte('a' + g.r.IntN(26))
		}
		words[i] = string(b)
	}
	return strings.Join(words, " ")
}

func (g *scenarioWriter) noise() []string {
	services := []string{"audit-dump", "pay-core", "checkout"}
	g.meta("不可归并日志", "审计噪声持续存在，支付证书过期才是结账失败的根因", "checkout", "pay-core", "certificate verify failed", "certificate-failed")
	g.s.Unmergeable = []string{"audit-dump"}
	g.burst(3000, g.s.Start, g.s.End, "audit-dump", "noise", "info", func(time.Time) string { return g.words(g.n(6, 14)) })
	g.burst(450, g.s.Start, g.s.End, "audit-dump", "noise", "error", func(time.Time) string { return g.words(g.n(6, 14) + 2) })
	for i := 0; i < 1000*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		g.pay(t, g.pick("pay-core", "checkout"))
	}
	g.burst(25, g.s.FaultAt, g.s.End, "pay-core", "certificate-failed", "error", func(t time.Time) string {
		return "ts=" + stamp(t) + " level=error caller=tls.go:88 msg=\"certificate verify failed\" err=\"x509: certificate has expired or is not yet valid\" peer=bank-gw"
	})
	g.burst(500, g.s.FaultAt, g.s.End, "checkout", "payment-declined", "error", func(t time.Time) string {
		return fmt.Sprintf("ts=%s level=error caller=pay.go:131 msg=\"payment declined by upstream\" err=\"tls handshake error\" order=%d", stamp(t), g.n(100000, 999999))
	})
	return services
}

func (g *scenarioWriter) sharedPhrase() []string {
	services := []string{"ledger-client", "ledger-store", "api"}
	g.meta("跨服务同短语", "重试风暴与另一服务的稀少根因共享短语，磁盘配额耗尽才是起因", "api", "ledger-store", "disk quota exceeded", "quota-exceeded")
	g.s.StormTruth = "ledger-client/ledger-retry"
	for i := 0; i < 1200*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		switch i % 3 {
		case 0:
			g.add(t, "ledger-client", "request-ok", "info", fmt.Sprintf("%s INFO ledger request %d completed for %s", stamp(t), g.n(1, 999999), g.tenant()))
		case 1:
			g.add(t, "ledger-store", "commit-ok", "info", fmt.Sprintf("%s INFO committed transaction %d on %s", stamp(t), g.n(1, 999999), g.host()))
		case 2:
			g.add(t, "api", "request-ok", "info", fmt.Sprintf("%s INFO request %d served in %dms", stamp(t), g.n(1, 999999), g.n(1, 80)))
		}
	}
	g.burst(60000, g.s.FaultAt, g.s.End, "ledger-client", "ledger-retry", "warn", func(t time.Time) string {
		return fmt.Sprintf("%s WARN upstream ledger unavailable, retrying request %d", stamp(t), g.n(1, 999999))
	})
	for _, offset := range []time.Duration{-15 * time.Second, 2 * time.Second, 30 * time.Second} {
		t := g.s.FaultAt.Add(offset)
		g.add(t, "ledger-store", "quota-exceeded", "error", stamp(t)+" ERROR upstream ledger unavailable, retrying request aborted: disk quota exceeded on volume ledger-0")
	}
	g.burst(100*10, g.s.FaultAt, g.s.End, "api", "ledger-timeout", "error", func(t time.Time) string {
		return fmt.Sprintf("%s ERROR request failed: ledger timeout after %dms", stamp(t), g.n(2000, 9000))
	})
	return services
}

func (g *scenarioWriter) longTailInfo() []string {
	services := []string{"batch-worker"}
	g.meta("长尾 info", "大量新 info 模板掩盖只出现一次的许可证预警", "batch-worker", "batch-worker", "license check failed", "license-failed")
	g.rare(services)
	stages := []string{
		"ingest", "dedupe", "enrich", "validate", "normalize", "parse", "decode", "encode",
		"filter", "sort", "merge", "split", "group", "aggregate", "join", "index",
		"archive", "compress", "encrypt", "decrypt", "sign", "verify", "route", "dispatch",
		"collect", "sample", "classify", "score", "rank", "match", "resolve", "reconcile",
		"balance", "partition", "shuffle", "checkpoint", "export", "publish", "notify", "finalize",
	}
	for i, stage := range stages {
		count := g.n(30, 400)
		if i == 0 {
			count = 30
		} else if i == len(stages)-1 {
			count = 400
		}
		g.burst(count, g.s.FaultAt, g.s.End, "batch-worker", "stage-"+stage, "info", func(t time.Time) string {
			return fmt.Sprintf("%s INFO stage %s finished: %s items processed for %s", stamp(t), stage, g.pick("several", "many", "all", "some", "numerous", "remaining"), g.tenant())
		})
	}
	t := g.s.FaultAt.Add(-5 * time.Second)
	g.add(t, "batch-worker", "license-failed", "warn", stamp(t)+" WARN license check failed: grace period started, processing will stop when it ends")
	ordinary := []string{
		"job %d accepted for %s", "job %d queued for %s", "job %d started for %s",
		"batch %d loaded for %s", "batch %d scanned for %s", "batch %d transformed for %s",
		"chunk %d read for %s", "chunk %d written for %s", "chunk %d flushed for %s",
		"job %d completed for %s", "checkpoint %d saved for %s", "lease %d renewed for %s",
	}
	// Include roots, tails and distractors in the budget so volume comparisons stay exact.
	count := 300000 - len(g.s.Lines)
	for i := 0; i < count; i++ {
		t := g.at(g.s.Start, g.s.End)
		kind := i % len(ordinary)
		text := fmt.Sprintf(ordinary[kind], g.n(1, 999999), g.tenant())
		g.add(t, "batch-worker", fmt.Sprintf("ordinary-%d", kind), "info", stamp(t)+" INFO "+text)
	}
	return services
}

func (g *scenarioWriter) accessOnly() []string {
	services := []string{"edge-proxy"}
	g.meta("无级别 access 日志", "支付接口原有少量 500 在故障期骤增，所有行均没有级别标签", "edge-proxy", "edge-proxy", `/api/pay HTTP/1.1" 500`, "access-pay-5xx")
	for minute := 0; minute < 30; minute++ {
		from := g.s.Start.Add(time.Duration(minute) * time.Minute)
		failures := 2
		if !from.Before(g.s.FaultAt) {
			failures = 300
		}
		for i := 0; i < 3000; i++ {
			t := from.Add(time.Duration(i) * time.Minute / 3000)
			kind, path, method, status := "pay", "/api/pay", "POST", 200
			if i < 1000 {
				if i < failures {
					status = 500
				}
			} else {
				method = "GET"
				switch i % 3 {
				case 0:
					kind, path = "orders", fmt.Sprintf("/api/orders/%d", g.n(1, 999999))
				case 1:
					kind, path = "items", fmt.Sprintf("/api/items/%d", g.n(1, 999999))
				case 2:
					kind, path = "static", "/static/"+g.pick("app", "cart", "vendor", "checkout", "catalog", "runtime")+".js"
				}
				if i < 1044 {
					status = 304
				} else if i < 1088 {
					status = 404
				}
			}
			short := fmt.Sprintf("access-%s-%dxx", kind, status/100)
			text := fmt.Sprintf("%s - - [%s] \"%s %s HTTP/1.1\" %d %d \"-\" \"%s\" rt=%.3f", g.ip(), accessStamp(t), method, path, status, g.n(120, 9000), g.pick("Mozilla/5.0", "curl/8.0", "okhttp/4.9.3"), float64(g.n(1, 900))/1000)
			g.add(t, "edge-proxy", short, "", text)
		}
	}
	return services
}

func (g *scenarioWriter) serilog(t time.Time, level, template, message string, orderID int) string {
	fields := map[string]any{"@t": stamp(t), "@mt": template, "@m": message, "SourceContext": "Shop.Orders"}
	// Serilog omits Information, so consumers must not depend on an explicit level field.
	if level != "info" {
		fields["@l"] = map[string]string{"warn": "Warning", "error": "Error"}[level]
	}
	if orderID != 0 {
		fields["OrderId"] = orderID
	}
	return jsonText(fields)
}

func (g *scenarioWriter) microsoft(t time.Time, level, message string) string {
	return jsonText(map[string]any{"Timestamp": stamp(t), "Level": level, "Message": message, "Properties": map[string]any{"RequestId": g.hex(32)}})
}

func (g *scenarioWriter) structuredJSON() []string {
	services := []string{"shop-web", "shop-orders"}
	g.meta("Serilog 风格 JSON", "级别仅存在于 JSON 内，支付供应商不可达导致结账错误扩散", "shop-web", "shop-orders", "payment provider unreachable", "provider-unreachable")
	for i := 0; i < 1000*30; i++ {
		t := g.at(g.s.Start, g.s.End)
		id, tenant := g.n(10000, 99999), g.tenant()
		switch i % 6 {
		case 0:
			g.add(t, "shop-orders", "created", "", g.serilog(t, "info", "Order {OrderId} created for {Customer}", fmt.Sprintf("Order %d created for %s", id, tenant), id))
		case 1:
			g.add(t, "shop-orders", "dispatched", "", g.serilog(t, "info", "Order {OrderId} dispatched via {Carrier}", fmt.Sprintf("Order %d dispatched via %s", id, g.pick("swift", "parcel", "express", "courier")), id))
		case 2:
			g.add(t, "shop-orders", "cache-hit", "", g.serilog(t, "info", "Order {OrderId} cache hit on {Host}", fmt.Sprintf("Order %d cache hit on %s", id, g.host()), id))
		case 3:
			g.add(t, "shop-web", "request", "", g.microsoft(t, "Information", fmt.Sprintf("Request finished GET /cart 200 in %dms", g.n(1, 90))))
		case 4:
			g.add(t, "shop-web", "cart-loaded", "", g.microsoft(t, "Information", fmt.Sprintf("Cart %d loaded for %s", id, tenant)))
		case 5:
			g.add(t, "shop-web", "session-refreshed", "", g.microsoft(t, "Information", fmt.Sprintf("Session refreshed for %s on %s", tenant, g.host())))
		}
	}
	g.burst(6*10, g.s.FaultAt, g.s.End, "shop-orders", "provider-unreachable", "", func(t time.Time) string {
		id := g.n(10000, 99999)
		return g.serilog(t, "error", "Order {OrderId} failed: {Reason}", fmt.Sprintf("Order %d failed: payment provider unreachable", id), id)
	})
	g.burst(60*10, g.s.FaultAt, g.s.End, "shop-web", "checkout-failed", "", func(t time.Time) string {
		return g.microsoft(t, "Error", fmt.Sprintf("Checkout failed for cart %d: upstream shop-orders returned 502", g.n(10000, 99999)))
	})
	return services
}

func (g *scenarioWriter) noisyRoot(rootOnce bool) []string {
	services := []string{"crash-collector", "uploader"}
	g.meta("杂乱的 error 流里的新根因", "不可归并的 error 噪声一直存在，同流的新符号服务器故障仍需被发现", "uploader", "crash-collector", "symbol server unreachable", "symbol-unreachable")
	if rootOnce {
		g.s.Kind = "杂乱 error 流里只出现一次的根因"
		g.s.RootOnce = true
	}
	g.s.Unmergeable = []string{"crash-collector"}
	g.burst(40*30, g.s.Start, g.s.End, "crash-collector", "noise", "error", func(time.Time) string { return g.words(g.n(8, 16)) })
	g.burst(800*30, g.s.Start, g.s.End, "crash-collector", "report-collected", "info", func(t time.Time) string {
		return fmt.Sprintf("%s report %d collected from %s", stamp(t), g.n(1, 999999), g.host())
	})
	g.burst(200*30, g.s.Start, g.s.End, "uploader", "upload-ok", "info", func(t time.Time) string {
		return fmt.Sprintf("%s report %d uploaded for %s", stamp(t), g.n(1, 999999), g.tenant())
	})
	rootLine := func(t time.Time) string {
		return stamp(t) + " symbol server unreachable: dial tcp symbols.internal:443: i/o timeout"
	}
	// Draw both variants' root times so later symptoms and distractors stay identical.
	var rootTimes [25]time.Time
	for i := range rootTimes {
		rootTimes[i] = g.at(g.s.FaultAt, g.s.End)
	}
	if rootOnce {
		t := g.s.FaultAt.Add(20 * time.Second)
		g.add(t, "crash-collector", "symbol-unreachable", "error", rootLine(t))
	} else {
		for _, t := range rootTimes {
			g.add(t, "crash-collector", "symbol-unreachable", "error", rootLine(t))
		}
	}
	g.burst(30*10, g.s.FaultAt, g.s.End, "uploader", "upload-rejected", "error", func(t time.Time) string {
		return stamp(t) + " upload rejected: crash report could not be symbolicated"
	})
	return services
}

func (g *scenarioWriter) worker() string {
	return g.pick("ingest", "export", "notify", "archive", "cleanup", "refresh", "index", "dispatch", "collect", "reconcile", "schedule", "monitor")
}

func (g *scenarioWriter) exitCode() []string {
	services := []string{"supervisor"}
	g.meta("退出码", "所有日志均为 info，少量退出码 137 与正常退出码 0 必须区分", "supervisor", "supervisor", "exited with code 137", "exit-137")
	g.burst(200*30, g.s.Start, g.s.End, "supervisor", "exit-ok", "info", func(t time.Time) string {
		return fmt.Sprintf("%s worker %s exited with code 0", stamp(t), g.worker())
	})
	g.burst(200*30, g.s.Start, g.s.End, "supervisor", "started", "info", func(t time.Time) string {
		return fmt.Sprintf("%s worker %s started pid %d", stamp(t), g.worker(), g.n(100, 99999))
	})
	g.burst(100*30, g.s.Start, g.s.End, "supervisor", "heartbeat", "info", func(t time.Time) string {
		return stamp(t) + " heartbeat ok"
	})
	g.burst(6, g.s.FaultAt, g.s.End, "supervisor", "exit-137", "info", func(t time.Time) string {
		return fmt.Sprintf("%s worker %s exited with code 137", stamp(t), g.worker())
	})
	g.burst(10*10, g.s.FaultAt, g.s.End, "supervisor", "restarting", "info", func(t time.Time) string {
		return fmt.Sprintf("%s worker %s restarting in %ds", stamp(t), g.worker(), g.n(1, 30))
	})
	return services
}

// quietChange: traffic resumes just before the fault, so every template of the busy services is new;
// the cause is the one line a normally silent configuration service writes when its file changes.
func (g *scenarioWriter) quietChange() []string {
	services := []string{"storefront", "cart-svc", "order-svc", "pay-svc"}
	g.meta("安静组件的一行变更", "流量在故障前半分钟恢复，忙服务的模板全是新的；根因是平时不写日志的开关服务在配置文件被改写时留下的一行 info", "storefront", "flag-svc", "flags.json changed", "flags-changed")
	resume := g.s.FaultAt.Add(-30 * time.Second)
	// Before the traffic resumes only health checks run.
	g.burst(120, g.s.Start, resume, "storefront", "healthz", "info", func(t time.Time) string { return stamp(t) + " GET /healthz 200 1ms" })
	g.burst(120, g.s.Start, resume, "cart-svc", "health", "info", func(t time.Time) string { return stamp(t) + " health check ok" })
	traffic := []struct{ service, short, text string }{
		{"storefront", "browse", "GET /api/products/%d 200 %dms"},
		{"storefront", "cart-view", "GET /api/cart?session=%d 200 %dms"},
		{"cart-svc", "get-cart", "GetCart called with user=%d items=%d"},
		{"cart-svc", "add-item", "AddItem called with user=%d qty=%d"},
		{"order-svc", "place-order", "PlaceOrder accepted order=%d lines=%d"},
		{"order-svc", "quote", "shipping quote requested order=%d weight=%d"},
		{"pay-svc", "charge", "charge request received order=%d amount=%d"},
		{"pay-svc", "charged", "transaction complete order=%d took=%dms"},
	}
	for _, kind := range traffic {
		g.burst(g.n(150, 400), resume, g.s.End, kind.service, kind.short, "info", func(t time.Time) string {
			return stamp(t) + " " + fmt.Sprintf(kind.text, g.n(1000, 99999), g.n(1, 300))
		})
	}
	t := g.s.FaultAt
	g.add(t, "flag-svc", "flags-changed", "info", stamp(t)+" configuration file /etc/flag-svc/flags.json changed (WRITE), 14 flags reloaded")
	g.burst(40, g.s.FaultAt.Add(20*time.Second), g.s.End, "cart-svc", "empty-cart-failed", "error", func(t time.Time) string {
		return stamp(t) + " EmptyCart failed: cart store unavailable after 150s"
	})
	g.burst(30, g.s.FaultAt.Add(35*time.Second), g.s.End, "storefront", "checkout-timeout", "warn", func(t time.Time) string {
		return stamp(t) + " POST /api/checkout upstream timed out after 15s"
	})
	return services
}

// roleChange: a cache's clients flood the logs with hundreds of thousands of retries, while the
// cause is one info line among the cache's own busy info stream: it stepped down to a replica.
func (g *scenarioWriter) roleChange() []string {
	services := []string{"order-svc", "cache-svc"}
	g.meta("重试洪流里的一行角色切换", "客户端几十万行写失败重试；根因只是缓存自己 info 流里的一行主从角色切换", "order-svc", "cache-svc", "role changed: master -> replica", "role-change")
	g.burst(400*30, g.s.Start, g.s.End, "cache-svc", "accepted", "info", func(t time.Time) string {
		return fmt.Sprintf("%s * Accepted connection from %s:%d", stamp(t), g.ip(), g.n(30000, 65000))
	})
	g.burst(60*30, g.s.Start, g.s.End, "cache-svc", "closed", "info", func(t time.Time) string {
		return fmt.Sprintf("%s * Client closed connection id=%d", stamp(t), g.n(1, 999999))
	})
	g.burst(2*30, g.s.Start, g.s.End, "cache-svc", "bgsave", "info", func(t time.Time) string {
		return fmt.Sprintf("%s * Background saving terminated with success, %d keys", stamp(t), g.n(10000, 99999))
	})
	g.burst(300*30, g.s.Start, g.s.End, "order-svc", "order-ok", "info", func(t time.Time) string {
		return fmt.Sprintf("%s INFO order %d placed in %dms", stamp(t), g.n(1, 999999), g.n(5, 90))
	})
	t := g.s.FaultAt
	g.add(t, "cache-svc", "role-change", "info", stamp(t)+" * role changed: master -> replica, replicating from 10.20.3.7:6379")
	// Every write after the switch is retried until it gives up; the flood dwarfs everything else.
	count := 300000 - len(g.s.Lines) - 400
	g.burst(count, t.Add(time.Second), g.s.End, "order-svc", "retry", "warn", func(t time.Time) string {
		return fmt.Sprintf("%s WARN cache write failed, retrying (attempt %d): READONLY You can't write against a read only replica", stamp(t), g.n(1, 20))
	})
	g.burst(400, t.Add(time.Minute), g.s.End, "order-svc", "gave-up", "error", func(t time.Time) string {
		return fmt.Sprintf("%s ERROR order %d failed: cache write retries exhausted", stamp(t), g.n(1, 999999))
	})
	return services
}
