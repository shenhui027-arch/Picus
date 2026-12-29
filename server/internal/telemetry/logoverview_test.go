package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/logeval"
	"picus/internal/logpattern"
)

func TestLogOverviewDrillsIntoEntryServiceWithinOriginalStream(t *testing.T) {
	const selector = `{job="fixture"}`
	const message = "request to upstream failed"
	// The same message also occurs on an entry without a service. Loki
	// returns the service on each named entry, but only job indexes these streams.
	services := []string{"row-alpha", "row-beta", ""}
	var rows []logeval.Line
	for i, service := range services {
		ns := fixedNow.Add(-time.Minute).UnixNano() + int64(i)
		// The level filter drops the frames, so recovery must keep the service scope too.
		rows = append(rows,
			logeval.Line{NS: ns, Service: service, Level: "error", Text: message},
			logeval.Line{NS: ns + int64(time.Second), Service: service, Level: "info", Text: "  at worker-" + service},
		)
	}
	backend := logeval.NewLoki(rows, map[string]string{"job": "fixture"})
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loki/api/v1/labels" {
			fmt.Fprint(w, `{"status":"success","data":["service_name","job"]}`)
			return
		}
		if r.URL.Path == "/loki/api/v1/query_range" && logSampleSelector(r.URL.Query().Get("query")) != selector {
			// A metadata-only service inside the stream selector matches no streams.
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"streams","result":[]}}`)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer loki.Close()
	m := newModule("", loki.URL, "")
	rec := call(m.logOverview, "/?query="+url.QueryEscape(selector)+rangeQuery+"&baseline=1789990000-1789993600")
	var overview logOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil || len(overview.Templates) != len(services) {
		t.Fatalf("overview: %s, %v", rec.Body.String(), err)
	}
	for _, group := range overview.Templates {
		rec := call(m.logSamples, "/?query="+url.QueryEscape(group.Query)+"&template="+url.QueryEscape(group.Template)+rangeQuery)
		var samples logSamplesBody
		if err := json.Unmarshal(rec.Body.Bytes(), &samples); err != nil || len(samples.Items) != 1 ||
			samples.Items[0].Service != group.Service || samples.Items[0].Line != message+"\n  at worker-"+group.Service {
			t.Errorf("drill-down %q: %s, %v", group.Query, rec.Body.String(), err)
		}
	}
}

// The baseline holds twenty lines of one error; the read of the fault window fails. Not having
// read the error there is not the error being gone, and its zero is not a count.
func TestLogOverviewDoesNotCallGoneWhatItCouldNotRead(t *testing.T) {
	const faultStart, baselineStart = 1790000000, 1789990000
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		severe := strings.Contains(q.Get("query"), `detected_level=~"`+severeLevels+`"`)
		switch {
		case r.URL.Path == "/loki/api/v1/query":
			result := `[]`
			if severe {
				result = `[{"metric":{},"value":[1790003600,"20"]}]`
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
		case q.Get("start") == strconv.FormatInt(faultStart*1e9, 10):
			w.WriteHeader(http.StatusBadGateway)
		default:
			var values []string
			for i := 0; severe && i < 20; i++ {
				values = append(values, fmt.Sprintf(`["%d","deadlock found on order %d"]`, int64(baselineStart+i)*1e9, 1000+i))
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"service_name":"pay","detected_level":"error"},"values":[%s]}]}}`,
				strings.Join(values, ","))
		}
	}))
	defer loki.Close()
	m := newModule(closedServerURL(), loki.URL, closedServerURL())
	rec := call(m.logOverview, "/x?query="+url.QueryEscape(`{app="shop"}`)+rangeQuery+fmt.Sprintf("&baseline=%d-%d", baselineStart, baselineStart+3600))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	templates, _ := body["templates"].([]any)
	if len(templates) != 1 {
		t.Fatalf("templates: %s", rec.Body.String())
	}
	got := templates[0].(map[string]any)
	if got["change"] != "unread" || got["count"] != float64(0) || got["estimated"] != true || got["baseline_count"] != float64(20) {
		t.Fatalf("template: %v", got)
	}
	scan, _ := body["scan"].(map[string]any)
	if scan["fault_severe_complete"] != false || scan["baseline_severe_complete"] != true {
		t.Fatalf("window completeness: %v", scan)
	}
	gaps, _ := scan["gaps"].([]any)
	faultGap := false
	for _, item := range gaps {
		gap := item.(map[string]any)
		if gap["window"] != "fault" || gap["levels"] != "warn_plus" {
			continue
		}
		start, startOK := gap["start"].(float64)
		end, endOK := gap["end"].(float64)
		if !startOK || !endOK || start < faultStart || end > faultStart+3600 || start >= end || gap["reason"] != "partial" {
			t.Errorf("fault gap: %v", gap)
		}
		faultGap = true
	}
	if !faultGap {
		t.Errorf("missing fault warn_plus gap: %v", gaps)
	}
}

