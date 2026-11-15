package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	otlog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/trace"
)

// faultEvery is how many minutes apart the faults start (PICUS_DEMO_FAULT_EVERY); each lasts the
// first faultMinutes of its period, by wall clock. A longer period gives a longer normal stretch
// between faults; a period of faultMinutes itself is a fault that never stops.
var faultEvery int64 = 10

const faultMinutes = 3

func faultWindow(now time.Time) bool { return now.Unix()/60%faultEvery < faultMinutes }

// ingress sends rate requests per second into checkout-web until ctx ends.
func (w *world) ingress(ctx context.Context, rate float64) {
	tick := time.NewTicker(time.Duration(float64(time.Second) / rate))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			w.checkoutRequest(ctx, now)
		}
	}
}

func (w *world) checkoutRequest(ctx context.Context, start time.Time) {
	method, id := "POST", rand.IntN(90000)+10000
	if rand.Float64() < 0.4 {
		method = "GET"
	}
	w.serve(ctx, w.checkout, method, "/checkout", "/checkout", start, func(ctx context.Context, in *inst, start time.Time) result {
		t := start.Add(lat(2*time.Millisecond, 0.3))
		t = w.call(ctx, in, w.cart, "GET", "/api/cart", "/api/cart", t, w.cartHandler).end
		var o result
		if method == "POST" {
			o = w.call(ctx, in, w.order, "POST", "/api/orders", "/api/orders", t, w.createOrder)
		} else {
			o = w.call(ctx, in, w.order, "GET", "/api/orders/{id}", fmt.Sprintf("/api/orders/%d", id), t, w.getOrder)
		}
		end := o.end.Add(lat(6*time.Millisecond, 0.4))
		if o.status >= 500 {
			msg := fmt.Sprintf("上游 order-api 返回 %d: %s", o.status, o.err)
			in.log(ctx, end, otlog.SeverityError, msg, otlog.String("upstream", "order-api"))
			return result{end, 502, msg}
		}
		return result{end, o.status, ""}
	})
}

func (w *world) cartHandler(ctx context.Context, in *inst, start time.Time) result {
	t := start.Add(lat(time.Millisecond, 0.3))
	user := rand.IntN(50000)
	t = w.query(ctx, in, "redis", "redis-cart", "", "GET cart", fmt.Sprintf("GET cart:%d", user), t, lat(1500*time.Microsecond, 0.5), "")
	if rand.Float64() < 0.3 {
		t = w.query(ctx, in, "redis", "redis-cart", "", "EXPIRE cart", fmt.Sprintf("EXPIRE cart:%d 3600", user), t, lat(time.Millisecond, 0.4), "")
	}
	return result{end: t.Add(lat(time.Millisecond, 0.3)), status: 200}
}

func (w *world) inventoryHandler(ctx context.Context, in *inst, start time.Time) result {
	end := w.inner(ctx, in, "锁定库存", start.Add(time.Millisecond), func(context.Context) (time.Time, string) {
		return start.Add(time.Millisecond + lat(18*time.Millisecond, 0.4)), ""
	})
	return result{end: end, status: 200}
}

func (w *world) paymentHandler(ctx context.Context, in *inst, start time.Time) result {
	if w.fault == "payment-down" && faultWindow(time.Now()) {
		end := start.Add(lat(2*time.Millisecond, 0.3))
		in.log(ctx, end, otlog.SeverityError, "支付服务不可用: connection refused")
		return result{end, 500, "connection refused"}
	}
	if rand.Float64() < 0.01 {
		end := start.Add(lat(800*time.Millisecond, 0.3))
		in.log(ctx, end, otlog.SeverityError, "支付网关超时，渠道 alipay 无响应", otlog.String("channel", "alipay"))
		return result{end, 500, "支付网关超时"}
	}
	return result{end: start.Add(lat(55*time.Millisecond, 0.4)), status: 200}
}

// poolExhausted is the outage: the request waits 2-5 seconds for a database connection and then gives up.
func (w *world) poolExhausted(ctx context.Context, in *inst, t time.Time) result {
	wait := 2*time.Second + time.Duration(rand.Int64N(int64(3*time.Second)))
	end := w.inner(ctx, in, "等待数据库连接", t, func(ctx context.Context) (time.Time, string) {
		end := t.Add(wait)
		in.log(ctx, end, otlog.SeverityError, fmt.Sprintf("连接池已满，等待 %.1f 秒后超时", wait.Seconds()),
			otlog.String("db.system", "mysql"), otlog.String("peer.service", "mysql-orders"))
		return end, "获取数据库连接超时"
	})
	return result{end, 500, "数据库连接池耗尽"}
}

