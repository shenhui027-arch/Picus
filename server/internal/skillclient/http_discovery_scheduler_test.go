package skillclient

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/skilltool"
)

const eurekaStatusJSON = `{
	"generalStats":{"num-of-cpus":"16","server-uptime":"00:01"},
	"applicationStats":{"registered-replicas":"http://user:pass@peer/eureka/","available-replicas":"","unavailable-replicas":""},
	"instanceInfo":{"hostName":"localhost","metadata":{"custom":"private-metadata"}}
}`

const eurekaStatusXML = `<com.netflix.eureka.util.StatusInfo>
	<generalStats><num-of-cpus>16</num-of-cpus><server-uptime>00:01</server-uptime></generalStats>
	<applicationStats>
		<registered-replicas>http://user:pass@peer/eureka/</registered-replicas>
		<available-replicas></available-replicas>
		<unavailable-replicas></unavailable-replicas>
	</applicationStats>
	<instanceInfo><hostName>localhost</hostName><metadata>private-metadata</metadata></instanceInfo>
</com.netflix.eureka.util.StatusInfo>`

func TestDiscoveryHTTPProjection(t *testing.T) {
	for _, tc := range []struct {
		name, component, path, body string
		query                       map[string]string
		want, hidden                []string
	}{
		{"naming", "nacos", "/nacos/v1/ns/service",
			`{"protectThreshold":0.5,"clusters":[{"healthChecker":{"type":"HTTP","headers":{"Authorization":"private-header"}}}],"metadata":{"custom":"private-metadata"},"accessToken":"private-token"}`,
			nil, []string{`"type":"HTTP"`, "protectThreshold"}, []string{"private-header", "private-metadata", "private-token"}},
		{"server state", "nacos", skilltool.NacosAdminState,
			`{"data":{"version":"3.0.3","auth_enabled":true,"auth_system_type":"nacos","accessToken":"private-token"}}`,
			nil, []string{`"auth_enabled":true`, `"auth_system_type":"nacos"`}, []string{"private-token"}},
		{"registration", "eureka", "/eureka/apps/ORDERS",
			`{"application":{"instance":[{"status":"UP","metadata":{"custom":"private-metadata"},"healthCheckUrl":"http://user:pass@registry/health?token=private-token&key=private-key","dataCenterInfo":{"metadata":{"custom":"private-aws"}}}]}}`,
			nil, []string{`"status":"UP"`, "registry/health"}, []string{"user:pass", "private-metadata", "private-token", "private-key", "private-aws"}},
		{"status JSON", "eureka", skilltool.EurekaStatus, eurekaStatusJSON,
			nil, []string{`"registered-replicas":"http://***@peer/eureka/"`, `"server-uptime":"00:01"`}, []string{"user:pass", "instanceInfo", "private-metadata"}},
		{"status XML", "eureka", skilltool.EurekaStatus, eurekaStatusXML,
			nil, []string{`"registered-replicas":"http://***@peer/eureka/"`, `"server-uptime":"00:01"`}, []string{"user:pass", "instanceInfo", "private-metadata"}},
		{"status XML map entries", "eureka", skilltool.EurekaStatus,
			`<statusInfo><generalStats><server-uptime>10</server-uptime></generalStats><applicationStats><entry><key>registered-replicas</key><value>http://user:pass@peer/eureka</value></entry><entry><string>available-replicas</string><string>peer</string></entry></applicationStats><instanceInfo><metadata>private-metadata</metadata></instanceInfo></statusInfo>`,
			nil, []string{"registered-replicas", "available-replicas", "peer/eureka", "server-uptime"}, []string{"user:pass", "private-metadata"}},
		{"dashboard HTML", "eureka", "/",
			`<table><tr><td>Lease expiration enabled</td><td>false</td></tr><tr><td>Renews threshold</td><td>8</td></tr><tr><td>Renews (last min)</td><td>0</td></tr><tr><td>private-host</td></tr></table>`,
			nil, []string{`"lease_expiration_enabled":false`, `"renews_threshold":8`, `"renews_last_min":0`}, []string{"private-host", "<table>"}},
		{"heartbeat", "dolphinscheduler", "/dolphinscheduler/monitor/WORKER",
			`{"code":0,"data":[{"host":"worker","resInfo":"{\"cpuUsage\":0.2,\"serverStatus\":\"NORMAL\",\"host\":\"private-host\",\"token\":\"private-token\"}","userPassword":"private-hash"}]}`,
			nil, []string{`"cpuUsage":0.2`, "NORMAL", "worker"}, []string{"private-host", "private-token", "private-hash"}},
		{"metric subset", "dolphinscheduler", "/dolphinscheduler/actuator/prometheus",
			"# HELP invalid private-help\ninvalid 3\nds_alert_pending 1\nds_worker_overload_count_total 2\n",
			map[string]string{"includedNames": "ds_alert_pending,ds_worker_overload_count"},
			[]string{"ds_alert_pending 1", "ds_worker_overload_count_total 2"}, []string{"invalid", "private-help"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			target := &Target{Component: tc.component}
			request := &skilltool.HTTPRequest{Path: tc.path, Query: tc.query}
			if err := writeDiscoveryHTTP(&out, target, request, httpReply{body: []byte(tc.body), status: http.StatusOK}, 200); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %q in %q", want, out.String())
				}
			}
			for _, hidden := range tc.hidden {
				if strings.Contains(out.String(), hidden) {
					t.Errorf("exposed %q in %q", hidden, out.String())
				}
			}
		})
	}
}

