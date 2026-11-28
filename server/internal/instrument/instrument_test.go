package instrument

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/telemetry"
)

func TestOBISupport(t *testing.T) {
	present, absent := true, false
	for _, tc := range []struct {
		name, arch, kernel string
		btf                *bool
		running            string
		state, reason      string
	}{
		{"no BTF", "x86_64", "3.10.0-1160.el7.x86_64", &absent, "", obiUnsupported, reasonNoBTF},
		{"EL8 backports", "x86_64", "4.18.0-553.el8_10.x86_64", &present, "", obiNoPropagation, reasonPropagation},
		{"old upstream", "amd64", "4.18.0-generic", &present, "", obiUnsupported, reasonOldKernel},
		{"5.4", "amd64", "5.4", &present, "", obiUnsupported, reasonOldKernel},
		{"5.8", "amd64", "5.8", &present, "", obiNoPropagation, reasonPropagation},
		{"EL9", "x86_64", "5.14.0-427.el9", &present, "", obiNoPropagation, reasonPropagation},
		{"5.15", "aarch64", "5.15.0-100-generic", &present, "", obiNoPropagation, reasonPropagation},
		{"5.17", "arm64", "5.17", &present, "", obiReady, ""},
		{"6.8", "x86_64", "6.8.0-45-generic", &present, "", obiReady, ""},
		{"unknown BTF", "amd64", "6.8.0-45-generic", nil, "", obiUnknown, reasonNotReported},
		{"unparsable kernel", "amd64", "5.invalid", &present, "", obiUnknown, reasonNotReported},
		{"unsupported arch", "ppc64le", "6.8.0-45-generic", &present, "", obiUnsupported, reasonArch},
		{"running takes precedence", "ppc64le", "3.10.0-1160.el7.x86_64", &absent, "obi", obiRunning, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if state, reason := obiSupport(tc.arch, tc.kernel, tc.btf, tc.running); state != tc.state || reason != tc.reason {
				t.Errorf("got %s/%s, want %s/%s", state, reason, tc.state, tc.reason)
			}
		})
	}
}

func TestAppsOf(t *testing.T) {
	want := []App{{Process: "api", Ports: []int{8080, 9000}}, {Process: "worker", Ports: []int{7070}}}
	listeners := []telemetry.Socket{
		{Protocol: "tcp", Address: "::", Port: 7070, Process: "worker"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 9000, Process: "api"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 13306, Process: "mysqld", Role: "unidentified"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 22, Process: "sshd"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 9100, Process: "node_exporter"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 3000, Process: "grafana"},
		{Protocol: "tcp", Address: "10.0.0.5", Port: 8080, Process: "api"},
		{Protocol: "tcp", Address: "::", Port: 8080, Process: "api"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 5432, Process: "postgres", Role: "middleware"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 4318, Process: "otelcol", Role: "collector"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 8081, Process: "migration", Role: "tool"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 9090, Process: "docker-proxy"},
		{Protocol: "tcp", Address: "127.2.3.4", Port: 6060, Process: "api"},
		{Protocol: "tcp", Address: "::1", Port: 6061, Process: "api"},
		{Protocol: "udp", Address: "0.0.0.0", Port: 9001, Process: "api"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 9002},
	}
	if got := appsOf(listeners); !reflect.DeepEqual(got, want) {
		t.Errorf("apps = %+v, want %+v", got, want)
	}
	if got := appsOf(nil); got == nil || len(got) != 0 {
		t.Errorf("missing listeners: got %#v, want empty array", got)
	}
}

func TestOBIConfig(t *testing.T) {
	apps := []App{{Process: "api", Ports: []int{9000, 8080}}, {Process: "worker", Ports: []int{8080, 7000}}}
	const discovery = `discovery:
  instrument:
    - open_ports: "7000,8080,9000"
  exclude_otel_instrumented_services: true
`
	const ebpf = `ebpf:
  context_propagation: "all"
`
	for _, tc := range []struct {
		propagate bool
		want      string
	}{{false, discovery}, {true, discovery + ebpf}} {
		if got := obiConfig(apps, tc.propagate); got != tc.want {
			t.Errorf("propagate=%t: got %q, want %q", tc.propagate, got, tc.want)
		}
		if got := obiConfig(nil, tc.propagate); got != "" {
			t.Errorf("empty apps, propagate=%t: got %q", tc.propagate, got)
		}
	}
}

func TestEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, configured, port, host, url string
	}{
		{"configured", "https://otel.example.com/otlp", "10.0.0.5:4318", "picus.example.com:5280", "https://otel.example.com/otlp"},
		{"port", "", "4318", "picus.example.com:5280", "http://picus.example.com:4318"},
		{"explicit IP", "", "10.0.0.5:4318", "picus.example.com:5280", "http://10.0.0.5:4318"},
		{"wildcard bind", "", "0.0.0.0:4318", "picus.example.com", "http://picus.example.com:4318"},
		{"IPv6 with port", "", "4318", "[2001:db8::1]:5280", "http://[2001:db8::1]:4318"},
		{"IPv6 without port", "", "4318", "[2001:db8::1]", "http://[2001:db8::1]:4318"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.APM.OTLPEndpoint, cfg.Deploy.Ports.OTLPHTTP = tc.configured, tc.port
			want := Endpoint{URL: tc.url, Configured: tc.configured != ""}
			if got := New(&cfg, nil, nil).endpoint(tc.host); got != want {
				t.Errorf("endpoint = %+v, want %+v", got, want)
			}
		})
	}
}

type fakeInventory struct {
	devices   []devices.Device
	sockets   []telemetry.HostSockets
	deviceErr error
	socketErr error
}

