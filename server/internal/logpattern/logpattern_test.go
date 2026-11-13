package logpattern

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseMasksVariablesPerFormat(t *testing.T) {
	cases := []struct{ name, raw, want string }{
		{"logback", "2026-11-13 17:02:30.725 ERROR [http-nio-8080-exec-26] c.e.order.OrderService - 下单失败，库存服务不可用 orderId=850916 已重试=5",
			"<*> ERROR [<*>] c.e.order.OrderService - 下单失败，库存服务不可用 orderId=<*> 已重试=<*>"},
		{"json takes the message and the error", `{"ts":"2026-11-13T17:02:30.725+08:00","level":"error","logger":"user.cache","msg":"redis command failed","error":"dial tcp 10.0.3.7:6379: connect: connection refused","uid":4412}`,
			"redis command failed error=dial tcp <*>: connect: connection refused"},
		{"logfmt drops time, level and trace", `ts=2026-11-13T17:02:30.725+08:00 level=warn caller=bankgw.go:204 msg="bank-gw response slow" channel=unionpay cost_ms=4312 trace_id=5f0c1d2e3a4b5c6d7e8f9a0b1c2d3e4f`,
			`caller=bankgw.go:<*> msg="bank-gw response slow" channel=unionpay cost_ms=<*>`},
		{"go stdlib", `2026/11/13 17:05:31 config.go:57: config reload failed: invalid value for max_connections: "0", keeping 0 connections`,
			`<*> config.go:<*>: config reload failed: invalid value for max_connections: "<*>", keeping <*> connections`},
		{"only the first line of a stack", "2026-11-13 17:02:30.725 ERROR [x-1] c.e.PayClient - 调用 pay-svc 失败 orderId=1: java.net.SocketTimeoutException: Read timed out\n\tat com.example.PayClient.charge(PayClient.java:88)",
			"<*> ERROR [<*>] c.e.PayClient - 调用 pay-svc 失败 orderId=<*>: java.net.SocketTimeoutException: Read timed out"},
		{"sql is one variable", "slow query (1532ms): SELECT o.id, o.user_id FROM orders o WHERE o.status IN (1, 2, 3) ORDER BY o.id",
			"slow query (<*>): SELECT <*>"},
		{"empty", "   ", "<empty>"},
	}
	for _, c := range cases {
		if got := Display(Parse(c.raw)); got != c.want {
			t.Errorf("%s:\n got  %s\n want %s", c.name, got, c.want)
		}
	}
}

func mine(lines ...Entry) *Miner {
	m := NewMiner()
	for i, l := range lines {
		if l.NS == 0 {
			l.NS = int64(i + 1)
		}
		m.Add(l)
	}
	return m
}

func texts(m *Miner) []string {
	var out []string
	for _, tpl := range m.Templates() {
		out = append(out, tpl.Level+" "+tpl.Text())
	}
	return out
}

func TestMinerMergesLinesThatDifferOnlyInVariables(t *testing.T) {
	m := mine(
		Entry{Raw: "reserve failed sku=SKU-07223 err=\"no available connection\"", Level: "error", Service: "inv", Window: Fault},
		Entry{Raw: "reserve failed sku=SKU-00001 err=\"no available connection\"", Level: "error", Service: "inv", Window: Fault},
		// The same words at another level stay apart: an INFO and an ERROR of one class are different facts.
		Entry{Raw: "reserve failed sku=SKU-00002 err=\"no available connection\"", Level: "warn", Service: "inv", Window: Fault},
		// A first word that is a variable does not decide the bucket.
		Entry{Raw: "req-8f3a2b91c4 GET /v1/items 200 12ms", Level: "info", Service: "gw", Window: Fault},
		Entry{Raw: "req-0000000001 GET /v1/items 200 7ms", Level: "info", Service: "gw", Window: Fault},
		// Two messages that share a prefix but say different things stay apart.
		Entry{Raw: "cert for api.example.com expires in 12 days", Level: "warn", Service: "gw", Window: Fault},
		Entry{Raw: "cert for api.example.com renewal failed: acme rate limited", Level: "error", Service: "gw", Window: Fault},
	)
	want := []string{
		`error reserve failed sku=<*> err="no available connection"`,
		`warn reserve failed sku=<*> err="no available connection"`,
		"info <*> GET /<*>/items <*>",
		"warn cert for api.example.com expires in <*> days",
		"error cert for api.example.com renewal failed: acme rate limited",
	}
	if got := texts(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("templates:\n got  %q\n want %q", got, want)
	}
	first := m.Templates()[0]
	if first.Count[Fault] != 2 || first.Seen[Fault] != 2 || len(first.Samples) != 2 {
		t.Fatalf("first template: %+v", first)
	}
}

