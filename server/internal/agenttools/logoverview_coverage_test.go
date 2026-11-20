package agenttools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLogOverviewCoverage(t *testing.T) {
	const route = "GET /api/v1/telemetry/logs/overview"
	const args = `{"services":["checkout"],"start":"2026-11-13T09:30:00+08:00","end":"2026-11-13T10:00:00+08:00","baseline_start":"2026-11-13T08:30:00+08:00","baseline_end":"2026-11-13T09:30:00+08:00"}`
	faultScan := fmt.Sprintf(`{"severe_complete":false,"fault_severe_complete":false,"baseline_severe_complete":true,
		"limits_hit":["timeout"],"gaps":[{"window":"fault","levels":"warn_plus","start":%d,"end":%d,"reason":"failed"}]}`,
		testNow.Add(-20*time.Minute).Unix(), testNow.Add(-10*time.Minute).Unix())
	baselineScan := fmt.Sprintf(`{"severe_complete":false,"fault_severe_complete":true,"baseline_severe_complete":false,
		"gaps":[{"window":"baseline","levels":"warn_plus","start":%d,"end":%d,"reason":"partial"}]}`,
		testNow.Add(-time.Hour).Unix(), testNow.Add(-30*time.Minute).Unix())
	const completeScan = `{"severe_complete":true,"fault_severe_complete":true,"baseline_severe_complete":true,"gaps":[]}`
	faultCoverage := logCoverage{Status: "partial", Fault: "partial", Baseline: "complete", Missing: []logGap{{
		Window: "fault", Levels: "warn_plus", Start: "2026-11-13T09:40:00+08:00", End: "2026-11-13T09:50:00+08:00", Reason: "failed",
	}}}
	baselineCoverage := logCoverage{Status: "partial", Fault: "complete", Baseline: "partial", Missing: []logGap{{
		Window: "baseline", Levels: "warn_plus", Start: "2026-11-13T09:00:00+08:00", End: "2026-11-13T09:30:00+08:00", Reason: "partial",
	}}}
	completeCoverage := logCoverage{Status: "complete", Fault: "complete", Baseline: "complete"}
	for _, tc := range []struct {
		name        string
		scan        string
		want        logCoverage
		emptyFault  bool
		verdictsOff bool
	}{
		{name: "fault query timed out", scan: faultScan, want: faultCoverage},
		{name: "baseline only partly read", scan: baselineScan, want: baselineCoverage},
		{name: "complete and steady", scan: completeScan, want: completeCoverage},
		{name: "no lines counted in a partial fault window", scan: faultScan, want: faultCoverage, emptyFault: true},
		{name: "fault query timed out with verdicts off", scan: faultScan, want: faultCoverage, verdictsOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := `{"severe":3,"other":20}`
			templates := `[{"id":"T-111111","change":"steady","level":"error","count":3,"baseline_count":6,"template":"connection reset"},
				{"id":"T-222222","change":"steady","level":"info","count":20,"baseline_count":40,"template":"request completed"}]`
			if tc.emptyFault {
				lines = `{"severe":0,"other":0}`
				templates = `[{"id":"T-111111","change":"unread","level":"error","baseline_count":6,"template":"connection reset"}]`
			}
			f := newFake(map[string]reply{
				route: ok(fmt.Sprintf(`{"lines":{"fault":%s,"baseline":{"severe":6,"other":40}},"templates":%s,"scan":%s}`,
					lines, templates, tc.scan)),
			})
			res, err := runWith(t, f, Verdicts{Off: tc.verdictsOff}, "log_overview", args)
			if err != nil {
				t.Fatal(err)
			}
			var out logOverviewOutput
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatalf("decode log overview: %v", err)
			}
			if !reflect.DeepEqual(out.Coverage, tc.want) {
				t.Errorf("coverage = %+v, want %+v", out.Coverage, tc.want)
			}
			if tc.want.Status == "complete" {
				if !strings.Contains(res.Conclusion, "无异常") || PartialScan(res.Summary) {
					t.Errorf("complete overview: conclusion = %q, summary = %q", res.Conclusion, res.Summary)
				}
			} else if res.Conclusion != "" || !PartialScan(res.Summary) || NoData(res.Summary) {
				t.Errorf("partial overview: conclusion = %q, summary = %q", res.Conclusion, res.Summary)
			}
		})
	}
}

