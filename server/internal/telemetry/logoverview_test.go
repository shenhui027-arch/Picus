package telemetry

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"picus/internal/logeval"
)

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