func TestMinerCutsChineseByCharacterClass(t *testing.T) {
	m := mine(
		Entry{Raw: "订单创建成功，订单号：202611130001，用户：张伟，金额：35.50元", Level: "info", Service: "trade", Window: Fault},
		Entry{Raw: "订单创建成功，订单号：202611130002，用户：李娜，金额：120.00元", Level: "info", Service: "trade", Window: Fault},
		Entry{Raw: "数据库主库切换中，写入被拒绝，已重试3次", Level: "error", Service: "stock", Window: Fault},
		Entry{Raw: "数据库主库切换中，写入被拒绝，已重试5次", Level: "error", Service: "stock", Window: Fault},
	)
	want := []string{
		"info 订单创建成功，订单号：<*>，用户：<*>，金额：<*>元",
		"error 数据库主库切换中，写入被拒绝，已重试<*>次",
	}
	if got := texts(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("templates:\n got  %q\n want %q", got, want)
	}
}

func TestTemplateTextRoundTripsAndMatchesItsLines(t *testing.T) {
	raws := []string{
		"2026-11-13 17:02:30.725 WARN [retry-pool-15] c.e.order.client.InventoryClient - 重试锁定库存 orderId=424112 attempt=3 上次错误=503",
		"2026-11-13 17:02:31.001 WARN [retry-pool-2] c.e.order.client.InventoryClient - 重试锁定库存 orderId=1 attempt=1 上次错误=503",
		"用户张伟登录失败，原因：密码错误",
		"用户李娜登录失败，原因：密码错误",
	}
	m := mine(
		Entry{Raw: raws[0], Level: "warn", Service: "order", Window: Fault},
		Entry{Raw: raws[1], Level: "warn", Service: "order", Window: Fault},
		Entry{Raw: raws[2], Level: "warn", Service: "auth", Window: Fault},
		Entry{Raw: raws[3], Level: "warn", Service: "auth", Window: Fault},
	)
	if len(m.Templates()) != 2 {
		t.Fatalf("templates: %q", texts(m))
	}
	for i, tpl := range m.Templates() {
		if got := ParseTemplate(tpl.Text()); !reflect.DeepEqual(got, tpl.Tokens) {
			t.Errorf("round trip of %q:\n got  %+v\n want %+v", tpl.Text(), got, tpl.Tokens)
		}
		if !Matches(tpl.Tokens, raws[i*2]) || !Matches(tpl.Tokens, raws[i*2+1]) {
			t.Errorf("%q does not match its own lines", tpl.Text())
		}
		if Matches(tpl.Tokens, raws[(i*2+2)%4]) {
			t.Errorf("%q matches a line of the other template", tpl.Text())
		}
	}
	retry := m.Templates()[0]
	if !strings.HasPrefix(retry.ID(), "T-") || len(retry.ID()) != 8 {
		t.Errorf("id %q", retry.ID())
	}
	// The anchor is what a Loki line filter excludes the template by: it has to be in every line.
	if anchor := retry.Anchor(); anchor != "] c.e.order.client.InventoryClient - 重试锁定库存 orderId=" {
		t.Errorf("anchor %q", anchor)
	}
}

func TestMinerGivesUpOnAStreamWhoseLinesAllDiffer(t *testing.T) {
	m := NewMiner()
	for i := 0; i < 400; i++ {
		word := func(k int) string {
			return string(rune('a'+(i*7+k*3)%26)) + string(rune('a'+(i/26+k)%26)) + string(rune('a'+(i*k+i)%26)) + "q"
		}
		m.Add(Entry{NS: int64(i + 1), Raw: strings.Join([]string{word(1), word(2), word(3), word(4), word(5), fmt.Sprint("n", i)}, " "), Level: "info", Service: "dump", Window: Fault})
	}
	m.Add(Entry{NS: 1000, Raw: "payment declined order=1", Level: "error", Service: "dump", Window: Fault})
	if got := texts(m); !reflect.DeepEqual(got, []string{"error payment declined order=<*>"}) {
		t.Fatalf("templates left: %d %q", len(got), got)
	}
	un := m.Unmerged()
	if len(un) != 1 || un[0].Service != "dump" || un[0].Level != "info" || un[0].Count[Fault] != 400 || un[0].Sample.Raw == "" {
		t.Fatalf("unmerged: %+v", un)
	}
}

