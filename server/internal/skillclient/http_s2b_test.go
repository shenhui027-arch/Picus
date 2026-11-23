package skillclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"picus/internal/skilltool"
)

func TestS2BHTTPStatusRequests(t *testing.T) {
	for _, tc := range []struct {
		name, component, route, statusPath, statsURI, wantURI, header, body, version string
		query                                                                        map[string]string
		status                                                                       int
		wantKind                                                                     Kind
	}{
		{name: "nginx header", component: "nginx", route: skilltool.NginxStatusRoute, statusPath: "/observe/nginx", wantURI: "/observe/nginx", header: "nginx/1.28.3", body: "Active connections: 1 \nserver accepts handled requests\n 1 1 1 \nReading: 0 Writing: 1 Waiting: 0 \n", version: "1.28.3"},
		{name: "nginx without version", component: "nginx", route: skilltool.NginxStatusRoute, wantURI: "/nginx_status", header: "nginx", body: "Active connections: 1\nserver accepts handled requests\n1 1 1\nReading: 0 Writing: 1 Waiting: 0\n"},
		{name: "nginx missing status", component: "nginx", route: skilltool.NginxStatusRoute, wantURI: "/nginx_status", header: "nginx/1.20.2", status: 404, body: "status is disabled", version: "1.20.2", wantKind: KindServer},
		{name: "nginx unrelated response", component: "nginx", route: skilltool.NginxStatusRoute, wantURI: "/nginx_status", body: "other content", wantKind: KindProtocol},
		{name: "haproxy raw query", component: "haproxy", route: skilltool.HAProxyCSVRoute, statsURI: "/haproxy?stats", wantURI: "/haproxy?stats;csv;scope=app", query: map[string]string{"scope": "app"}, body: "# pxname,svname,status,\napp,node,UP,\n"},
		{name: "haproxy path suffix", component: "haproxy", route: skilltool.HAProxyCSVRoute, statsURI: "/internal/stats", wantURI: "/internal/stats;csv", body: "# pxname,svname,status,\napp,node,UP,\n"},
		{name: "haproxy html header", component: "haproxy", route: skilltool.HAProxyProcessRoute, wantURI: "/stats;norefresh;scope=_none", body: "<h2>HAProxy version 2.2.34-bfc4296, released 2025/04/23</h2><p>maxconn = 200; uptime = 0d 0h 0m 1s</p>", version: "2.2.34"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Method + " " + r.RequestURI
				if tc.header != "" {
					w.Header().Set("Server", tc.header)
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			target := testTarget(tc.component, strings.TrimPrefix(server.URL, "http://"))
			target.StatusPath, target.StatsURI = tc.statusPath, tc.statsURI
			ctx, cancel := context.WithTimeout(t.Context(), target.Timeout)
			defer cancel()
			driver := httpDriver{}
			if tc.component == "nginx" && tc.wantKind == "" {
				version, err := driver.Version(ctx, target)
				if err != nil || version.Raw != tc.version {
					t.Fatalf("version=%q err=%v", version.Raw, err)
				}
			}
			var out bytes.Buffer
			call := Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: tc.route, Query: tc.query}}}
			err := driver.Run(ctx, target, call, &out)
			if tc.wantKind != "" {
				requireKind(t, err, tc.wantKind)
			} else if err != nil || out.Len() == 0 {
				t.Fatalf("output=%q err=%v", out.String(), err)
			}
			if got := target.ResponseVersion(); got != tc.version {
				t.Fatalf("response version=%q want %q", got, tc.version)
			}
			if len(requests) != 1 || <-requests != "GET "+tc.wantURI {
				t.Fatalf("expected one GET %s", tc.wantURI)
			}
		})
	}
}