func (w *world) createOrder(ctx context.Context, in *inst, start time.Time) result {
	t := w.inner(ctx, in, "校验购物车", start.Add(time.Millisecond), func(context.Context) (time.Time, string) {
		return start.Add(time.Millisecond + lat(4*time.Millisecond, 0.3)), ""
	})
	if w.fault == "pool" && faultWindow(time.Now()) && rand.Float64() < 0.15 {
		return w.poolExhausted(ctx, in, t)
	}
	t = w.call(ctx, in, w.inventory, "POST", "/api/inventory/reserve", "/api/inventory/reserve", t, w.inventoryHandler).end
	p := w.call(ctx, in, w.payment, "POST", "/api/payments", "/api/payments", t, w.paymentHandler)
	if p.status >= 500 {
		if p.err == "connection refused" {
			in.log(ctx, p.end, otlog.SeverityError, "支付服务不可用，创建订单失败", otlog.String("upstream", "payment-api"))
			return result{p.end, 500, p.err}
		}
		// A declined payment is the customer's problem, not an order-api failure.
		in.log(ctx, p.end, otlog.SeverityWarn, "支付失败，订单未创建", otlog.String("upstream", "payment-api"))
		return result{p.end, 402, ""}
	}
	failed := ""
	if rand.Float64() < 0.005 {
		failed = "Deadlock found when trying to get lock; try restarting transaction"
	}
	order := rand.IntN(900000) + 100000
	end := w.inner(ctx, in, "创建订单", p.end, func(ctx context.Context) (time.Time, string) {
		dur := lat(14*time.Millisecond, 0.5)
		if w.fault == "mysql-slow" && faultWindow(time.Now()) {
			dur = 1500*time.Millisecond + time.Duration(rand.Int64N(int64(2500*time.Millisecond)))
			failed = ""
			if dur > 2*time.Second {
				failed = "query timeout"
			}
		}
		e := w.query(ctx, in, "mysql", "mysql-orders", "orders", "INSERT orders",
			fmt.Sprintf("INSERT INTO orders (id, user_id, amount, status) VALUES (%d, ?, ?, 'created')", order),
			p.end.Add(time.Millisecond), dur, failed)
		if failed != "" {
			in.log(ctx, e, otlog.SeverityError, "创建订单失败: "+failed, otlog.String("db.system", "mysql"))
		}
		return e, failed
	})
	if failed != "" {
		return result{end, 500, failed}
	}
	return result{end: end, status: 200}
}

func (w *world) getOrder(ctx context.Context, in *inst, start time.Time) result {
	t := start.Add(time.Millisecond)
	if w.fault == "pool" && faultWindow(time.Now()) && rand.Float64() < 0.15 {
		return w.poolExhausted(ctx, in, t)
	}
	failed := ""
	if rand.Float64() < 0.005 {
		failed = "Lock wait timeout exceeded; try restarting transaction"
	}
	dur := lat(9*time.Millisecond, 0.6)
	if w.fault == "mysql-slow" && faultWindow(time.Now()) {
		dur = 1500*time.Millisecond + time.Duration(rand.Int64N(int64(2500*time.Millisecond)))
		failed = ""
		if dur > 2*time.Second {
			failed = "query timeout"
		}
	}
	end := w.query(ctx, in, "mysql", "mysql-orders", "orders", "SELECT orders",
		"SELECT id, user_id, amount, status, created_at FROM orders WHERE id = ?", t, dur, failed)
	if failed != "" {
		in.log(ctx, end, otlog.SeverityError, "查询订单失败: "+failed)
		return result{end, 500, failed}
	}
	if rand.Float64() < 0.02 {
		return result{end, 404, ""}
	}
	return result{end: end, status: 200}
}

// reportJob emits a CONSUMER span every few seconds; now and then a run takes 10-30 seconds.
func (w *world) reportJob(ctx context.Context) {
	for sleep(ctx, 2*time.Second+time.Duration(rand.Int64N(int64(3*time.Second)))) {
		dur := lat(1800*time.Millisecond, 0.4)
		if rand.Float64() < 0.1 {
			dur = 10*time.Second + time.Duration(rand.Int64N(int64(20*time.Second)))
		}
		// The run is reported after the fact, so its span ends now and started dur ago.
		end := time.Now()
		start := end.Add(-dur)
		in := w.report.pick()
		sctx, span := in.tracer.Start(context.Background(), "generate daily-report",
			trace.WithTimestamp(start), trace.WithSpanKind(trace.SpanKindConsumer))
		w.query(sctx, in, "mysql", "mysql-orders", "orders", "SELECT orders",
			"SELECT DATE(created_at) d, COUNT(*), SUM(amount) FROM orders WHERE created_at >= ? GROUP BY d",
			start.Add(20*time.Millisecond), dur-40*time.Millisecond, "")
		if dur > 10*time.Second {
			in.log(sctx, end, otlog.SeverityWarn, fmt.Sprintf("日报生成耗时 %.1f 秒，超过 10 秒阈值", dur.Seconds()),
				otlog.String("job", "daily-report"), otlog.Int64("duration_ms", dur.Milliseconds()))
		} else {
			in.log(sctx, end, otlog.SeverityInfo, fmt.Sprintf("日报生成完成，耗时 %dms", dur.Milliseconds()),
				otlog.String("job", "daily-report"), otlog.Int64("duration_ms", dur.Milliseconds()))
		}
		span.End(trace.WithTimestamp(end))
	}
}

// legacySync only logs: it stands for a service that has not been wired up for tracing.
func (w *world) legacySync(ctx context.Context) {
	for sleep(ctx, 2*time.Second+time.Duration(rand.Int64N(int64(4*time.Second)))) {
		in := w.legacy.pick()
		if rand.Float64() < 0.12 {
			in.log(ctx, time.Now(), otlog.SeverityWarn, fmt.Sprintf("ERP 接口响应缓慢，耗时 %.1f 秒，稍后重试", 4+rand.Float64()*4),
				otlog.String("job", "erp-sync"))
			continue
		}
		in.log(ctx, time.Now(), otlog.SeverityInfo, fmt.Sprintf("ERP 同步完成，处理 %d 条记录", rand.IntN(400)+20),
			otlog.String("job", "erp-sync"))
	}
}

// sleep waits d and reports false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
