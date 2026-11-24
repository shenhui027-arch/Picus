package devices

import (
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

// TestDaemonSetManifest is the static check of the generated manifest: every document must strictly
// decode into its Kubernetes type, and the properties that keep the Edge outbound-only and
// low-privilege must hold.
func TestDaemonSetManifest(t *testing.T) {
	cases := []DaemonSetParams{
		{Server: "https://picus.example.com", Image: "registry.example.com/picus-edge:0.1.0"},
		{Server: "https://picus.example.com/prefix/", Image: "reg.io/picus-edge@sha256:abc123", Namespace: "ops-edge", Socket: "/run/containerd/containerd.sock"},
		{Server: "http://10.0.0.5:8080", Image: "picus-edge:dev", Socket: "/var/run/docker.sock"},
	}
	for _, p := range cases {
		out, err := RenderDaemonSet(p)
		if err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
		var kinds []string
		for _, doc := range strings.Split(string(out), "\n---\n") {
			var meta struct{ Kind string }
			if err := yaml.Unmarshal([]byte(doc), &meta); err != nil {
				t.Fatalf("%+v: %v", p, err)
			}
			kinds = append(kinds, meta.Kind)
			var strict func(any) error = func(into any) error { return yaml.UnmarshalStrict([]byte(doc), into) }
			switch meta.Kind {
			case "Namespace":
				err = strict(&corev1.Namespace{})
			case "ServiceAccount":
				var sa corev1.ServiceAccount
				if err = strict(&sa); err == nil && (sa.AutomountServiceAccountToken == nil || *sa.AutomountServiceAccountToken) {
					t.Errorf("%+v: service account token is mounted", p)
				}
			case "DaemonSet":
				var ds appsv1.DaemonSet
				if err = strict(&ds); err == nil {
					checkDaemonSet(t, p, ds)
				}
			default:
				t.Errorf("%+v: unexpected kind %q (no Service, Role or binding belongs here)", p, meta.Kind)
			}
			if err != nil {
				t.Errorf("%+v: %s does not decode strictly: %v", p, meta.Kind, err)
			}
		}
		if strings.Join(kinds, ",") != "Namespace,ServiceAccount,DaemonSet" {
			t.Errorf("%+v: kinds %v", p, kinds)
		}
	}

	for _, p := range []DaemonSetParams{
		{Server: "ftp://x", Image: "a"},
		{Server: "https://u:p@x", Image: "a"},
		{Server: "https://x", Image: "a\nb: c"},
		{Server: "https://x", Image: "a", Namespace: "Bad_NS"},
		{Server: "https://x", Image: "a", Socket: "/run/../etc/x.sock"},
		{Server: "https://x", Image: "a", Socket: "/x.sock"},
		{Server: "https://x", Image: "a", Socket: "/run/a\"b.sock"},
	} {
		if _, err := RenderDaemonSet(p); err == nil {
			t.Errorf("%+v was accepted", p)
		}
	}
}

func checkDaemonSet(t *testing.T, p DaemonSetParams, ds appsv1.DaemonSet) {
	t.Helper()
	spec := ds.Spec.Template.Spec
	if spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
		t.Errorf("%+v: pod mounts the service account token", p)
	}
	if len(spec.Containers) != 1 {
		t.Fatalf("%+v: %d containers", p, len(spec.Containers))
	}
	c := spec.Containers[0]
	if len(c.Ports) != 0 {
		t.Errorf("%+v: container declares ports", p)
	}
	if sc := c.SecurityContext; sc == nil || (sc.Privileged != nil && *sc.Privileged) || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Errorf("%+v: container is privileged or may escalate", p)
	} else if caps := sc.Capabilities; caps == nil || !slices.Equal(caps.Drop, []corev1.Capability{"ALL"}) ||
		!slices.Equal(caps.Add, []corev1.Capability{"SYS_PTRACE", "DAC_READ_SEARCH"}) {
		t.Errorf("%+v: unexpected container capabilities: %+v", p, caps)
	}
	tokenFromSecret, containers, scriptsOff, k8sRuntime := false, false, false, false
	for _, e := range c.Env {
		switch e.Name {
		case "PICUS_EDGE_TOKEN":
			tokenFromSecret = e.Value == "" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil
		case "PICUS_EDGE_COLLECT_CONTAINERS":
			containers = true
		case "PICUS_EDGE_ALLOW_SKILL_SCRIPTS":
			scriptsOff = e.Value == "false"
		case "PICUS_EDGE_RUNTIME":
			k8sRuntime = e.Value == "k8s"
		}
	}
	if !tokenFromSecret {
		t.Errorf("%+v: the token is not read from a Secret", p)
	}
	if containers != (p.Socket != "") {
		t.Errorf("%+v: container collection = %v", p, containers)
	}
	if !scriptsOff {
		t.Errorf("%+v: script tools are not disabled by default", p)
	}
	if !k8sRuntime {
		t.Errorf("%+v: DaemonSet Edge does not declare its runtime", p)
	}
	for _, v := range spec.Volumes {
		if v.HostPath == nil {
			t.Errorf("%+v: volume %s is not a hostPath", p, v.Name)
		}
	}
	for _, m := range c.VolumeMounts {
		if m.Name != "state" && !m.ReadOnly {
			t.Errorf("%+v: host mount %s is writable", p, m.Name)
		}
	}
}
