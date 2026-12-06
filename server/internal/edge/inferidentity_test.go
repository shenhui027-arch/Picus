package edge

import (
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func TestSystemdUnit(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for name, c := range map[string]struct{ cgroup, want string }{
		"unified":            {"0::/system.slice/order.service\n", "order"},
		"v1 named hierarchy": {"12:cpu,cpuacct:/system.slice/billing.service\n1:name=systemd:/system.slice/billing.service\n", "billing"},
		"hybrid prefers 0::": {"1:name=systemd:/system.slice/a.service\n0::/system.slice/b.service\n", "b"},
		"empty unified":      {"0::/\n1:name=systemd:/system.slice/c.service\n", "c"},
		"template instance":  {"0::/system.slice/system-worker.slice/worker@2.service\n", "worker"},
		"user service":       {"0::/user.slice/user-1000.slice/user@1000.service/app.slice/notes.service\n", "notes"},
		"user manager":       {"0::/user.slice/user-1000.slice/user@1000.service/init.scope\n", ""},
		"login session":      {"0::/user.slice/user-0.slice/session-3.scope\n", ""},
		"sshd":               {"0::/system.slice/sshd.service\n", ""},
		"cron":               {"0::/system.slice/cron.service\n", ""},
		"systemd family":     {"0::/system.slice/systemd-journald.service\n", ""},
		"runtime":            {"0::/system.slice/containerd.service\n", ""},
		"kubelet":            {"0::/system.slice/kubelet.service\n", ""},
		"docker container":   {"0::/system.slice/docker-" + id + ".scope\n", ""},
		"container in unit":  {"0::/system.slice/containerd.service/kubepods-pod1.slice/cri-containerd-" + id + ".scope\n", ""},
		"escaped name":       {"0::/system.slice/my\\x2dapp.service\n", ""},
		"no systemd":         {"0::/\n", ""},
		"garbage":            {"nonsense", ""},
	} {
		if got := systemdUnit([]byte(c.cgroup)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestJVMNames(t *testing.T) {
	for name, c := range map[string]struct {
		args        string
		spring, jar string
	}{
		"system property":      {"/usr/bin/java -Xmx1g -Dspring.application.name=orders -jar /opt/o/order-service-1.2.0.jar", "orders", "order-service"},
		"program argument":     {"java -jar app.jar --spring.application.name=payment --server.port=8080", "payment", ""},
		"jar with version":     {"java -jar /srv/order-service-1.2.0.jar", "", "order-service"},
		"snapshot":             {"java -jar inventory-0.0.1-SNAPSHOT.jar", "", "inventory"},
		"release qualifier":    {"java -jar gateway-2.3.4.RELEASE.jar", "", "gateway"},
		"v version":            {"java -jar billing-v2.jar", "", "billing"},
		"no version":           {"java -jar ruoyi-admin.jar", "", "ruoyi-admin"},
		"digits in the name":   {"java -jar log4j2-bridge.jar", "", "log4j2-bridge"},
		"generic jar":          {"java -jar /app/app.jar", "", ""},
		"generic with version": {"java -jar application-1.0.jar", "", ""},
		"main class":           {"java -cp lib/* kafka.Kafka config/server.properties", "", ""},
		"placeholder":          {"java -Dspring.application.name=${APP} -jar a-svc.jar", "", "a-svc"},
		"blank":                {"java -Dspring.application.name= -jar a-svc.jar", "", "a-svc"},
		"not java":             {"node server.js --spring.application.name=x", "", ""},
		"empty":                {"", "", ""},
	} {
		var args []string
		if c.args != "" {
			args = strings.Fields(c.args)
		}
		spring, jar := jvmNames(args)
		if spring != c.spring || jar != c.jar {
			t.Errorf("%s: %q %q, want %q %q", name, spring, jar, c.spring, c.jar)
		}
	}
}

func TestInferIdentity(t *testing.T) {
	java := strings.Fields("java -jar order-service-1.0.0.jar")
	spring := strings.Fields("java -Dspring.application.name=orders -jar order-service-1.0.0.jar")
	for name, c := range map[string]struct {
		args []string
		unit string
		want *edgeproto.ServiceIdentity
	}{
		"spring first": {spring, "order", &edgeproto.ServiceIdentity{Name: "orders", Source: edgeproto.IdentitySourceJVM}},
		"unit then":    {java, "order", &edgeproto.ServiceIdentity{Name: "order", Source: edgeproto.IdentitySourceSystemd}},
		"jar last":     {java, "", &edgeproto.ServiceIdentity{Name: "order-service", Source: edgeproto.IdentitySourceJVM}},
		"unit only":    {[]string{"/usr/bin/python3", "serve.py"}, "report", &edgeproto.ServiceIdentity{Name: "report", Source: edgeproto.IdentitySourceSystemd}},
		"nothing":      {[]string{"/usr/bin/python3", "serve.py"}, "", nil},
	} {
		got := inferIdentity(c.args, c.unit)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// An OpenTelemetry identity is never replaced by an inferred one; a container's processes are
// asked for their OpenTelemetry identity first, and the systemd unit is a host process's only.
func TestInferredServiceIdentities(t *testing.T) {
	p := newFakeProc(hostNS)
	p.files["20/environ"] = "OTEL_SERVICE_NAME=api\x00"
	p.files["20/cmdline"] = "java\x00-jar\x00other-1.0.jar\x00"
	p.files["20/cgroup"] = "0::/system.slice/other.service\n"
	p.files["21/environ"] = "PASSWORD=x\x00"
	p.files["21/cmdline"] = "/usr/bin/java\x00-Ddb.password=secret\x00-jar\x00/opt/billing-2.1.0.jar\x00"
	p.files["21/cgroup"] = "0::/system.slice/billing.service\n"
	p.files["22/cmdline"] = "/usr/bin/node\x00server.js\x00"
	p.files["22/cgroup"] = "0::/system.slice/web.service\n"
	p.files["23/cmdline"] = "/usr/sbin/sshd\x00-D\x00"
	p.files["23/cgroup"] = "0::/system.slice/sshd.service\n"
	ids := newServiceIdentities(p)
	for pid, want := range map[int32]*edgeproto.ServiceIdentity{
		20: {Name: "api"},
		21: {Name: "billing", Source: edgeproto.IdentitySourceSystemd},
		22: {Name: "web", Source: edgeproto.IdentitySourceSystemd},
		23: nil,
		99: nil,
	} {
		got := ids.listener(pid)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%d: %+v, want %+v", pid, got, want)
		}
	}
	ids.listener(21)
	if p.reads["21/cmdline"] != 1 {
		t.Errorf("cmdline read %d times", p.reads["21/cmdline"])
	}
	// In a container only the JVM is asked, and only after every OpenTelemetry identity.
	if got := ids.container([]int32{22, 21}); got == nil || *got != (edgeproto.ServiceIdentity{Name: "billing", Source: edgeproto.IdentitySourceJVM}) {
		t.Errorf("container: %+v", got)
	}
	if got := ids.container([]int32{21, 20}); got == nil || *got != (edgeproto.ServiceIdentity{Name: "api"}) {
		t.Errorf("container with OpenTelemetry: %+v", got)
	}
	if got := ids.container([]int32{22}); got != nil {
		t.Errorf("container without a JVM: %+v", got)
	}
}

// OpenTelemetry's Java agent also takes its identity from JVM system properties, which win over
// the environment variables and over anything inferred; program arguments are not properties.
func TestJVMOpenTelemetryProperties(t *testing.T) {
	p := newFakeProc(hostNS)
	p.files["50/cmdline"] = "java\x00-Dotel.service.name=orders\x00-Dotel.resource.attributes=service.namespace=shop,deployment.environment=prod\x00" +
		"-Dspring.application.name=other\x00-Ddb.password=secret\x00-jar\x00order-1.0.jar\x00"
	p.files["51/environ"] = "OTEL_SERVICE_NAME=from-env\x00OTEL_RESOURCE_ATTRIBUTES=service.namespace=env-ns\x00"
	p.files["51/cmdline"] = "/usr/bin/java\x00-Dotel.resource.attributes=service.name=prop,service.namespace=prop-ns\x00-cp\x00lib/*\x00com.example.Main\x00"
	p.files["52/cmdline"] = "java\x00-jar\x00billing-2.0.jar\x00-Dotel.service.name=not-a-property\x00"
	p.files["53/cmdline"] = "java\x00-Dotel.resource.attributes=service.name=attr%20name\x00-jar\x00a.jar\x00"
	p.deny["53/environ"] = true
	p.files["54/cmdline"] = "node\x00-Dotel.service.name=x\x00server.js\x00"
	ids := newServiceIdentities(p)
	for pid, want := range map[int32]*edgeproto.ServiceIdentity{
		50: {Name: "orders", Namespace: "shop", Environment: "prod"},
		51: {Name: "from-env", Namespace: "prop-ns"},
		52: {Name: "billing", Source: edgeproto.IdentitySourceJVM},
		53: {Name: "attr name"},
		54: nil,
	} {
		got := ids.listener(pid)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%d: %+v, want %+v", pid, got, want)
		}
	}
	if ids.denied == nil {
		t.Error("an unreadable environment is not reported")
	}
	if p.reads["50/cmdline"] != 1 {
		t.Errorf("cmdline read %d times", p.reads["50/cmdline"])
	}
}