// An OTLP log sent with severityText but no severityNumber reaches Loki with detected_level
// "unknown" and the text in severity_text; it is still an error, in any case or common spelling.
func TestLogOverviewClassesLinesBySeverityText(t *testing.T) {
	var lines []logeval.Line
	for i := range 5 {
		lines = append(lines, logeval.Line{NS: int64(1790001000+i) * 1e9, Service: "pay", Text: fmt.Sprintf("order %d settled", i)})
	}
	loki := httptest.NewServer(logeval.NewLoki(lines, map[string]string{"severity_text": "Err"}))
	defer loki.Close()
	m := newModule(closedServerURL(), loki.URL, closedServerURL())
	rec := call(m.logOverview, "/x?query="+url.QueryEscape(`{service_name="pay"}`)+rangeQuery+"&baseline=1789990000-1789993600")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	fault := body["lines"].(map[string]any)["fault"].(map[string]any)
	if fault["severe"] != float64(5) || fault["other"] != float64(0) {
		t.Fatalf("fault lines: %v", fault)
	}
	templates, _ := body["templates"].([]any)
	if len(templates) != 1 || templates[0].(map[string]any)["level"] != "error" {
		t.Fatalf("templates: %v", templates)
	}
	// The drill-down query does not repeat the service the selector already names.
	if query := templates[0].(map[string]any)["query"].(string); !strings.HasPrefix(query, `{service_name="pay"} `) {
		t.Fatalf("drill-down query: %s", query)
	}
}