func TestDiscoveryHTTPTruncation(t *testing.T) {
	for _, tc := range []struct {
		name, body, want, hidden string
		cut                      bool
	}{
		{"nested rows", `{"data":[["a","nested-overflow"],["outer-overflow"]]}`, `{"data":[["a"]]}`, "overflow", false},
		{"partial JSON", `{"data":[{"metadata":{"custom":"partial-token`, "字节上限", "partial-token", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out boundedTestOutput
			out.limit = 4096
			request := &skilltool.HTTPRequest{Path: "/nacos/v2/ns/client/list"}
			err := writeDiscoveryHTTP(&out, &Target{Component: "nacos"}, request,
				httpReply{body: []byte(tc.body), status: http.StatusOK, cut: tc.cut}, 1)
			if err != nil || !out.truncated || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), tc.hidden) {
				t.Fatalf("truncated=%t, output=%q, err=%v", out.truncated, out.String(), err)
			}
		})
	}
}

func TestDiscoveryHTTPVersionProbes(t *testing.T) {
	for _, tc := range []struct {
		component, raw, trait, value string
		replies                      map[string]string
	}{
		{"nacos", "3.0.3", "", "", map[string]string{
			skilltool.NacosAdminState: `{"data":{"version":"3.0.3"}}`,
		}},
		{"dolphinscheduler", "3.1", "major_minor", "3.1", map[string]string{
			skilltool.DolphinHealth: `{"status":"UP","components":{"db":{},"discoveryComposite":{}}}`,
		}},
		{"dolphinscheduler", "3.2", "major_minor", "3.2", map[string]string{
			skilltool.DolphinHealth:        `{"status":"UP","components":{"master":{},"worker":{}}}`,
			skilltool.DolphinWorkflowCount: "<!-- frontend -->",
			skilltool.DolphinSchedulerContext + "/projects/analysis/process-state-count": `{"code":0,"data":{}}`,
		}},
		{"dolphinscheduler", "3.3", "major_minor", "3.3", map[string]string{
			skilltool.DolphinHealth:        `{"status":"UP"}`,
			skilltool.DolphinWorkflowCount: `{"code":0,"data":{}}`,
		}},
	} {
		t.Run(tc.component+"/"+tc.raw, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				switch tc.component {
				case "nacos":
					path = skilltool.NacosContext + strings.TrimPrefix(path, "/registry")
					if r.Header.Get("accessToken") != "fixture-token" || r.Header.Get("Authorization") != "" ||
						r.Header.Get("it-key") != "" || r.URL.RawQuery != "" || r.Method != http.MethodGet {
						t.Error("unexpected Nacos credentials or request")
					}
					if path == skilltool.NacosLegacyState {
						http.Error(w, "Gone", http.StatusGone)
						return
					}
				case "dolphinscheduler":
					if r.Header.Get("token") != "fixture-token" || r.Header.Get("Authorization") != "" {
						t.Error("unexpected DolphinScheduler credentials")
					}
				}
				if body := tc.replies[path]; body != "" {
					_, _ = io.WriteString(w, body)
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()
			target := testTarget(tc.component, strings.TrimPrefix(server.URL, "http://"))
			target.Password = "fixture-token"
			if tc.component == "nacos" {
				target.ContextPath = "/registry"
				target.Username = "ignored"
			}
			got, err := (httpDriver{}).Version(t.Context(), target)
			if err != nil || got.Raw != tc.raw || got.Traits[tc.trait] != tc.value {
				t.Fatalf("got %+v, %v, want %s %s=%s", got, err, tc.raw, tc.trait, tc.value)
			}
		})
	}
}

