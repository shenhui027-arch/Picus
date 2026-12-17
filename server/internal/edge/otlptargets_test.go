package edge

import (
	"encoding/json"
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func TestOTLPConfiguredDestinations(t *testing.T) {
	p := newFakeProc(hostNS)
	p.files["10/environ"] = strings.Join([]string{
		"OTEL_SERVICE_NAME=cart",
		"OTEL_EXPORTER_OTLP_HEADERS=token=SECRET",
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://old:4318",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://user:SECRET@TRACES:443/SECRET?key=SECRET#SECRET",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://old:4318",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://cut:123",
	}, "\x00")
	p.files["10/cmdline"] = "java\x00-Dotel.exporter.otlp.endpoint=http://[::1]:4318/SECRET\x00-Dotel.exporter.otlp.logs.endpoint=logs:4317\x00-jar\x00app.jar\x00-Dotel.exporter.otlp.traces.endpoint=http://spoof\x00"
	got := newServiceIdentities(p).of(10)
	want := [3]edgeproto.OTLPTarget{
		{Signal: "traces", Endpoint: "https://traces:443", Source: "env", Scope: "signal"},
		{Signal: "metrics", Endpoint: "http://[::1]:4318", Source: "jvm", Scope: "global"},
		{Signal: "logs", Endpoint: "logs:4317", Source: "jvm", Scope: "signal"},
	}
	if got == nil || got.OTLPTargets != want {
		t.Fatal("incorrect OTLP precedence or redaction")
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data), "SECRET") {
		t.Fatal("unsafe identity payload")
	}
	p.files["11/environ"] = "OTEL_EXPORTER_OTLP_ENDPOINT=http://only:4318\x00"
	if newServiceIdentities(p).of(11) != nil {
		t.Fatal("configuration invented an identity")
	}
	p.files["12/environ"] = "OTEL_SERVICE_NAME=foo\x00OTEL_EXPORTER_OTLP_ENDPOINT=http://base:4318\x00OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=file:///SECRET\x00"
	id := newServiceIdentities(p).of(12)
	if id.OTLPTargets[0] != (edgeproto.OTLPTarget{}) || id.OTLPTargets[1].Endpoint != "http://base:4318" {
		t.Fatal("invalid override incorrectly fell back")
	}
}

func TestOTLPEndpointExclusions(t *testing.T) {
	for i, raw := range []string{"https://:443", "ftp://example", "http://foo:0", "https://example:65536", "bad:port", "http://[fe80::1%25eth0]:4317", "token@host:4318", "collector:4317/path", "http://a..b", "http://x\n.example", "http://" + strings.Repeat("a", 256)} {
		if edgeproto.SafeOTLPEndpoint(raw) != "" {
			t.Error("unsafe endpoint accepted", i)
		}
	}
	data, err := json.Marshal(edgeproto.ServiceIdentity{Name: "cart"})
	if err != nil || strings.Contains(string(data), "otlp_targets") {
		t.Fatal("empty configuration changed legacy wire format")
	}
}
