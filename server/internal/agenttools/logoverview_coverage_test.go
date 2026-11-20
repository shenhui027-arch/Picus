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
		"tails":[{"ns":"%d","line":%q},{"ns":"%d","line":%q}]}]}}`,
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
	if !strings.HasSuffix(tails[0], " "+firstLine) {
		t.Errorf("first tail = %q, want %q", tails[0], firstLine)
	}
	_, clipped, _ := strings.Cut(tails[1], " ")
	head, end, cut := strings.Cut(clipped, " … ")
	if !cut || len([]rune(head)) != 80 || len([]rune(end)) != 300 ||
		!strings.HasPrefix(head, "worker ") || !strings.HasSuffix(end, lastWords) || strings.Contains(clipped, "\n") {
		t.Errorf("long tail = %q, want a bounded single line with its head and unique ending", clipped)
	}
	if !strings.Contains(strings.Join(out.BlindSpots, "\n"), "只有结尾不同的原文") {
		t.Errorf("missing tails blind spot: %v", out.BlindSpots)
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