func TestLogOverviewPeelKeepsUnsampledContent(t *testing.T) {
	const normalLines = 30_000
	const blocked = "worker recovering queue blocked after lease owner changed"
	const stalled = "worker recovering queue stalled on shard alpha"
	const millisecondTime = "2006-01-02T15:04:05.000Z07:00"
	fault := timeRange{time.Unix(1790000000, 0), time.Unix(1790003600, 0)}
	baseline := time.Unix(1789990000, 0)
	seventhMinute := fault.start.Add(6 * time.Minute)
	middle := seventhMinute.Add(30 * time.Second)
	n := min(maxPeelSlices, int(fault.end.Sub(fault.start).Minutes()))
	slice := overviewSlice(fault, int(middle.Sub(fault.start)*time.Duration(n)/fault.end.Sub(fault.start)), n)
	for _, tc := range []struct {
		name     string
		message  string
		residual int
		unshaped int64
		jsonLine bool
		complete bool
	}{
		{name: "plain text keeps a rare line", message: blocked, residual: 1, unshaped: 1, complete: true},
		{name: "JSON needs a follow-up", message: blocked, residual: 1, unshaped: normalLines + 1, jsonLine: true},
		{name: "large residual is sampled", message: stalled, residual: 2_500, unshaped: 2_500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines []logeval.Line
			add := func(at time.Time, message string) string {
				raw := at.UTC().Format(millisecondTime) + " WARN " + message
				if tc.jsonLine {
					raw = fmt.Sprintf(`{"level":"warn","msg":%q}`, message)
				}
				lines = append(lines, logeval.Line{NS: at.UnixNano(), Service: "worker", Level: "warn", Text: raw})
				return raw
			}
			var minuteLines, before, after int
			for i := range normalLines {
				at := fault.start.Add(time.Hour * time.Duration(i+1) / (normalLines + 1))
				add(at, fmt.Sprintf("worker recovering queue q-%d", i))
				if !at.Before(seventhMinute) && at.Before(seventhMinute.Add(time.Minute)) {
					minuteLines++
				}
				if !at.Before(slice.start) && at.Before(middle) {
					before++
				}
				if at.After(middle) && at.Before(slice.end) {
					after++
				}
			}
			if minuteLines <= 2*peelSliceLines || before <= peelSliceLines || after <= peelSliceLines {
				t.Fatalf("rare line can enter the peel sample: minute=%d, before=%d, after=%d", minuteLines, before, after)
			}
			for i := range 200 {
				add(baseline.Add(time.Duration(i+1)*time.Second), fmt.Sprintf("worker recovering queue q-%d", i))
			}
			var rare string
			if tc.residual == 1 {
				rare = add(middle, tc.message)
			} else {
				// Keep the residual within the middle of each minute, away from either sampling edge.
				for i := range tc.residual {
					at := fault.start.Add(time.Duration(i%60)*time.Minute + 30*time.Second + time.Duration(i/60)*time.Millisecond)
					add(at, tc.message)
				}
			}
			loki := httptest.NewServer(logeval.NewLoki(lines, nil))
			defer loki.Close()
			m := newModule(closedServerURL(), loki.URL, closedServerURL())
			rec := call(m.logOverview, "/x?query="+url.QueryEscape(`{service_name="worker"}`)+rangeQuery+"&baseline=1789990000-1789993600")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var body logOverview
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Scan.FaultSevereComplete != tc.complete {
				t.Fatalf("fault_severe_complete = %t, want %t; scan = %+v", body.Scan.FaultSevereComplete, tc.complete, body.Scan)
			}
			if len(body.Scan.Peeled) != 1 {
				t.Fatalf("peeled = %+v, want one bucket", body.Scan.Peeled)
			}
			peeled := body.Scan.Peeled[0]
			if peeled.Window != "fault" || peeled.Service != "worker" || peeled.Lines != int64(normalLines+tc.residual) || peeled.Unshaped != tc.unshaped {
				t.Fatalf("peeled = %+v, want fault worker with %d lines and %d unshaped", peeled, normalLines+tc.residual, tc.unshaped)
			}
			if tc.complete {
				if peeled.Content != "complete" || peeled.Query != "" {
					t.Fatalf("peeled = %+v, want complete with no follow-up query", peeled)
				}
			} else {
				if peeled.Content != "partial" || peeled.Query == "" {
					t.Fatalf("peeled = %+v, want partial with a follow-up query", peeled)
				}
				if !slices.Contains(body.Scan.Gaps, overviewGap{
					Window: "fault", Levels: "warn_plus", Reason: "partial", Start: fault.start.Unix(), End: fault.end.Unix(),
				}) {
					t.Errorf("missing full-window fault warn_plus gap: %+v", body.Scan.Gaps)
				}
			}
			if tc.jsonLine {
				found, err := readLokiLines(t.Context(), m, peeled.Query, timeRange{middle, middle.Add(time.Millisecond)}, 10, true)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(found, func(line lokiLine) bool { return line.line == rare }) {
					t.Errorf("follow-up query %q did not find %q", peeled.Query, rare)
				}
				return
			}
			for _, template := range body.Templates {
				if tc.complete && template.Count == 1 && !template.Estimated &&
					slices.ContainsFunc(template.Samples, func(sample overviewSample) bool { return sample.Line == rare }) {
					return
				}
				if !tc.complete && strings.Contains(template.Template, tc.message) {
					return
				}
			}
			t.Errorf("no independent template for %q in %+v", tc.message, body.Templates)
		})
	}
}