func TestLogOverviewPeeledTails(t *testing.T) {
	const route = "GET /api/v1/telemetry/logs/overview"
	const args = `{"services":["checkout"],"start":"2026-11-13T09:30:00+08:00","end":"2026-11-13T10:00:00+08:00","baseline_start":"2026-11-13T08:30:00+08:00","baseline_end":"2026-11-13T09:30:00+08:00"}`
	const firstLine = "retry stopped"
	const lastWords = "lease owner changed blocked"
	at := testNow.Add(-15 * time.Minute)
	longLine := "worker " + strings.Repeat("队列重试 ", 100) + "\n" + lastWords
	body := fmt.Sprintf(`{"lines":{"fault":{"severe":30000}},"scan":{"severe_complete":true,"fault_severe_complete":true,"baseline_severe_complete":true,
		"peeled":[{"window":"fault","service":"checkout","anchor":"worker","lines":30000,"content":"complete",
		"tails":[{"ns":"%d","line":%q,"baseline":0},{"ns":"%d","line":%q,"baseline":null}]}]}}`,
		at.UnixNano(), firstLine, at.Add(time.Second).UnixNano(), longLine)
	res, err := runWith(t, newFake(map[string]reply{route: ok(body)}), Verdicts{}, "log_overview", args)
	if err != nil {
		t.Fatal(err)
	}
	var out logOverviewOutput
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Scan.Peeled) != 1 || len(out.Scan.Peeled[0].Tails) != 2 {
		t.Fatalf("peeled = %+v, want one bucket with two tails", out.Scan.Peeled)
	}
	tails := out.Scan.Peeled[0].Tails
	for i, tail := range tails {
		stamp, _, _ := strings.Cut(tail, " ")
		want := at.Add(time.Duration(i) * time.Second)
		if got, err := time.Parse(time.RFC3339, stamp); err != nil || !got.Equal(want) {
			t.Errorf("tail timestamp = %q, want %v", stamp, want)
		}
	}
	if !strings.HasSuffix(tails[0], " 基线未见："+firstLine) {
		t.Errorf("first tail = %q, want %q", tails[0], firstLine)
	}
	_, clipped, _ := strings.Cut(tails[1], " ")
	clipped, marked := strings.CutPrefix(clipped, "基线未知：")
	head, end, cut := strings.Cut(clipped, " … ")
	if !marked || !cut || len([]rune(head)) != 80 || len([]rune(end)) != 300 ||
		!strings.HasPrefix(head, "worker ") || !strings.HasSuffix(end, lastWords) || strings.Contains(clipped, "\n") {
		t.Errorf("long tail = %q, want a bounded single line with its head and unique ending", clipped)
	}
	if !strings.Contains(strings.Join(out.BlindSpots, "\n"), "只有结尾不同的原文") {
		t.Errorf("missing tails blind spot: %v", out.BlindSpots)
	}
}