func TestClickHouseHTTPResults(t *testing.T) {
	for _, tc := range []struct {
		name, readonly, body, want, version string
		exceptionCode                       string
		status                              int
		query                               *skilltool.HTTPRequest
		kind                                Kind
	}{
		{name: "server limits", readonly: "0", body: "name\tfree_space\ndefault\t200\n", want: "default\t200"},
		{name: "readonly profile", readonly: "1", body: "name\tfree_space\ndefault\t200\n", want: "default\t200"},
		{name: "streamed exception", status: 200, body: "name\tfree_space\ndefault\t200\nCode: 395. DB::Exception: stream failed (version 25.8.33.6 (official build))\n", want: "Code: 395.", version: "25.8.33.6", kind: KindServer},
		{name: "exception header only", exceptionCode: "395", body: "name\tfree_space\nfixture-sensitive\t200\n", want: "exception code 395", kind: KindServer},
		{name: "server failure", status: 500, body: "Code: 60. DB::Exception: table missing (version 22.8.21.38 (official build))\n", want: "Code: 60.", version: "22.8.21.38", kind: KindServer},
		{name: "replica delay", status: 503, body: "db.r: Absolute delay: 100. Relative delay: 100.\n", want: "HTTP 503", query: &skilltool.HTTPRequest{Path: "/replicas_status", Query: map[string]string{"verbose": "1"}}},
		{name: "replica endpoint without delay result", status: 503, body: "upstream unavailable\n", want: "upstream unavailable", query: &skilltool.HTTPRequest{Path: "/replicas_status"}, kind: KindServer},
		{name: "ping unavailable", status: 503, body: "not ready\n", want: "not ready", query: &skilltool.HTTPRequest{Path: "/ping"}, kind: KindServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const statement = "SELECT name, free_space FROM system.disks LIMIT 10"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.query != nil {
					if r.Method != http.MethodGet || r.URL.Path != tc.query.Path || r.URL.Query().Get("verbose") != tc.query.Query["verbose"] {
						t.Errorf("unexpected GET %s %s", r.Method, r.RequestURI)
					}
				} else {
					body, _ := io.ReadAll(r.Body)
					q := r.URL.Query()
					if r.Method != http.MethodPost || r.URL.Path != "/" || string(body) != statement || q.Get("default_format") != clickHouseFormat {
						t.Errorf("unexpected SQL request %s %s", r.Method, r.RequestURI)
					}
					if tc.readonly == "1" && len(q) != 1 ||
						tc.readonly != "1" && (q.Get("readonly") != "1" || q.Get("max_result_rows") != "10" ||
							q.Get("max_execution_time") != "5" || q.Get("max_block_size") != "10" || q.Get("max_result_bytes") != "4096") {
						t.Errorf("unexpected limit settings: %v", q)
					}
				}
				if tc.exceptionCode != "" {
					w.Header().Set("X-ClickHouse-Exception-Code", tc.exceptionCode)
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client := testTarget("clickhouse", strings.TrimPrefix(server.URL, "http://"))
			ctx, cancel := context.WithTimeout(t.Context(), client.Timeout)
			defer cancel()
			r := skilltool.Request{HTTP: tc.query}
			if tc.query == nil {
				r.SQL = &skilltool.SQLRequest{Statement: statement}
			}
			out := boundedTestOutput{limit: 4096}
			err := (clickHouseDriver{}).Run(ctx, client, Call{Request: r, MaxRows: 10, Traits: map[string]string{"session_readonly": tc.readonly}}, &out)
			text := out.String()
			if tc.kind != "" {
				requireKind(t, err, tc.kind)
				text = err.Error()
			} else if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(text, tc.want) || strings.Contains(text, "fixture-sensitive") || client.ResponseVersion() != tc.version {
				t.Fatalf("got %q, version=%q", text, client.ResponseVersion())
			}
		})
	}
}

