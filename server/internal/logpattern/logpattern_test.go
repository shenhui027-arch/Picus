package logpattern

import (
	"fmt"
	"reflect"
	"regexp"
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
		{"the statement is the variable, the reason after it stays", "write failed: UPDATE inventory SET qty = qty - 3 WHERE sku = 'SKU-00412' AND warehouse_id IN (1, 4, 9): Lock wait timeout exceeded; try restarting transaction",
			"write failed: UPDATE <*>: Lock wait timeout exceeded; try restarting transaction"},
		{"serilog message", `{"@t":"2026-11-13T10:00:00Z","@mt":"Order {OrderId} failed: {Reason}","@m":"Order 81234 failed: payment provider unreachable","@l":"Error","OrderId":81234}`,
			"Order <*> failed: payment provider unreachable"},
		{"json without a message is masked as a line, not reduced to its keys", `{"Level":"Information","Elapsed":12,"Path":"/cart"}`,
			`{"Level":"Information","Elapsed":<*>,"Path":"/cart"}`},
		{"http status keeps its class", `10.1.2.3 - - [13/Nov/2026:10:00:00 +0800] "POST /api/pay HTTP/1.1" 502 166 "-" "curl/8.0"`,
			`<*> - - [<*>/Nov/<*>] "POST /api/pay HTTP/<*>" 5xx <*> "-" "curl/<*>"`},
		{"a number in the path is an id, not a status", "GET /api/items/204 200 12ms", "GET /api/items/<*> 2xx <*>"},
		{"exit code stays", "worker ingest exited with code 137", "worker ingest exited with code 137"},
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

func TestShapePattern(t *testing.T) {
	for _, tc := range []struct {
		name      string
		lines     []string
		match     []string
		reject    []string
		extracted bool
		sentinel  bool
	}{
		{
			name: "timestamp and shared prefix",
			lines: []string{
				"2026-11-13T17:02:30.725Z WARN worker recovering queue q-17",
				"2026-11-13T17:02:31.001Z WARN worker recovering queue q-24",
			},
			match:  []string{" 2026-11-13T17:02:32.001Z\tWARN worker recovering queue q-24  "},
			reject: []string{"2026-11-13T17:02:32.001Z WARN worker recovering queue blocked after lease owner changed"},
		},
		{
			name:   "glued comma and id",
			lines:  []string{"worker recovering queue q-17,id=123", "worker recovering queue q-24,id=456"},
			reject: []string{"worker recovering queue q-17, id=123"},
		},
		{
			name:   "HTTP status class",
			lines:  []string{"GET /api/items/204 200 12ms", "GET /api/items/451 202 15ms"},
			match:  []string{"GET /api/items/451 2xx 15ms"},
			reject: []string{"GET /api/items/451 503 15ms"},
		},
		{
			name:  "Chinese text",
			lines: []string{"写入被拒绝，已重试3次", "写入被拒绝，已重试5次"},
		},
		{
			name: "extracted JSON message",
			lines: []string{
				`{"level":"warn","msg":"worker recovering queue q-17"}`,
				`{"level":"warn","msg":"worker recovering queue q-24"}`,
			},
			match:     []string{"worker recovering queue q-17"},
			extracted: true,
		},
		{
			name:  "truncated template",
			lines: []string{strings.Repeat("worker ", MaxTokens) + "more", strings.Repeat("worker ", MaxTokens) + "details"},
		},
		{
			name:     "empty sentinel",
			lines:    []string{"", "   "},
			sentinel: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := make([]Entry, 0, len(tc.lines))
			for _, raw := range tc.lines {
				entries = append(entries, Entry{Raw: raw, Level: "warn", Service: "worker", Window: Fault})
			}
			templates := mine(entries...).Templates()
			if len(templates) != 1 {
				t.Fatalf("got %d templates, want 1", len(templates))
			}
			pattern := ShapePattern(templates[0].Tokens)
			if tc.sentinel {
				if pattern != "" {
					t.Fatalf("sentinel pattern = %q, want empty", pattern)
				}
				return
			}
			if pattern == "" {
				t.Fatal("shape pattern is empty")
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range tc.lines {
				if got := re.MatchString(raw); got != !tc.extracted {
					t.Errorf("%q matches original %q = %t, want %t", pattern, raw, got, !tc.extracted)
				}
			}
			for _, raw := range tc.match {
				if !re.MatchString(raw) {
					t.Errorf("%q does not match %q", pattern, raw)
				}
			}
			for _, raw := range tc.reject {
				if re.MatchString(raw) {
					t.Errorf("%q matches %q", pattern, raw)
				}
			}
		})
	}
}

func TestLineShape(t *testing.T) {
	prefix := strings.Repeat("worker ", MaxTokens)
	raw := prefix + "q-17 lease owner changed blocked"
	shape := LineShape(raw + "\r\nextra detail")
	if shape == "" {
		t.Fatal("missing line shape")
	}
	re := regexp.MustCompile(shape)
	for _, line := range []string{raw, prefix + "q-24 lease owner changed blocked"} {
		if !re.MatchString(line) {
			t.Errorf("line shape does not match %q", line)
		}
	}
	for _, line := range []string{prefix + "q-24 lease owner changed recovered", raw + " again"} {
		if re.MatchString(line) {
			t.Errorf("line shape matches a different tail: %q", line)
		}
	}
	for _, line := range []string{" \nworker", strings.Repeat("worker ", MaxLineTokens)} {
		if LineShape(line) != "" {
			t.Error("empty first line or token limit produced a shape")
		}
	}
}

func TestTailShapes(t *testing.T) {
	prefix := strings.Repeat("worker ", MaxTokens)
	raws := []string{prefix + "q-17 retry scheduled", prefix + "q-24 retry scheduled"}
	templates := mine(Entry{Raw: raws[0]}, Entry{Raw: raws[1]}).Templates()
	if len(templates) != 1 || len(templates[0].Tokens) != MaxTokens {
		t.Fatalf("templates = %+v, want one template with %d tokens", templates, MaxTokens)
	}
	tokens := templates[0].Tokens
	failure := prefix + "lease owner changed blocked"
	if !regexp.MustCompile(ShapePattern(tokens)).MatchString(failure) {
		t.Fatal("truncated shape should also match the failure")
	}

	patterns := TailShapes(tokens, raws)
	if len(patterns) != 1 {
		t.Fatalf("tail shapes = %q, want one pattern", patterns)
	}
	re := regexp.MustCompile(patterns[0])
	for _, raw := range raws {
		if !re.MatchString(raw) {
			t.Errorf("tail shape does not match %q", raw)
		}
	}
	if re.MatchString(failure) {
		t.Errorf("tail shape matches the failure %q", failure)
	}

	longer := prefix + "q-30 retry scheduled again"
	patterns = TailShapes(tokens, append(raws, longer))
	if len(patterns) != 2 || patterns[0] != re.String() ||
		regexp.MustCompile(patterns[0]).MatchString(longer) ||
		!regexp.MustCompile(patterns[1]).MatchString(longer) {
		t.Fatalf("tail shapes = %q, want two patterns in first-seen order", patterns)
	}

	exact := strings.TrimSpace(prefix)
	patterns = TailShapes(tokens, []string{exact, exact})
	if len(patterns) != 1 || !regexp.MustCompile(patterns[0]).MatchString(exact) ||
		regexp.MustCompile(patterns[0]).MatchString(raws[0]) {
		t.Fatalf("tail shapes = %q, want one anchored pattern for the empty tail", patterns)
	}
	for _, count := range []int{MaxLineTokens, MaxLineTokens + 1} {
		if got := TailShapes(tokens, []string{strings.Repeat("worker ", count)}); len(got) != 0 {
			t.Errorf("line with %d tokens produced %d tail shapes, want none", count, len(got))
		}
	}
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
		"info <*> GET /<*>/items 2xx <*>",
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
	ranked := RankWith(templates, [2]float64{1200, 600}, RankOptions{})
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

// A service that wrote nothing in the baseline and one line in the fault window (a flag file
// rewritten) ranks right after the severe changes, ahead of the busy new info of resumed traffic; a
// service that has a baseline, or writes more than a few lines, gets no such place.
func TestRankPutsWhatAQuietServiceSaysAfterSevereChanges(t *testing.T) {
	tpl := func(service, level, text string, base, fault float64) *Template {
		return &Template{Tokens: Parse(text), Level: level, Service: service, Count: [2]float64{base, fault}, FirstNS: 1}
	}
	templates := []*Template{
		tpl("shop", "info", "GET /api/products ok", 0, 900),
		tpl("shop", "info", "GET /api/cart ok", 0, 700),
		tpl("shop", "info", "GET /healthz ok", 120, 40),
		tpl("cart", "error", "EmptyCart failed: store unavailable", 0, 40),
		tpl("flags", "info", "configuration file flags.json changed, flags reloaded", 0, 1),
		tpl("cart", "info", "store connection pool resized", 0, 1), // cart has a baseline: not quiet
		tpl("batch", "info", "job started", 0, 2),
		tpl("batch", "info", "job finished", 0, 2), // four lines in all: busier than a quiet service
	}
	ranked := RankWith(templates, [2]float64{1200, 600}, RankOptions{})
	var order []string
	quiet := map[string]bool{}
	for _, r := range ranked {
		order = append(order, r.Text())
		quiet[r.Text()] = r.Quiet
	}
	if order[0] != "EmptyCart failed: store unavailable" || order[1] != "configuration file flags.json changed, flags reloaded" {
		t.Fatalf("order: %q", order)
	}
	for text, want := range map[string]bool{"configuration file flags.json changed, flags reloaded": true,
		"store connection pool resized": false, "job started": false, "GET /api/products ok": false} {
		if quiet[text] != want {
			t.Errorf("%q quiet = %v, want %v", text, quiet[text], want)
		}
	}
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
		"  File \"/app/worker.py\", line 88, in run":       true,
		"2026-11-13 17:02:30.725 ERROR [x] c.e.A - failed": false,
		// A qualified exception class at the start of a line is the stack of the line before it.
		"java.sql.SQLTransientConnectionException: HikariPool-1 - Connection is not available": true,
		"kafka: connect to broker kafka-2:9092 failed: EOF":                                    false,
	}
	for raw, want := range continued {
		if got := Continuation(raw); got != want {
			t.Errorf("Continuation(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestStatusAndExitCodesKeepLinesApart(t *testing.T) {
	m := mine(
		Entry{Raw: "GET /api/pay 200 12ms", Service: "gw", Window: Fault},
		Entry{Raw: "GET /api/pay 200 9ms", Service: "gw", Window: Fault},
		Entry{Raw: "GET /api/pay 500 3ms", Service: "gw", Window: Fault},
		Entry{Raw: "worker ingest exited with code 0", Service: "sup", Level: "info", Window: Fault},
		Entry{Raw: "worker dedupe exited with code 0", Service: "sup", Level: "info", Window: Fault},
		Entry{Raw: "worker ingest exited with code 137", Service: "sup", Level: "info", Window: Fault},
	)
	want := []string{
		"unknown GET /api/pay 2xx <*>", "unknown GET /api/pay 5xx <*>",
		"info worker <*> exited with code 0", "info worker ingest exited with code 137",
	}
	if got := texts(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("templates: got %q, want %q", got, want)
	}
	// A line with no level that reads like a problem is treated as warn and above.
	tpls := m.Templates()
	if tpls[0].SevereLike() || !Suspect(`"GET /x HTTP/1.1" 502 1`) || !Suspect("worker exited with code 137") || Suspect("worker exited with code 0") {
		t.Fatalf("suspect: %v", tpls[0].SevereLike())
	}
}

func TestUnmergeableStreamKeepsWhatRecurs(t *testing.T) {
	m := NewMiner()
	noise := func(i int) string {
		// Six pseudo-words that never repeat from one line to the next.
		w := func(k int) string {
			v, out := i*7919+k*104729+1, ""
			for j := 0; j < 5; j++ {
				out += string(rune('a' + v%26))
				v /= 26
			}
			return out
		}
		return strings.Join([]string{w(1), w(2), w(3), w(4), w(5), w(6)}, " ")
	}
	const root = "symbol server unreachable: dial tcp symbols.internal:443: i/o timeout"
	n := 0
	for i := 0; i < 600; i++ {
		n++
		m.Add(Entry{NS: int64(n), Raw: noise(i), Level: "error", Service: "crash", Window: Baseline})
	}
	for i := 600; i < 900; i++ {
		n++
		m.Add(Entry{NS: int64(n), Raw: noise(i), Level: "error", Service: "crash", Window: Fault})
		if i%60 == 0 { // the root cause: five lines, far apart, inside a stream that was given up long ago
			n++
			m.Add(Entry{NS: int64(n), Raw: root, Level: "error", Service: "crash", Window: Fault})
		}
	}
	var kept []string
	for _, tpl := range m.Templates() {
		kept = append(kept, fmt.Sprintf("%s x%v", tpl.Text(), tpl.Count[Fault]))
	}
	if !reflect.DeepEqual(kept, []string{"symbol server unreachable: dial tcp symbols.internal:<*>: i/o timeout x5"}) {
		t.Fatalf("kept %d templates: %q", len(kept), kept)
	}
	un := m.Unmerged()
	if len(un) != 1 || un[0].Count[Baseline] != 600 || un[0].Count[Fault] != 300 {
		t.Fatalf("unmerged: %+v", un)
	}
}

func TestRankDoesNotCallNewWhatTheBaselineCouldNotShow(t *testing.T) {
	tpl := func(level, text string, base, fault float64, estimated bool) *Template {
		return &Template{Tokens: Parse(text), Level: level, Service: "svc", Count: [2]float64{base, fault},
			Seen: [2]int{int(base), int(fault / 100)}, Estimated: [2]bool{false, estimated}, FirstNS: 1}
	}
	templates := []*Template{
		tpl("info", "stage ingest finished", 0, 4000, true), // a long tail of info, counts blown up by the sample weight
		tpl("info", "stage dedupe finished", 0, 3000, true),
		tpl("warn", "license check failed", 0, 1, false), // one line, the cause
		tpl("info", "request ok", 9000, 9000, true),
	}
	// The baseline of the low levels was sampled: an info template missing from it is "unseen", and
	// the single new warning comes first whatever the line counts say.
	ranked := RankWith(templates, [2]float64{1200, 600}, RankOptions{BaselineUnread: [2]bool{true, false}})
	got := []string{}
	for _, r := range ranked {
		got = append(got, r.Change+" "+r.Text())
	}
	want := []string{"new license check failed", "unseen stage ingest finished", "unseen stage dedupe finished", "steady request ok"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ranked: got %q, want %q", got, want)
	}
}

// A long line of short numbers used to cost a pass over everything before each number, and a
// long line of words was cut to MaxTokens only after all of it had been kept.
func TestParseWorkDoesNotGrowWithTheLineBeforeEachToken(t *testing.T) {
	var tokens []Token
	numbers := strings.Repeat("1 ", 100000)
	allocs := testing.AllocsPerRun(1, func() { tokens = Parse(numbers) })
	if len(tokens) != 1 || !tokens[0].Wild {
		t.Fatalf("numbers: %d tokens", len(tokens))
	}
	// The old code allocated twice per number; what is left does not depend on the line's length.
	if allocs > 16 {
		t.Fatalf("numbers: %.0f allocations for one line", allocs)
	}
	words := strings.Repeat("alpha beta ", 100000)
	allocs = testing.AllocsPerRun(1, func() { tokens = Parse(words) })
	if len(tokens) != MaxTokens || allocs > 16 {
		t.Fatalf("words: %d tokens, %.0f allocations", len(tokens), allocs)
	}
	// White space inside a key phrase is as immaterial as before.
	if got := Display(Parse("worker exited   with \t code 137")); got != "worker exited with code 137" {
		t.Fatalf("exit code: %q", got)
	}
}

// Finding where a statement starts and ends used to rescan the rest of the line for every verb and
// every separator. At this length that is hours of work; done in one pass it is milliseconds.
func TestSQLBoundsStayLinearOnLongLines(t *testing.T) {
	verbs := strings.Repeat("select ", 200000)
	if got := Parse(verbs); len(got) != MaxTokens || got[0].Wild {
		t.Fatalf("verbs without FROM: %d tokens, first %+v", len(got), got[0])
	}
	separators := "slow query: SELECT a FROM t" + strings.Repeat(": x", 200000) + " WHERE y = 1: done"
	if got, want := Display(Parse(separators)), "slow query: SELECT <*>: done"; got != want {
		t.Fatalf("separators: got %q, want %q", got, want)
	}
}