func TestEurekaHTTPVersionProbes(t *testing.T) {
	for _, tc := range []struct {
		name, raw, major, jsonBody string
		jsonStatus                 int
		accepts                    []string
	}{
		{"1.10 JSON", "1.10", "1", eurekaStatusJSON, http.StatusOK, []string{"application/json"}},
		{"1.10 XML fallback", "1.10", "1", `{"generalStats":{"server-uptime":"00:01"}}`,
			http.StatusOK, []string{"application/json", "application/xml"}},
		{"2.0 XML fallback", "2.0", "2", `{"status":500,"error":"Internal Server Error","path":"/eureka/status"}`,
			http.StatusInternalServerError, []string{"application/json", "application/xml"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != skilltool.EurekaStatus || r.URL.RawQuery != "" {
					t.Errorf("unexpected Eureka probe %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				user, password, ok := r.BasicAuth()
				if !ok || user != "fixture-viewer" || password != "fixture-token" {
					t.Error("missing Eureka Basic authentication")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				accept := r.Header.Get("Accept")
				index := int(requests.Add(1)) - 1
				if index >= len(tc.accepts) || accept != tc.accepts[index] {
					t.Errorf("unexpected Accept %q on Eureka probe %d", accept, index+1)
					w.WriteHeader(http.StatusNotAcceptable)
					return
				}
				w.Header().Set("Content-Type", accept)
				if accept == "application/json" {
					w.WriteHeader(tc.jsonStatus)
					_, _ = io.WriteString(w, tc.jsonBody)
					return
				}
				_, _ = io.WriteString(w, eurekaStatusXML)
			}))
			defer server.Close()
			target := testTarget("eureka", strings.TrimPrefix(server.URL, "http://"))
			target.Username, target.Password = "fixture-viewer", "fixture-token"
			got, err := (httpDriver{}).Version(t.Context(), target)
			if err != nil || got.Raw != tc.raw || got.Traits["eureka_major"] != tc.major {
				t.Fatalf("got %+v, %v, want %s eureka_major=%s", got, err, tc.raw, tc.major)
			}
			if got := int(requests.Load()); got != len(tc.accepts) {
				t.Fatalf("got %d Eureka probes, want %d", got, len(tc.accepts))
			}
		})
	}
}

func TestDiscoveryHTTPFailures(t *testing.T) {
	const ds = skilltool.DolphinSchedulerContext
	for _, tc := range []struct {
		name, component, path, body, want string
		status                            int
		kind                              Kind
	}{
		{"business error", "dolphinscheduler", ds + "/monitor/masters",
			`{"code":10045,"msg":"list masters error; token=fixture-secret"}`, "list masters error", 200, KindServer},
		{"unsuccessful", "dolphinscheduler", ds + "/monitor/masters",
			`{"code":0,"success":false,"msg":"monitor unavailable"}`, "monitor unavailable", 200, KindServer},
		{"frontend fallback", "dolphinscheduler", ds + "/monitor/MASTER",
			"<!-- private-html --><html>private-html</html>", "frontend HTML", 200, KindServer},
		{"unhealthy", "dolphinscheduler", skilltool.DolphinHealth,
			`{"status":"DOWN","components":{"db":{"status":"DOWN"}}}`, `"http_status":503`, 503, ""},
		{"unready", "nacos", skilltool.NacosContext + "/v3/admin/core/state/readiness",
			`{"message":"naming not ready"}`, "naming not ready", 500, KindServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			target := testTarget(tc.component, strings.TrimPrefix(server.URL, "http://"))
			target.Password = "fixture-secret"
			var out bytes.Buffer
			call := Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: tc.path}}}
			err := (httpDriver{}).Run(t.Context(), target, call, &out)
			if tc.kind != "" {
				requireKind(t, err, tc.kind)
			} else if err != nil {
				t.Fatal(err)
			}
			result := fmt.Sprint(err) + out.String()
			if !strings.Contains(result, tc.want) || strings.Contains(result, "fixture-secret") || strings.Contains(result, "private-html") {
				t.Fatalf("unexpected result: %q", result)
			}
		})
	}
}