func TestLogOverviewPeelKeepsTruncatedTail(t *testing.T) {
	const normalLines = 30_000
	const blocked = "lease owner changed blocked"
	const prefix = "worker recovering queued requests while the scheduler waits for capacity and checks pending work across healthy nodes in the active region before dispatching the next batch to available background workers " +
		"zone=west region=coast shard=green pool=jobs cluster=main queue=tasks "
	const millisecondTime = "2006-01-02T15:04:05.000Z07:00"
	fault := timeRange{time.Unix(1790000000, 0), time.Unix(1790001800, 0)}
	baseline := time.Unix(1789990000, 0)
	slice := overviewSlice(fault, 6, maxPeelSlices)
	middle := slice.start.Add(slice.end.Sub(slice.start) / 2)

	for _, tc := range []struct {
		name     string
		residual int
		complete bool
	}{
		{name: "rare tail is read in full", residual: 1, complete: true},
		{name: "large residual is sampled", residual: 2_500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := make([]logeval.Line, 0, normalLines+tc.residual+200)
			add := func(at time.Time, tail string) logeval.Line {
				raw := at.UTC().Format(millisecondTime) + " WARN " + prefix + tail
				line := logeval.Line{NS: at.UnixNano(), Service: "worker", Level: "warn", Text: raw}
				lines = append(lines, line)
				return line
			}
			var before, after int
			for i := range normalLines {
				at := fault.start.Add(fault.end.Sub(fault.start) * time.Duration(i+1) / (normalLines + 1))
				add(at, fmt.Sprintf("q-%d retry scheduled", i))
				if !at.Before(slice.start) && at.Before(middle) {
					before++
				}
				if at.After(middle) && at.Before(slice.end) {
					after++
				}
			}
			if before <= peelSliceLines || after <= peelSliceLines {
				t.Fatalf("rare line can enter the peel sample: before=%d, after=%d", before, after)
			}
			for i := range 200 {
				add(baseline.Add(time.Duration(i+1)*time.Second), fmt.Sprintf("q-%d retry scheduled", i))
			}
			var rare logeval.Line
			if tc.complete {
				rare = add(middle, blocked)
			} else {
				// Keep each cluster away from either edge of its peel sample.
				for i := range tc.residual {
					at := fault.start.Add(time.Duration(i%maxPeelSlices)*time.Minute + 30*time.Second + time.Duration(i/maxPeelSlices)*time.Millisecond)
					line := add(at, blocked)
					if at.Equal(middle) {
						rare = line
					}
				}
			}
			normal := logpattern.Parse(lines[0].Text)
			if len(normal) != logpattern.MaxTokens || !slices.Equal(normal, logpattern.Parse(rare.Text)) {
				t.Fatalf("normal and rare lines must share the same %d-token prefix", logpattern.MaxTokens)
			}

			loki := httptest.NewServer(logeval.NewLoki(lines, nil))
			defer loki.Close()
			m := newModule(closedServerURL(), loki.URL, closedServerURL())
			rec := call(m.logOverview, "/x?query="+url.QueryEscape(`{service_name="worker"}`)+
				fmt.Sprintf("&start=%d&end=%d&baseline=%d-%d", fault.start.Unix(), fault.end.Unix(), baseline.Unix(), baseline.Add(time.Hour).Unix()))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var body logOverview
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Scan.FaultSevereComplete != tc.complete || len(body.Scan.Peeled) != 1 {
				t.Fatalf("scan = %+v, want one peeled bucket and fault_severe_complete = %t", body.Scan, tc.complete)
			}
			peeled := body.Scan.Peeled[0]
			total := int64(normalLines + tc.residual)
			if peeled.Window != "fault" || peeled.Service != "worker" || peeled.Lines != total || peeled.Unshaped != int64(tc.residual) {
				t.Fatalf("peeled = %+v, want fault worker with %d lines and %d unshaped", peeled, total, tc.residual)
			}
			if len(body.Templates) != 1 || body.Templates[0].Count != total {
				t.Fatalf("templates = %+v, want one template with %d lines", body.Templates, total)
			}
			if tc.complete {
				found := slices.ContainsFunc(peeled.Tails, func(sample overviewSample) bool {
					return sample.NS == strconv.FormatInt(rare.NS, 10) && sample.Line == rare.Text
				})
				if peeled.Content != "complete" || peeled.Query != "" || !found {
					t.Fatalf("peeled = %+v, want complete with the rare tail", peeled)
				}
				return
			}

			if peeled.Content != "partial" || peeled.Query == "" || len(peeled.Tails) != maxPeelTails || peeled.TailLines != int64(tc.residual) {
				t.Fatalf("peeled = %+v, want partial with %d tails and a follow-up query", peeled, maxPeelTails)
			}
			if !slices.IsSortedFunc(peeled.Tails, func(a, b overviewSample) int { return strings.Compare(a.NS, b.NS) }) {
				t.Errorf("tails are not in time order: %+v", peeled.Tails)
			}
			at := time.Unix(0, rare.NS)
			found, err := readLokiLines(t.Context(), m, peeled.Query, timeRange{at, at.Add(time.Millisecond)}, 10, true)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(found, func(line lokiLine) bool { return line.ns == rare.NS && line.line == rare.Text }) {
				t.Errorf("follow-up query %q did not find %q", peeled.Query, rare.Text)
			}
		})
	}
}

