package logeval

import (
	"fmt"
	"time"
)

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
