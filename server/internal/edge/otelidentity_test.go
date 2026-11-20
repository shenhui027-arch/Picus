package edge

import (
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func TestParseServiceIdentity(t *testing.T) {
	for name, c := range map[string]struct {
		environ string
		want    *edgeproto.ServiceIdentity
	}{
		"service name wins": {"OTEL_RESOURCE_ATTRIBUTES=service.name=other,service.namespace=shop\x00OTEL_SERVICE_NAME=cart\x00",
			&edgeproto.ServiceIdentity{Name: "cart", Namespace: "shop"}},
		"from the attributes": {"OTEL_RESOURCE_ATTRIBUTES= service.name = checkout , deployment.environment=prod\x00",
			&edgeproto.ServiceIdentity{Name: "checkout", Environment: "prod"}},
		"blank name falls back": {"OTEL_SERVICE_NAME= \x00OTEL_RESOURCE_ATTRIBUTES=service.name=ad\x00",
			&edgeproto.ServiceIdentity{Name: "ad"}},
		"newer environment key wins": {"OTEL_SERVICE_NAME=a\x00OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=new,deployment.environment=old\x00",
			&edgeproto.ServiceIdentity{Name: "a", Environment: "new"}},
		"percent-encoded": {"OTEL_RESOURCE_ATTRIBUTES=service.name=my%20svc,service.namespace=a%2Cb\x00",
			&edgeproto.ServiceIdentity{Name: "my svc", Namespace: "a,b"}},
		"only a namespace": {"OTEL_RESOURCE_ATTRIBUTES=service.namespace=shop\x00", nil},
		"lookalike keys":   {"OTEL_SERVICE_NAME_SUFFIX=x\x00MY_OTEL_SERVICE_NAME=y\x00otel_service_name=z\x00", nil},
		"cut last entry":   {"PATH=/bin\x00OTEL_SERVICE_NAME=partial", nil},
		"empty":            {"", nil},
	} {
		got := parseServiceIdentity([]byte(c.environ))
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	long := parseServiceIdentity([]byte("OTEL_SERVICE_NAME=" + strings.Repeat("é", 200) + "\x00"))
	if long == nil || len(long.Name) > edgeproto.MaxContainerString {
		t.Errorf("long name: %+v", long)
	}
}

// Of a process's environment only the two OpenTelemetry variables are read out; a process that
// may not be read is remembered, one that has exited is not.
func TestServiceIdentities(t *testing.T) {
	p := newFakeProc(hostNS)
	p.files["10/environ"] = "DB_PASSWORD=hunter2\x00OTEL_SERVICE_NAME=api\x00AWS_SECRET_ACCESS_KEY=k\x00"
	p.files["11/environ"] = "PASSWORD=x\x00"
	p.files["12/environ"] = "OTEL_SERVICE_NAME=worker\x00"
	p.deny["13/environ"] = true
	ids := newServiceIdentities(p)
	if got := ids.of(10); got == nil || *got != (edgeproto.ServiceIdentity{Name: "api"}) {
		t.Errorf("10: %+v", got)
	}
	ids.of(10)
	if p.reads["10/environ"] != 1 {
		t.Errorf("read %d times", p.reads["10/environ"])
	}
	if ids.of(0) != nil || ids.of(11) != nil || ids.of(99) != nil || ids.denied != nil {
		t.Errorf("no identity: denied %v", ids.denied)
	}
	if ids.of(13) != nil || ids.denied == nil || strings.Contains(ids.denied.Error(), "hunter2") {
		t.Errorf("denied: %v", ids.denied)
	}
	// A container answers with the first of its processes that has an identity.
	if got := ids.container([]int32{11, 13, 12}); got == nil || got.Name != "worker" {
		t.Errorf("container: %+v", got)
	}
	if ids.container(nil) != nil {
		t.Error("a container without processes has an identity")
	}
}
