package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestLogSamplesHosts(t *testing.T) {
	const ref = "S0123456789abcdef:T-0a1b2c"
	const (
		node1  = `{"line":"first","labels":{"host":"node-1","hostname":"fallback"}}`
		node2  = `{"line":"second","labels":{"host_name":"node-2","host":"fallback"}}`
		node3  = `{"line":"third","labels":{"hostname":"node-3"}}`
		noHost = `{"line":"missing","labels":{"service_name":"api"}}`
	)
	longLine := strings.Repeat("字", 1500)
	longNode2 := strings.Replace(node2, "second", longLine, 1)
	longNode1 := strings.Replace(node1, "first", longLine, 1)
	for _, tc := range []struct {
		name   string
		items  string
		limit  int
		common string
		hosts  []string
	}{
		{"same host", node2 + "," + node2, 5, "node-2", []string{"", ""}},
		{"different hosts", node1 + "," + node2 + "," + node3, 5, "", []string{"node-1", "node-2", "node-3"}},
		{"no host", noHost + "," + noHost, 5, "", []string{"", ""}},
		{"partially missing", node2 + "," + noHost, 5, "", []string{"node-2", ""}},
		{"after limit", node2 + "," + node2 + "," + node1, 2, "node-2", []string{"", ""}},
		{"after byte limit", strings.Repeat(longNode2+",", 4) + longNode1, 5, "node-2", []string{"", "", "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := testToolset()
			ts.templates = newTemplateCache()
			ts.templates.put(templateKey{userID: viewer.ID, ref: ref}, templateEntry{
				query: `{service_name="api"}`, text: "<_>", inserted: testNow,
				fault: window{testNow.Add(-time.Hour), testNow},
			})
			ts.api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/telemetry/logs/samples" {
					t.Fatalf("unexpected route: %s", r.URL.Path)
				}
				_, _ = fmt.Fprintf(w, `{"items":[%s]}`, tc.items)
			})

			args := json.RawMessage(fmt.Sprintf(`{"ref":%q,"limit":%d}`, ref, tc.limit))
			got, err := ts.logSamples().Run(context.Background(), viewer, args)
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				CommonLabels map[string]string   `json:"common_labels"`
				Lines        []map[string]string `json:"lines"`
			}
			if err := json.Unmarshal([]byte(got.Content), &out); err != nil {
				t.Fatal(err)
			}
			if out.CommonLabels["host"] != tc.common || (out.CommonLabels != nil) != (tc.common != "") {
				t.Errorf("common_labels: %v, want host %q", out.CommonLabels, tc.common)
			}
			if len(out.Lines) != len(tc.hosts) {
				t.Fatalf("got %d lines, want %d", len(out.Lines), len(tc.hosts))
			}
			for i, want := range tc.hosts {
				if host, present := out.Lines[i]["host"]; host != want || present != (want != "") {
					t.Errorf("line %d host: %q (present %t), want %q", i, host, present, want)
				}
			}
		})
	}
}
