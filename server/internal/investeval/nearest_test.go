package investeval

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A replayed call about exactly the same objects as a recorded one, over another window, gets the
// shortest recorded answer covering it around the fault; one about other objects, broader or narrower,
// or over a span no recording reaches, gets none.
func TestNearestRecordedCall(t *testing.T) {
	now := time.Date(2026, 11, 19, 10, 10, 0, 0, time.FixedZone("CST", 8*3600))
	recorded := []Call{
		{Tool: "get_restarts", Args: json.RawMessage(`{"host":"node-1","lookback_minutes":180,"name":"web"}`), Content: "180m"},
		{Tool: "get_restarts", Args: json.RawMessage(`{"host":"node-1","lookback_minutes":1440,"name":"web"}`), Content: "1440m"},
		{Tool: "get_restarts", Args: json.RawMessage(`{"host":"node-2","lookback_minutes":60}`), Content: "node-2"},
		{Tool: "query_promql", Args: json.RawMessage(`{"query":"io_running{instance=\"db:9104\"}","lookback_minutes":120}`), Content: "range"},
		{Tool: "query_logql", Args: json.RawMessage(`{"query":"{service_name=\"q\"} |= \"Kafka Server\"","limit":40}`), Content: "logs"},
	}
	for _, tc := range []struct {
		args string
		want string // the content answered, "" for none
	}{
		{`{"host":"node-1","name":"web","lookback_minutes":60}`, "180m"},
		// A longer look back is answered by the shortest recording around the fault.
		{`{"host":"node-1","name":"web","lookback_minutes":1439}`, "180m"},
		{`{"host":"node-1","name":"web","start":"2026-11-19T09:30:00+08:00","end":"2026-11-19T10:08:00+08:00"}`, "180m"},
		{`{"host":"node-1","name":"web","lookback_minutes":5000}`, "180m"},
		{`{"host":"node-2","lookback_minutes":30}`, "node-2"},
		{`{"host":"node-2","start":"2026-11-19T09:20:00+08:00","end":"2026-11-19T10:30:00+08:00"}`, "node-2"},
		{`{"host":"node-2","start":"2026-11-19T08:00:00+08:00","end":"2026-11-19T08:05:00+08:00"}`, ""},
		{`{"host":"node-2","start":"2026-11-19T09:30:00+08:00","end":"2026-11-19T10:08:00+08:00","limit":5}`, "node-2"},
		{`{"query":" io_running{instance=\"db:9104\"} ","lookback_minutes":60}`, "range"},
		// Other objects, broader or narrower, are other calls.
		{`{"host":"node-2","name":"zk","lookback_minutes":60}`, ""},
		{`{"name":"web","lookback_minutes":60}`, ""},
		{`{"query":"io_running{instance=\"db:9104\"}","instant":true}`, ""},
		{`{"query":"{service_name=\"q\"} |= \"Kafka  Server\"","limit":20}`, ""},
	} {
		c, ok := nearest(recorded, json.RawMessage(tc.args), now)
		if got := map[bool]string{true: c.Content}[ok]; got != tc.want {
			t.Errorf("%s: answered %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestNearestRecordedCallWithFractionalNow(t *testing.T) {
	now := time.Date(2026, 11, 19, 10, 10, 0, 530911000, time.UTC)
	args := json.RawMessage(`{"lookback_minutes":60}`)
	for _, tc := range []struct {
		end  string
		want bool
	}{
		{"2026-11-19T10:10:00Z", true},
		{"2026-11-19T10:09:57Z", false},
	} {
		call := Call{Args: json.RawMessage(`{"start":"2026-11-19T09:10:00Z","end":"` + tc.end + `"}`)}
		if _, ok := nearest([]Call{call}, args, now); ok != tc.want {
			t.Errorf("end %s: matched %t, want %t", tc.end, ok, tc.want)
		}
	}
}

// One metric asked alone is answered from a recorded query that asked for it among others.
func TestSeriesOfACombinedQuery(t *testing.T) {
	recorded := []Call{{Tool: "query_promql", Args: json.RawMessage(`{"lookback_minutes":90,"query":"a_errno{instance=\"db:9104\"} or b_errno{instance=\"db:9104\"}"}`),
		Content: `{"query":"a_errno or b_errno","series_total":2,"series_shown":2,"series":[{"labels":{"__name__":"a_errno","instance":"db:9104"},"last":0},{"labels":{"__name__":"b_errno","instance":"db:9104"},"last":7}]}`}}
	c, ok := fromSeries(recorded, json.RawMessage(`{"query":"b_errno{instance=\"db:9104\"}"}`))
	if !ok || !strings.Contains(c.Content, `"b_errno"`) || strings.Contains(c.Content, `"a_errno"`) || !strings.Contains(c.Content, `"series_total":1`) {
		t.Fatalf("one of two: %v %+v", ok, c)
	}
	for _, q := range []string{`b_errno{instance="other:9104"}`, `b_errno{instance=~"db.*"}`, `rate(b_errno[5m])`, `c_errno`} {
		raw, _ := json.Marshal(map[string]string{"query": q})
		if _, ok := fromSeries(recorded, raw); ok {
			t.Errorf("%s answered", q)
		}
	}
}
