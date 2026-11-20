package agenttools

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logeval"
	"picus/internal/logpattern"
	"picus/internal/telemetry"
)

func TestLogOverviewTailsThroughTelemetry(t *testing.T) {
	const normalLines = 30_000
	const service = "worker"
	const prefix = "worker recovering queued requests while the scheduler waits for capacity and checks pending work across healthy nodes in the active region before dispatching the next batch to available background workers " +
		"zone=west region=coast shard=green pool=jobs cluster=main queue=tasks "
	const blocked = "lease owner changed blocked"
	const millisecondTime = "2006-01-02T15:04:05.000Z07:00"
	fault := logpattern.Span{Start: evalEnd.Add(-30 * time.Minute), End: evalEnd}
	baseline := logpattern.Span{Start: fault.Start.Add(-time.Hour), End: fault.Start.Add(-30 * time.Minute)}
	args := []byte(fmt.Sprintf(`{"services":[%q],"start":%q,"end":%q,"baseline_start":%q,"baseline_end":%q}`,
		service, fault.Start.Format(time.RFC3339), fault.End.Format(time.RFC3339),
		baseline.Start.Format(time.RFC3339), baseline.End.Format(time.RFC3339)))
	lineText := func(at time.Time, tail string) string {
		return at.UTC().Format(millisecondTime) + " WARN " + prefix + tail
	}
	for _, tail := range []string{"q-0 retry scheduled", blocked} {
		if tokens := len(logpattern.Parse(lineText(fault.Start, tail))); tokens != logpattern.MaxTokens {
			t.Fatalf("fixture with tail %q parsed as %d tokens, want %d", tail, tokens, logpattern.MaxTokens)
		}
	}
	for _, tc := range []struct {
		name          string
		faultTails    int
		baselineTails int
		failBaseline  bool
		tailPrefix    string
		wantSummary   string
		absentSummary []string
	}{
		{name: "confirmed absent", faultTails: 1, tailPrefix: "基线未见：", wantSummary: "基线未见 1 条",
			absentSummary: []string{"基线未知", "待查"}},
		{name: "baseline count failed", faultTails: 1, failBaseline: true, tailPrefix: "基线未知：", wantSummary: "基线未知 1 条",
			absentSummary: []string{"基线未见", "待查"}},
		{name: "matched baseline with one unshown tail", faultTails: 4, baselineTails: 2, wantSummary: "未展示待查 1 行",
			absentSummary: []string{"基线未见", "基线未知"}},
		{name: "steady flood", absentSummary: []string{"刷屏尾部"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := make([]logeval.Line, 0, 2*normalLines+tc.faultTails+tc.baselineTails)
			add := func(at time.Time, tail string) {
				lines = append(lines, logeval.Line{NS: at.UnixNano(), Service: service, Level: "warn", Text: lineText(at, tail)})
			}
			for _, span := range []logpattern.Span{fault, baseline} {
				for i := range normalLines {
					at := span.Start.Add(span.End.Sub(span.Start) * time.Duration(i+1) / (normalLines + 1))
					add(at, fmt.Sprintf("q-%d retry scheduled", i))
				}
			}
			// Mid-minute tails stay outside the sampling edges.
			tailTime := func(start time.Time, i int) time.Time {
				return start.Add(time.Duration(i+6)*time.Minute + 30*time.Second)
			}
			for i := range tc.faultTails {
				add(tailTime(fault.Start, i), blocked)
			}
			for i := range tc.baselineTails {
				add(tailTime(baseline.Start, i), blocked)
			}

			loki := logeval.NewLoki(lines, nil)
			var handler http.Handler = loki
			var failed atomic.Bool
			if tc.failBaseline {
				baselineEnd := strconv.FormatInt(baseline.End.UnixNano(), 10)
				handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					params := r.URL.Query()
					query := params.Get("query")
					if r.URL.Path == "/loki/api/v1/query" && params.Get("time") == baselineEnd &&
						strings.Contains(query, "|~") && strings.Contains(query, "lease") {
						failed.Store(true)
						http.Error(w, "tail baseline count failed", http.StatusInternalServerError)
						return
					}
					loki.ServeHTTP(w, r)
				})
			}
			server := httptest.NewServer(handler)
			defer server.Close()
			tm := telemetry.New(config.Config{Components: []config.Component{{Name: "Loki", URL: server.URL}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			tools := Builtin(httpapi.ReadOnly(tm), nil, func() time.Time { return fault.End })
			res, err := toolNamed(t, tools, "log_overview").Run(t.Context(), viewer, args)
			if err != nil {
				t.Fatal(err)
			}
			if tc.failBaseline && !failed.Load() {
				t.Fatal("no tail baseline count request was intercepted")
			}
			if tc.faultTails == 0 {
				if !strings.Contains(res.Conclusion, "无异常") {
					t.Errorf("conclusion = %q, want a steady conclusion (summary: %q)", res.Conclusion, res.Summary)
				}
			} else if res.Conclusion != "" || !strings.Contains(res.Summary, tc.wantSummary) {
				t.Errorf("conclusion = %q, summary = %q, want no conclusion and summary containing %q", res.Conclusion, res.Summary, tc.wantSummary)
			}
			for _, absent := range tc.absentSummary {
				if strings.Contains(res.Summary, absent) {
					t.Errorf("summary %q should omit %q", res.Summary, absent)
				}
			}
			if tc.failBaseline && !PartialScan(res.Summary) {
				t.Errorf("summary = %q, want PartialScan", res.Summary)
			}

			var out logOverviewOutput
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Scan.Peeled) == 0 || out.Scan.Peeled[0].Window != "fault" {
				t.Fatalf("missing first fault bucket: %+v", out.Scan)
			}
			bucket := out.Scan.Peeled[0]
			if want := min(3, tc.faultTails); len(bucket.Tails) != want {
				t.Fatalf("fault bucket has %d tails, want %d: %+v", len(bucket.Tails), want, bucket)
			}
			for i, tail := range bucket.Tails {
				_, text, _ := strings.Cut(tail, " ")
				if want := tc.tailPrefix + lineText(tailTime(fault.Start, i), blocked); text != want {
					t.Errorf("tail %d = %q, want %q", i, text, want)
				}
			}
			if tc.faultTails > len(bucket.Tails) && (bucket.TailLines != tc.faultTails || bucket.TailLogQL == "") {
				t.Errorf("tail_lines = %d, tail_logql = %q, want %d lines and a follow-up query", bucket.TailLines, bucket.TailLogQL, tc.faultTails)
			}
			if tc.failBaseline && !strings.Contains(strings.Join(out.BlindSpots, "\n"), "基线计数没有完成") {
				t.Errorf("missing baseline count blind spot: %v", out.BlindSpots)
			}
		})
	}
}