func TestLogOverviewTailsVerdict(t *testing.T) {
	const route = "GET /api/v1/telemetry/logs/overview"
	const args = `{"services":["checkout"],"start":"2026-11-13T09:30:00+08:00","end":"2026-11-13T10:00:00+08:00","baseline_start":"2026-11-13T09:00:00+08:00","baseline_end":"2026-11-13T09:30:00+08:00"}`
	const query = `{service_name="checkout"} |= "worker" !~ "retry scheduled$"`
	const line = "worker lease owner changed blocked"
	at := testNow.Add(-15 * time.Minute)
	var zero int64
	existing := int64(4)
	for _, tc := range []struct {
		name        string
		window      string
		baselines   []*int64
		tailLines   int
		tailSummary string
		partial     bool
		wantPartial bool
	}{
		{name: "new tail", window: "fault", baselines: []*int64{&zero}, tailLines: 1, tailSummary: "基线未见 1 条"},
		{name: "unknown tail", window: "fault", baselines: []*int64{nil}, tailLines: 1, tailSummary: "基线未知 1 条"},
		{name: "existing tail", window: "fault", baselines: []*int64{&existing}, tailLines: 1},
		{name: "no tails", window: "fault"},
		{name: "unshown tails", window: "fault", baselines: []*int64{&existing, &existing, &existing}, tailLines: 7, tailSummary: "未展示待查 4 行"},
		{name: "mixed tails", window: "fault", baselines: []*int64{nil, &zero, nil}, tailLines: 8, tailSummary: "基线未见 1 条，基线未知 2 条，未展示待查 5 行"},
		{name: "baseline window tail", window: "baseline", baselines: []*int64{nil}, tailLines: 3},
		{name: "new tail with partial coverage", window: "fault", baselines: []*int64{&zero}, tailLines: 1, tailSummary: "基线未见 1 条", partial: true},
		{name: "unknown and unshown tails with partial coverage", window: "fault", baselines: []*int64{nil}, tailLines: 3,
			tailSummary: "基线未知 1 条，未展示待查 2 行", partial: true, wantPartial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resp logRouteOverview
			resp.Lines.Fault.Severe, resp.Lines.Baseline.Severe = 30000, 30000
			resp.Templates = []logRouteTemplate{{
				ID: "T-111111", Change: "steady", Level: "warn", Service: "checkout",
				Template: "worker retry scheduled", Count: 30000, BaselineCount: 30000,
			}}
			complete := !tc.partial
			resp.Scan.SevereComplete, resp.Scan.FaultSevereComplete, resp.Scan.BaselineSevereComplete = complete, &complete, true
			bucket := logRoutePeeled{
				Window: tc.window, Service: "checkout", Anchor: "worker", Content: "complete", Lines: 30000,
				TailLines: int64(tc.tailLines),
			}
			if len(tc.baselines) > 0 {
				bucket.TailQuery = query
			}
			for i, baseline := range tc.baselines {
				bucket.Tails = append(bucket.Tails, logRouteSample{
					NS: fmt.Sprint(at.Add(time.Duration(i) * time.Second).UnixNano()), Line: line, Baseline: baseline,
				})
			}
			resp.Scan.Peeled = []logRoutePeeled{bucket}
			body, err := json.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			res, err := runWith(t, newFake(map[string]reply{route: ok(string(body))}), Verdicts{}, "log_overview", args)
			if err != nil {
				t.Fatal(err)
			}
			if tc.tailSummary != "" {
				wantSuffix := "；刷屏尾部：" + tc.tailSummary + "（scan.peeled）"
				if res.Conclusion != "" || !strings.HasSuffix(res.Summary, wantSuffix) {
					t.Errorf("conclusion = %q, summary = %q, want no conclusion and summary suffix %q", res.Conclusion, res.Summary, wantSuffix)
				}
			} else if !strings.Contains(res.Conclusion, "无异常") || strings.Contains(res.Summary, "刷屏尾部") {
				t.Errorf("conclusion = %q, summary = %q, want a steady conclusion", res.Conclusion, res.Summary)
			}
			if partial := PartialScan(res.Summary); partial != tc.wantPartial {
				t.Errorf("PartialScan(%q) = %t, want %t", res.Summary, partial, tc.wantPartial)
			}
			var out logOverviewOutput
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Scan.Peeled) != 1 || len(out.Scan.Peeled[0].Tails) != len(tc.baselines) {
				t.Fatalf("peeled = %+v, want one bucket with %d tails", out.Scan.Peeled, len(tc.baselines))
			}
			got := out.Scan.Peeled[0]
			if tc.tailLines > len(tc.baselines) {
				if got.TailLines != tc.tailLines || got.TailLogQL != query {
					t.Errorf("follow-up fields = %+v, want %d tails and %q", got, tc.tailLines, query)
				}
			} else if got.TailLines != 0 || got.TailLogQL != "" {
				t.Errorf("unexpected follow-up fields: %+v", got)
			}
			for i, baseline := range tc.baselines {
				wantLine := line
				switch {
				case baseline == nil:
					wantLine = "基线未知：" + line
				case *baseline == 0:
					wantLine = "基线未见：" + line
				}
				wantTime := at.Add(time.Duration(i) * time.Second)
				stamp, text, _ := strings.Cut(got.Tails[i], " ")
				if ts, err := time.Parse(time.RFC3339, stamp); err != nil || !ts.Equal(wantTime) || text != wantLine {
					t.Errorf("tail = %q, want timestamp %v and %q", got.Tails[i], wantTime, wantLine)
				}
			}
		})
	}
}