func TestLogOverviewTailsCheckedAgainstBaseline(t *testing.T) {
	const normalLines = 30_000
	const prefix = "worker recovering queued requests while the scheduler waits for capacity and checks pending work across healthy nodes in the active region before dispatching the next batch to available background workers " +
		"zone=west region=coast shard=green pool=jobs cluster=main queue=tasks "
	const blocked = "lease owner changed blocked"
	const millisecondTime = "2006-01-02T15:04:05.000Z07:00"
	fault := timeRange{time.Unix(1790000000, 0), time.Unix(1790001800, 0)}
	baseline := timeRange{fault.start.Add(-time.Hour), fault.start.Add(-30 * time.Minute)}
	for _, tc := range []struct {
		name         string
		faultTails   int
		baselineHits int64
	}{
		{name: "new tail", faultTails: 1},
		{name: "existing tail", faultTails: 1, baselineHits: 1},
		{name: "more than three tails", faultTails: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines []logeval.Line
			add := func(at time.Time, tail string) logeval.Line {
				line := logeval.Line{
					NS: at.UnixNano(), Service: "worker", Level: "warn",
					Text: at.UTC().Format(millisecondTime) + " WARN " + prefix + tail,
				}
				lines = append(lines, line)
				return line
			}
			for _, span := range []timeRange{fault, baseline} {
				for i := range normalLines {
					at := span.start.Add(span.end.Sub(span.start) * time.Duration(i+1) / (normalLines + 1))
					add(at, fmt.Sprintf("q-%d retry scheduled", i))
				}
			}
			// Mid-minute tails stay outside the first and last sampling edges.
			var rare []logeval.Line
			for i := range tc.faultTails {
				at := fault.start.Add(time.Duration(i+6)*time.Minute + 30*time.Second)
				rare = append(rare, add(at, blocked))
			}
			if tc.baselineHits > 0 {
				add(baseline.start.Add(6*time.Minute+30*time.Second), blocked)
			}
			loki := httptest.NewServer(logeval.NewLoki(lines, nil))
			defer loki.Close()
			m := newModule(closedServerURL(), loki.URL, closedServerURL())
			rec := call(m.logOverview, "/x?query="+url.QueryEscape(`{service_name="worker"}`)+
				fmt.Sprintf("&start=%d&end=%d&baseline=%d-%d", fault.start.Unix(), fault.end.Unix(), baseline.start.Unix(), baseline.end.Unix()))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var body logOverview
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			index := slices.IndexFunc(body.Scan.Peeled, func(bucket overviewPeeled) bool { return bucket.Window == "fault" })
			if index < 0 {
				t.Fatalf("missing fault bucket: %+v", body.Scan)
			}
			bucket := body.Scan.Peeled[index]
			if bucket.Content != "complete" || bucket.Query != "" || bucket.TailQuery == "" ||
				bucket.TailLines != int64(tc.faultTails) || len(bucket.Tails) != min(tc.faultTails, maxPeelTails) {
				t.Fatalf("unexpected fault bucket: %+v", bucket)
			}
			for i, sample := range bucket.Tails {
				if sample.Line != rare[i].Text || sample.NS != strconv.FormatInt(rare[i].NS, 10) ||
					sample.Baseline == nil || *sample.Baseline != tc.baselineHits {
					t.Errorf("tail %d = %+v, want %q and baseline count %d", i, sample, rare[i].Text, tc.baselineHits)
				}
			}
			last := rare[len(rare)-1]
			found, err := readLokiLines(t.Context(), m, bucket.TailQuery, fault, 10, true)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(found, func(line lokiLine) bool { return line.ns == last.NS && line.line == last.Text }) {
				t.Errorf("tail query did not find %q", last.Text)
			}
		})
	}
}