func (f fakeInventory) Devices(context.Context) ([]devices.Device, error) {
	return f.devices, f.deviceErr
}

func (f fakeInventory) HostSockets(context.Context) ([]telemetry.HostSockets, error) {
	return f.sockets, f.socketErr
}

func TestInstrumentation(t *testing.T) {
	cfg := config.Defaults()
	present, absent := true, false
	agents := []devices.Agent{{ID: 1, Status: "offline"}}
	f := fakeInventory{
		devices: []devices.Device{
			{ID: 20, Name: "z-old-edge", Agents: agents, Facts: edgeproto.HostFacts{Arch: "amd64"}},
			{ID: 99, Name: "no-edge"},
			{ID: 10, Name: "a-ready", Agents: agents, Facts: edgeproto.HostFacts{
				KernelVersion: "6.8.0-45-generic", Arch: "x86_64", Host: &edgeproto.HostSummary{BTF: &present},
			}},
			{ID: 40, Name: "c-running", Agents: agents, Facts: edgeproto.HostFacts{
				Host: &edgeproto.HostSummary{BTF: &absent, EBPFInstrumentation: "beyla"},
			}},
			{ID: 30, Name: "b-no-propagation", Agents: agents, Facts: edgeproto.HostFacts{
				KernelVersion: "5.15.0-100-generic", Arch: "arm64", Host: &edgeproto.HostSummary{BTF: &present},
			}},
			{ID: 50, Name: "d-unsupported", Agents: agents, Facts: edgeproto.HostFacts{
				Arch: "x86_64", Host: &edgeproto.HostSummary{BTF: &absent},
			}},
		},
		sockets: []telemetry.HostSockets{
			{DeviceID: 20, Host: "a-ready", Listeners: nil},
			{DeviceID: 10, Host: "old-name", Listeners: []telemetry.Socket{{Protocol: "tcp", Process: "api", Port: 8080}}},
			{DeviceID: 30, Listeners: []telemetry.Socket{{Protocol: "tcp", Process: "api", Port: 6060}}},
			{DeviceID: 40, Listeners: []telemetry.Socket{{Protocol: "tcp", Process: "api", Port: 7070}}},
			{DeviceID: 50, Listeners: []telemetry.Socket{{Protocol: "tcp", Process: "api", Port: 9090}}},
		},
	}
	call := func(f fakeInventory, role string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://picus.example.com:5280"+apiPath, nil)
		req = req.WithContext(httpapi.WithUser(req.Context(), auth.User{Role: role}))
		rec := httptest.NewRecorder()
		httpapi.ReadOnly(New(&cfg, f, f)).ServeHTTP(rec, req)
		return rec
	}
	decode := func(rec *httptest.ResponseRecorder) response {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
		}
		var got response
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	got := decode(call(f, "viewer"))
	if got.Endpoint != (Endpoint{URL: "http://picus.example.com:4318"}) || len(got.Hosts) != 5 {
		t.Fatalf("response = %+v", got)
	}
	a, b, c, d, z := got.Hosts[0], got.Hosts[1], got.Hosts[2], got.Hosts[3], got.Hosts[4]
	if a.DeviceID != 10 || a.Name != "a-ready" || a.Kernel != "6.8.0-45-generic" || a.Arch != "x86_64" || a.BTF == nil || !*a.BTF ||
		a.OBI != obiReady || !reflect.DeepEqual(a.Apps, []App{{Process: "api", Ports: []int{8080}}}) || !strings.Contains(a.OBIConfig, `context_propagation: "all"`) {
		t.Errorf("ready host = %+v", a)
	}
	if b.DeviceID != 30 || b.OBI != obiNoPropagation || b.Reason != reasonPropagation || b.OBIConfig == "" || strings.Contains(b.OBIConfig, "context_propagation") {
		t.Errorf("host without propagation = %+v", b)
	}
	if c.DeviceID != 40 || c.Running != "beyla" || c.OBI != obiRunning || c.OBIConfig == "" || strings.Contains(c.OBIConfig, "context_propagation") {
		t.Errorf("running host = %+v", c)
	}
	if d.DeviceID != 50 || d.OBI != obiUnsupported || len(d.Apps) != 1 || d.OBIConfig != "" {
		t.Errorf("unsupported host = %+v", d)
	}
	if z.DeviceID != 20 || z.OBI != obiUnknown || z.BTF != nil || z.Reason != reasonNotReported || z.Apps == nil || len(z.Apps) != 0 || z.OBIConfig != "" {
		t.Errorf("old Edge = %+v", z)
	}

	f.socketErr = errors.New("topology unavailable")
	degraded := decode(call(f, "viewer"))
	if len(degraded.Hosts) != len(got.Hosts) {
		t.Fatalf("lost hosts on socket failure: %+v", degraded)
	}
	for i, h := range degraded.Hosts {
		if h.DeviceID != got.Hosts[i].DeviceID || h.OBI != got.Hosts[i].OBI || h.Apps == nil || len(h.Apps) != 0 || h.OBIConfig != "" {
			t.Errorf("host on socket failure = %+v", h)
		}
	}

	f.deviceErr = errors.New("private inventory failure")
	if rec := call(f, "viewer"); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), f.deviceErr.Error()) {
		t.Errorf("device failure: status = %d, body = %s", rec.Code, rec.Body)
	}
	if rec := call(f, ""); rec.Code != http.StatusForbidden {
		t.Errorf("unprivileged request: status = %d, body = %s", rec.Code, rec.Body)
	}
	server := httpapi.New(nil, cfg, "test", nil, slog.Default(), nil, New(&cfg, f, f))
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, apiPath, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous request: status = %d, body = %s", rec.Code, rec.Body)
	}
}