func TestLogOverviewTailsFit(t *testing.T) {
	const route = "GET /api/v1/telemetry/logs/overview"
	const args = `{"services":["checkout"],"start":"2026-11-13T09:30:00+08:00","end":"2026-11-13T10:00:00+08:00","baseline_start":"2026-11-13T09:00:00+08:00","baseline_end":"2026-11-13T09:30:00+08:00"}`
	const query = `{service_name="checkout"} |= "worker" !~ "retry scheduled$"`
	const ending = "lease owner changed blocked"
	lastRunes := strings.Repeat("队", 160-len(ending)) + ending
	line := "worker " + strings.Repeat("队", 1800) + lastRunes
	for _, tc := range []struct {
		name      string
		buckets   int
		longQuery bool
		omitted   int
	}{
		{name: "keeps shortened tails", buckets: 3},
		{name: "omits tails and exposes query", buckets: 6, omitted: 3},
		{name: "omits oversized queries", buckets: 6, omitted: 3, longQuery: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resp logRouteOverview
			resp.Lines.Fault.Severe, resp.Lines.Baseline.Severe = 30000, 30000
			resp.Scan.SevereComplete, resp.Scan.BaselineSevereComplete = true, true
			bucket := logRoutePeeled{
				Window: "fault", Service: "checkout", Anchor: "worker", Content: "complete", Lines: 5000,
				TailLines: 3, TailQuery: query,
			}
			if tc.longQuery {
				bucket.TailLines = 7
				bucket.TailQuery += ` != "` + strings.Repeat("x", 1600) + `"`
			}
			var zero int64
			for i, baseline := range []*int64{&zero, nil, &zero} {
				at := testNow.Add(-15*time.Minute + time.Duration(i)*time.Second)
				bucket.Tails = append(bucket.Tails, logRouteSample{NS: fmt.Sprint(at.UnixNano()), Line: line, Baseline: baseline})
			}
			for range tc.buckets {
				resp.Scan.Peeled = append(resp.Scan.Peeled, bucket)
			}
			body, err := json.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			res, err := runWith(t, newFake(map[string]reply{route: ok(string(body))}), Verdicts{}, "log_overview", args)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Content) > 8000 {
				t.Errorf("output is %d bytes, want at most 8000", len(res.Content))
			}
			var out logOverviewOutput
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Scan.Peeled) != tc.buckets {
				t.Fatalf("got %d peeled buckets, want %d", len(out.Scan.Peeled), tc.buckets)
			}
			for _, got := range out.Scan.Peeled {
				if got.TailsOmitted != tc.omitted || len(got.Tails) != 3-tc.omitted {
					t.Errorf("got %d tails and %d omitted, want %d omitted", len(got.Tails), got.TailsOmitted, tc.omitted)
				}
				for j, tail := range got.Tails {
					_, text, _ := strings.Cut(tail, " ")
					prefix := "基线未见："
					if j == 1 {
						prefix = "基线未知："
					}
					if text != prefix+"…"+lastRunes {
						t.Errorf("shortened tail = %q", tail)
					}
				}
				if tc.longQuery {
					if got.TailLogQL != "" || got.TailLines != 7 {
						t.Error("oversized query should be omitted while keeping the count")
					}
				} else if tc.omitted > 0 && got.TailLogQL != query {
					t.Errorf("tail query = %q, want %q", got.TailLogQL, query)
				}
			}
			blind := strings.Join(out.BlindSpots, "\n")
			if tc.omitted > 0 && !strings.Contains(blind, "省略了 tails") {
				t.Errorf("missing omission note: %s", blind)
			}
			if tc.longQuery && !strings.Contains(blind, "tail_logql 过长已省略") {
				t.Errorf("missing oversized query note: %s", blind)
			}
			if tc.longQuery && !strings.Contains(res.Summary, "未展示待查 24 行") {
				t.Errorf("summary = %q, want 24 unshown lines across six buckets", res.Summary)
			}
		})
	}
}