func TestRankSeparatesNewSurgeGoneAndSteady(t *testing.T) {
	tpl := func(level, text string, base, fault float64) *Template {
		return &Template{Tokens: Parse(text), Level: level, Service: "svc", Count: [2]float64{base, fault}, FirstNS: 1}
	}
	templates := []*Template{
		tpl("warn", "retry storm", 0, 80000),       // new, floods
		tpl("error", "config reload failed", 0, 2), // new, two lines: must not drown
		tpl("error", "deadlock found", 48, 26),     // background error, steady
		tpl("warn", "stock low", 400, 200),         // steady
		tpl("warn", "pool nearly full", 20, 300),   // grew far more than its class
		tpl("info", "request ok", 40000, 20000),    // steady
		tpl("info", "heartbeat ok", 600, 0),        // stopped
		tpl("warn", "seen once before", 1, 3),      // too few lines to call a surge
	}
	ranked := Rank(templates, [2]float64{1200, 600})
	got := map[string]string{}
	var order []string
	for _, r := range ranked {
		got[r.Text()] = r.Change
		order = append(order, r.Text())
	}
	want := map[string]string{
		"retry storm": ChangeNew, "config reload failed": ChangeNew, "deadlock found": ChangeSteady, "stock low": ChangeSteady,
		"pool nearly full": ChangeSurge, "request ok": ChangeSteady, "heartbeat ok": ChangeGone, "seen once before": ChangeSteady,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes:\n got  %v\n want %v", got, want)
	}
	// Line counts only weigh in by their logarithm: the two-line new error stays among the first.
	if pos := indexOf(order, "config reload failed"); pos > 2 {
		t.Fatalf("the rare new error is ranked %d: %q", pos+1, order)
	}
	if indexOf(order, "deadlock found") < indexOf(order, "pool nearly full") {
		t.Fatalf("a steady background error outranks a surge: %q", order)
	}
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

func TestPlanBaselineSkipsEarlierAlertPeriods(t *testing.T) {
	at := func(min int) time.Time { return time.Date(2026, 11, 13, 10, min, 0, 0, time.UTC) }
	fault := at(30)
	// With nothing to skip the baseline is the stretch right before the fault.
	clean, skipped := PlanBaseline(fault, 10*time.Minute, nil, time.Hour)
	if !reflect.DeepEqual(clean, []Span{{at(20), at(30)}}) || skipped != nil {
		t.Fatalf("plain: %v %v", clean, skipped)
	}
	// The fault recurs every ten minutes for three: the baseline is made of the quiet stretches between.
	busy := []Span{{at(20), at(23)}, {at(10), at(13)}, {at(0), at(3)}}
	clean, skipped = PlanBaseline(fault, 12*time.Minute, busy, time.Hour)
	wantClean := []Span{{at(15), at(20)}, {at(23), at(30)}}
	wantSkipped := []Span{{at(20), at(23)}}
	if !reflect.DeepEqual(clean, wantClean) || !reflect.DeepEqual(skipped, wantSkipped) {
		t.Fatalf("recurring:\n clean   %v\n skipped %v", clean, skipped)
	}
}

func TestInferLevelAndContinuation(t *testing.T) {
	levels := map[string]string{
		"2026/11/13 17:02:30 [error] 31#31: *1 upstream timed out": LevelError,
		"2026-11-13 17:02:30.725 WARN  [x] c.e.A - slow":           LevelWarn,
		`ts=1 level=warning msg="x"`:                               LevelWarn,
		"2026-11-13T10:00:00Z job 8841 finished in 35ms":           LevelUnknown,
	}
	for raw, want := range levels {
		if got := InferLevel(raw); got != want {
			t.Errorf("InferLevel(%q) = %s, want %s", raw, got, want)
		}
	}
	continued := map[string]bool{
		"\tat com.example.order.OrderService.create(OrderService.java:142)": true,
		"Caused by: java.net.ConnectException: Connection refused":          true,
		"\t... 42 more": true,
		"  File \"/app/worker.py\", line 88, in run":                                           true,
		"2026-11-13 17:02:30.725 ERROR [x] c.e.A - failed":                                     false,
		"java.sql.SQLTransientConnectionException: HikariPool-1 - Connection is not available": false,
	}
	for raw, want := range continued {
		if got := Continuation(raw); got != want {
			t.Errorf("Continuation(%q) = %v, want %v", raw, got, want)
		}
	}
}
