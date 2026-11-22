package skillclient

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/skilltool"
)

type boundedTestOutput struct {
	markedOutput
	limit int
}

func (o *boundedTestOutput) Remaining() int { return o.limit - o.Len() }

func (o *boundedTestOutput) Write(p []byte) (int, error) {
	if len(p) > o.Remaining() {
		n, _ := o.Builder.Write(p[:o.Remaining()])
		o.MarkTruncated()
		return n, ErrOutputFull
	}
	return o.Builder.Write(p)
}

func TestObservabilityResponseRedaction(t *testing.T) {
	for _, tc := range []struct {
		component, path, body string
		want, forbidden       []string
	}{
		{"prometheus", "/api/v1/status/config",
			`{"data":{"yaml":"scrape_configs:\n- job_name: test\n  http_headers:\n    x-custom: header-secret\n  basic_auth:\n    password: scraper-secret"}}`,
			[]string{"job_name", "http_headers", "***"}, []string{"header-secret", "scraper-secret"}},
		{"alertmanager", "/api/v2/status",
			`{"config":{"original":"receivers:\n- name: it\n  webhook_configs:\n  - url: https://example.net/webhook-secret"}}`,
			[]string{"receivers", "***"}, []string{"webhook-secret"}},
		{"grafana", "/api/datasources",
			`[{"id":1,"uid":"test","url":"http://user:pw@db.example","password":"db-secret","secureJsonData":{"fake":"secure-secret"},"secureJsonFields":{"password":true},"jsonData":{"keep":"value","clientSecret":"camel-secret"}}]`,
			[]string{"\"uid\":\"test\"", "http://***@db.example", "\"keep\":\"value\"", "\"password\":true"},
			[]string{"user:pw", "db-secret", "secure-secret", "camel-secret", "clientSecret"}},
		{"loki", "/config", "storage_config:\n  azure:\n    account_key: cloud-secret\n  gcs:\n    credentials: |-\n      a-secret-line\n",
			[]string{"storage_config", "***"}, []string{"cloud-secret", "a-secret-line"}},
		{"loki", "/ruler/ring",
			"<html><h1>Cortex Ruler Status</h1><p>Ruler running with shards disabled</p></html>",
			[]string{"Cortex Ruler Status", "Ruler running with shards disabled"}, []string{"<html>", "<p>"}},
		{"tempo", "/ingester/ring", "<html><script>hidden()</script><h1>Ingester Ring</h1><table><tr><td>ACTIVE</td></tr></table></html>",
			[]string{"Ingester Ring", "ACTIVE"}, []string{"<script>", "hidden()", "<td>"}},
		{"tempo", "/status/overrides",
			"<html><h1>Overrides: tenants</h1><table><tr><th>Tenant</th><td>tenant-a</td></tr></table></html>",
			[]string{"Overrides: tenants", "Tenant", "tenant-a"}, []string{"<table>", "<td>"}},
		{"otel-collector", "/debug/pipelinez", "<html><h1>Pipelines</h1><table><tr><td>traces</td></tr></table></html>",
			[]string{"Pipelines", "traces"}, []string{"<table>", "<td>"}},
		{"otel-collector", "/metrics", "# HELP otelcol_receiver_accepted_spans test\notelcol_receiver_accepted_spans 1\nunrelated_secret 1\ntarget_info{service_version=\"0.158.0\"} 1\n",
			[]string{"otelcol_receiver_accepted_spans 1", "target_info"}, []string{"HELP", "unrelated_secret"}},
	} {
		t.Run(tc.component+tc.path, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != tc.path {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			target := testTarget(tc.component, strings.TrimPrefix(server.URL, "http://"))
			driver, _, _ := DriverFor(tc.component)
			var out strings.Builder
			if err := driver.Run(t.Context(), target, Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: tc.path}}}, &out); err != nil {
				t.Fatal(err)
			}
			for _, value := range tc.want {
				if !strings.Contains(out.String(), value) {
					t.Errorf("missing %q in %s", value, out.String())
				}
			}
			for _, value := range tc.forbidden {
				if strings.Contains(out.String(), value) {
					t.Errorf("found forbidden %q in %s", value, out.String())
				}
			}
		})
	}
}

func TestObservabilityConfigRejectsNonYAML(t *testing.T) {
	for _, tc := range []struct {
		component, path, body string
	}{
		{"loki", "/config", "upstream-error-with-secret"},
		{"tempo", "/status/config", "GET /status/config\n---\n<html>upstream-error-with-secret</html>"},
	} {
		t.Run(tc.component, func(t *testing.T) {
			var out strings.Builder
			request := &skilltool.HTTPRequest{Path: tc.path}
			err := writeComponentHTTP(&out, tc.component, request, []byte(tc.body), skilltool.DefaultRows, false)
			if err == nil || !strings.Contains(err.Error(), "GET "+tc.path) ||
				!strings.Contains(err.Error(), "YAML") || strings.Contains(err.Error(), "upstream-error-with-secret") {
				t.Fatalf("expected a YAML error naming the endpoint, got %v", err)
			}
			if out.Len() != 0 {
				t.Fatal("invalid configuration produced output")
			}
		})
	}
}

func TestObservabilityConfigKeepsRedactedPrefix(t *testing.T) {
	for _, tc := range []struct {
		component, path, accept, prologue string
	}{
		{"loki", "/config", "application/yaml", ""},
		{"tempo", "/status/config", "*/*", "GET /status/config\n---\n"},
	} {
		t.Run(tc.component, func(t *testing.T) {
			prefix := tc.prologue + "target: all\nstorage:\n  password: complete-credential\ncached: &auth anchored-credential\n"
			partial := prefix + "next:\n  endpoint: https://name:partial-credential"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path || r.Header.Get("Accept") != tc.accept {
					t.Errorf("request path=%q Accept=%q", r.URL.Path, r.Header.Get("Accept"))
				}
				_, _ = io.WriteString(w, partial+"@example.invalid\nauth: *auth\n")
			}))
			defer server.Close()

			target := testTarget(tc.component, strings.TrimPrefix(server.URL, "http://"))
			driver, _, _ := DriverFor(tc.component)
			out := boundedTestOutput{limit: len(partial)}
			call := Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: tc.path}}}
			if err := driver.Run(t.Context(), target, call, &out); err != nil {
				t.Fatal(err)
			}
			if !out.truncated || !strings.Contains(out.String(), "target: all") || !strings.Contains(out.String(), "***") {
				t.Fatalf("expected a truncated and redacted configuration, got %q", out.String())
			}
			for _, forbidden := range []string{"complete-credential", "anchored-credential", "partial-credential", "next:"} {
				if strings.Contains(out.String(), forbidden) {
					t.Errorf("truncated configuration exposed %q", forbidden)
				}
			}
		})
	}
}
