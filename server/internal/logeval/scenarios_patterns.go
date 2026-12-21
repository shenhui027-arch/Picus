package logeval

import (
	"fmt"
	"strings"
	"time"
)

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
