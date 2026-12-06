package discover

import (
	"cmp"
	"regexp"
	"strings"

	"picus/internal/edgeproto"
	"picus/internal/topology/catalog"
)

// Services without OpenTelemetry. A process that does not name its service through
// OpenTelemetry may still be one, by an inferred identity (edgeproto.ServiceIdentity.Inferred):
//
//   - a container's Compose or Kubernetes labels (labelIdentity);
//   - a JVM's spring.application.name or jar, or a host process's systemd unit, as the Edge reads them.
//
// An inferred identity makes the same service node an OpenTelemetry one would, keyed by
// ServiceKey(namespace, "", name), so a traced service of that key is the same node; a traced
// service of another name stays a node of its own. It is never taken for a process or container
// recognized as a middleware, collector or tool (notServices): those are components, not services.

// labelIdentity is the service a container's labels name: its Compose service in its Compose
// project, else its Kubernetes app.kubernetes.io/name or app label, part of app.kubernetes.io/part-of,
// else the Deployment or StatefulSet its pod name says it belongs to. The Kubernetes namespace is
// no application and is not used. nil when none says.
func labelIdentity(c edgeproto.Container) *edgeproto.ServiceIdentity {
	label := func(key string) string { return strings.TrimSpace(c.Labels[key]) }
	name, namespace := label(edgeproto.LabelComposeService), label(edgeproto.LabelComposeProject)
	if name == "" {
		name = cmp.Or(label(edgeproto.LabelKubeName), label(edgeproto.LabelApp), podWorkload(c.Pod))
		namespace = label(edgeproto.LabelKubePartOf)
	}
	if name == "" {
		return nil
	}
	return &edgeproto.ServiceIdentity{Name: name, Namespace: namespace, Source: edgeproto.IdentitySourceLabel}
}

// Kubernetes names a Deployment's pods <deployment>-<pod-template-hash>-<5 characters> and a
// StatefulSet's <statefulset>-<ordinal>; the generated parts use its safe alphabet (no vowels, no
// 0, 1 or 3).
var (
	deploymentPod  = regexp.MustCompile(`^(.+)-[bcdfghjklmnpqrstvwxz2456789]{6,10}-[bcdfghjklmnpqrstvwxz2456789]{5}$`)
	statefulSetPod = regexp.MustCompile(`^(.+)-\d+$`)
)

// podWorkload is the workload a pod's name says it belongs to, "" when it says none.
func podWorkload(pod string) string {
	for _, pattern := range []*regexp.Regexp{deploymentPod, statefulSetPod} {
		if m := pattern.FindStringSubmatch(pod); m != nil {
			return m[1]
		}
	}
	return ""
}

// notServices are the processes (host pids) and containers that are a middleware, a collector or
// a tool, or that something points at as one; an inferred identity is not taken for them.
type notServices struct {
	pids       map[int32]bool
	containers map[string]bool
}

// componentRole says a recognition makes a listening process a component rather than a service.
func componentRole(rec Recognition) bool {
	switch rec.Role {
	case RoleMiddleware, RoleCollector, RoleTool, RoleUnidentified:
		return true
	}
	return false
}

// findNotServices collects them from the recognized listening processes and, for a container
// whose processes listen on nothing visible, from its declared component, image and ports.
func findNotServices(c *catalog.Catalog, groups []listenerGroup, containers map[string]edgeproto.Container) notServices {
	out := notServices{pids: map[int32]bool{}, containers: map[string]bool{}}
	for _, g := range groups {
		if !componentRole(g.rec) {
			continue
		}
		for _, l := range g.sockets {
			if l.Container != "" {
				out.containers[l.Container] = true
			} else if l.PID > 0 {
				out.pids[l.PID] = true
			}
		}
	}
	for id, container := range containers {
		if out.containers[id] {
			continue
		}
		if rec, _ := declaredComponent(c, container.Labels); rec.Role != "" {
			out.containers[id] = true
			continue
		}
		ports := make([]int, 0, len(container.Ports))
		for _, p := range container.Ports {
			ports = append(ports, int(p.ContainerPort))
		}
		if componentRole(recognizeProcess(c, "", container.Image, ports)) {
			out.containers[id] = true
		}
	}
	return out
}

// identitySource is how an identity is known, as AttrIdentitySource and the runs_on edge's via
// record it: "otel" for the process's own OpenTelemetry identity, else its edgeproto.IdentitySource*.
func identitySource(s *edgeproto.ServiceIdentity) string {
	if s.Inferred() {
		return s.Source
	}
	return "otel"
}