func TestLogOverviewPeeledContentCoverage(t *testing.T) {
	const route = "GET /api/v1/telemetry/logs/overview"
	const args = `{"services":["checkout"],"start":"2026-11-13T09:30:00+08:00","end":"2026-11-13T10:00:00+08:00","baseline_start":"2026-11-13T08:30:00+08:00","baseline_end":"2026-11-13T09:30:00+08:00"}`
	const query = `{service_name="checkout"} |= "x"`
	for _, tc := range []struct {
		name      string
		content   string
		status    string
		blindSpot string
	}{
		{name: "partial", content: "partial", status: "partial", blindSpot: "刷屏模板的内容没有读全"},
		{name: "complete", content: "complete", status: "complete", blindSpot: "含同一短语但结构不同的行已另外逐行读出"},
		{name: "legacy route", status: "complete", blindSpot: "同一个服务里含有同一短语的其他日志也会被一起排除"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gaps string
			if tc.content == "partial" {
				gaps = fmt.Sprintf(`, "gaps":[{"window":"fault","levels":"warn_plus","start":%d,"end":%d,"reason":"partial"}]`,
					testNow.Add(-30*time.Minute).Unix(), testNow.Unix())
			}
			peeledFields := ""
			if tc.content != "" {
				peeledFields = fmt.Sprintf(`,"content":%q,"unshaped":3,"query":%q`, tc.content, query)
			}
			complete := tc.status == "complete"
			body := fmt.Sprintf(`{"lines":{"fault":{"severe":30000}},"scan":{"severe_complete":%t,"fault_severe_complete":%t,"baseline_severe_complete":true,"peeled":[{"window":"fault","service":"checkout","anchor":"x","lines":30000%s}]%s}}`,
				complete, complete, peeledFields, gaps)
			f := newFake(map[string]reply{route: ok(body)})
			res, err := runWith(t, f, Verdicts{}, "log_overview", args)
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				Scan struct {
					Peeled []map[string]any `json:"peeled"`
				} `json:"scan"`
				Coverage   logCoverage `json:"coverage"`
				BlindSpots []string    `json:"blind_spots"`
			}
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatal(err)
			}
			if out.Coverage.Status != tc.status || !strings.Contains(strings.Join(out.BlindSpots, "\n"), tc.blindSpot) {
				t.Errorf("coverage = %+v, blind spots = %v", out.Coverage, out.BlindSpots)
			}
			if len(out.Scan.Peeled) != 1 {
				t.Fatalf("peeled = %v, want one bucket", out.Scan.Peeled)
			}
			peeled := out.Scan.Peeled[0]
			if tc.content != "" && peeled["unshaped"] != float64(3) {
				t.Errorf("unshaped = %v, want 3", peeled["unshaped"])
			}
			if tc.content == "partial" {
				if peeled["content"] != "partial" || peeled["logql"] != query {
					t.Errorf("peeled = %v, want partial content and query %q", peeled, query)
				}
			} else {
				_, hasContent := peeled["content"]
				_, hasLogQL := peeled["logql"]
				if hasContent || hasLogQL || (tc.content == "" && len(peeled) != 4) {
					t.Errorf("unexpected fields in peeled bucket: %v", peeled)
				}
			}
		})
	}
}