func TestS2BResponseProjection(t *testing.T) {
	clickHouse := func(out io.Writer, body string, rows int, cut bool) error {
		return writeClickHouseRows(out, &Target{}, httpReply{body: []byte(body), cut: cut}, rows)
	}
	for _, tc := range []struct {
		name, body, want, forbidden string
		write                       func(io.Writer, string, int, bool) error
		rows                        int
		cut, truncated              bool
	}{
		{"ClickHouse settings", "name\tvalue\naccess_token\tfixture-sensitive\n", "access_token\t***", "fixture-sensitive", clickHouse, 10, false, false},
		{"ClickHouse key setting", "name\tvalue\nremote_key_name\tfixture-sensitive\n", "remote_key_name\t***", "fixture-sensitive", clickHouse, 10, false, false},
		{"ClickHouse DDL credentials", "query\nCREATE TABLE t ENGINE=MySQL('host','db','t','reader','fixture-sensitive')\n", "MySQL(***", "fixture-sensitive", clickHouse, 10, false, false},
		{"ClickHouse literals", "query\nSELECT id WHERE note = 'fixture-sensitive'\n", "'***'", "fixture-sensitive", clickHouse, 10, false, false},
		{"ClickHouse auth SQL", "exception\nIDENTIFIED WITH sha256_password BY 'fixture-sensitive'\n", "BY ***", "fixture-sensitive", clickHouse, 10, false, false},
		{"ClickHouse rows", "name\na\nfixture-sensitive\n", "只显示前 1 行", "fixture-sensitive", clickHouse, 1, false, true},
		{"ClickHouse byte cap", "query\nSELECT 1\nfixture-sensitive", "字节上限", "fixture-sensitive", clickHouse, 10, true, true},
		{"HAProxy column order", "# pxname,cookie,check_desc,svname,status,ignored,\napp,fixture-sensitive,\"dial, failed\",node,DOWN,hidden,\n", "app,node,DOWN,\"dial, failed\",***", "fixture-sensitive", haProxyCSVForTest, 10, false, false},
		{"HAProxy compact uptime", "<p>pid = 1; uptime = 0d 0h00m01s</p>", "uptime = 0d 0h00m01s", "<p>", func(out io.Writer, body string, rows int, cut bool) error {
			return writeHAProxyProcess(out, []byte(body), rows, cut)
		}, 10, false, false},
		{"HAProxy row cap", "# pxname,svname,status,\napp,a,UP,\nfixture-sensitive,b,UP,\n", "只显示前 1 行", "fixture-sensitive", haProxyCSVForTest, 1, false, true},
		{"HAProxy byte cap", "# pxname,svname,status,\napp,a,UP,\nfixture-sensitive", "字节上限", "fixture-sensitive", haProxyCSVForTest, 10, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := boundedTestOutput{limit: 4096}
			err := tc.write(&out, tc.body, tc.rows, tc.cut)
			if err != nil && err != ErrOutputFull {
				t.Fatal(err)
			}
			if out.truncated != tc.truncated || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), tc.forbidden) {
				t.Fatalf("unexpected output=%q truncated=%t", out.String(), out.truncated)
			}
		})
	}
}

func haProxyCSVForTest(out io.Writer, body string, rows int, cut bool) error {
	return writeHAProxyCSV(out, []byte(body), rows, cut)
}

func TestS2BVariantSelection(t *testing.T) {
	old := skilltool.Variant{Versions: ">=22.8 <25.8", When: map[string]string{"replicated": "yes"}}
	newer := skilltool.Variant{Versions: ">=25.8", When: map[string]string{"replicated": "yes"}}
	for _, tc := range []struct {
		name, component, raw string
		traits               map[string]string
		variants             []skilltool.Variant
		want                 []int
	}{
		{"old ClickHouse", "clickhouse", "22.8.21.38", map[string]string{"replicated": "yes"}, []skilltool.Variant{newer, old}, []int{1}},
		{"new ClickHouse", "clickhouse", "25.8.33.6", map[string]string{"replicated": "yes"}, []skilltool.Variant{newer, old}, []int{0}},
		{"no replicated tables", "clickhouse", "25.8.33.6", map[string]string{"replicated": "no"}, []skilltool.Variant{newer, old}, nil},
		{"unknown ClickHouse trait", "clickhouse", "25.8.33.6", nil, []skilltool.Variant{newer, old}, []int{0}},
		{"nginx server_tokens off", "nginx", "", nil, []skilltool.Variant{{Versions: ">=1.28 <2"}, {Versions: ">=1.20 <1.28"}}, []int{0, 1}},
		{"HAProxy hide-version", "haproxy", "", nil, []skilltool.Variant{{Versions: ">=3.1 <3.2"}, {Versions: ">=3.0 <3.1"}, {Versions: ">=2.2 <2.3"}}, []int{0, 1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := selectVariants(tc.component, Detected{Raw: tc.raw, Traits: tc.traits}, tc.variants)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("selected %v, want %v", got, tc.want)
			}
		})
	}
}
