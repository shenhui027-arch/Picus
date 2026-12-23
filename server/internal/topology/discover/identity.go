package discover

import (
	"cmp"
	"regexp"
	"slices"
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

func exitedOneShot(c edgeproto.Container) bool {
	return c.State == "exited" &&
		(strings.EqualFold(strings.TrimSpace(c.Labels["picus.lifecycle"]), "oneshot") ||
			strings.EqualFold(strings.TrimSpace(c.Labels[edgeproto.LabelComposeOneoff]), "true"))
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

// KnownService is a service known by an identity of its own: from the traces, a process's
// OpenTelemetry identity or a picus.service label.
type KnownService struct {
	Name, Namespace, Environment string
	// Where it is known to run: the keys of the host nodes it runs on in the topology, and the host
	// names its traces report (host.name). Empty when nothing places it.
	HostKeys, HostNames []string
}

// AlignInferred moves the services an observation inferred (AttrIdentitySource "label", "jvm" or
// "systemd") onto the known service they are: an inferred service whose key no known service has,
// while exactly one known service has its name and that one has no namespace, takes that service's
// key. The inferred namespace then only says which application it belongs to (the belongs_to edge
// stays); the node no longer sets namespace, environment or identity source, which are the known
// service's. A name known in several namespaces, or in one other than none, is left alone, as is a
// move onto a key another node of the observation has or several inferred services would take.
// The known service must also be known to run on the observed host (#722): a bare name matching a
// service placed only on other hosts, or placed nowhere, says nothing about whether it is the same
// service, so the inferred identity stays. An inferred environment must match the known one if
// present. The host's listener entries follow the move.
func AlignInferred(o Observation, known []KnownService) Observation {
	keys := map[string]bool{}
	byName := map[string][]KnownService{}
	for _, s := range known {
		keys[ServiceKey(s.Namespace, s.Environment, s.Name)] = true
		byName[s.Name] = append(byName[s.Name], s)
	}
	taken := map[string]int{}
	for _, n := range o.Nodes {
		if n.Kind == KindService {
			taken[n.Key]++
		}
	}
	moves := map[int]string{}
	targets := map[string]int{}
	for i, n := range o.Nodes {
		source, _ := n.Attrs[AttrIdentitySource].(string)
		if n.Kind != KindService || !IsInferredSource(source) || keys[n.Key] {
			continue
		}
		candidates := byName[n.Name]
		if len(candidates) != 1 || candidates[0].Namespace != "" || !runsHere(candidates[0], o) {
			continue
		}
		if env, _ := n.Attrs[AttrEnvironment].(string); env != "" && env != candidates[0].Environment {
			continue
		}
		target := ServiceKey("", candidates[0].Environment, n.Name)
		if target == n.Key || taken[target] > 0 {
			continue
		}
		moves[i] = target
		targets[target]++
	}
	if len(moves) == 0 {
		return o
	}
	renamed := map[string]string{}
	nodes := make([]Node, len(o.Nodes))
	copy(nodes, o.Nodes)
	for i, target := range moves {
		if targets[target] > 1 {
			continue
		}
		n := nodes[i]
		renamed[n.Key] = target
		attrs := make(map[string]any, len(n.Attrs))
		for k, v := range n.Attrs {
			if k != AttrNamespace && k != AttrEnvironment && k != AttrIdentitySource {
				attrs[k] = v
			}
		}
		n.Key, n.Attrs = target, attrs
		nodes[i] = n
	}
	for i, n := range nodes {
		listeners, ok := n.Attrs["listeners"].([]map[string]any)
		if n.Kind != KindHost || !ok {
			continue
		}
		moved := make([]map[string]any, len(listeners))
		for j, l := range listeners {
			moved[j] = l
			if key, _ := l[AttrListenerService].(string); renamed[key] != "" {
				entry := make(map[string]any, len(l))
				for k, v := range l {
					entry[k] = v
				}
				entry[AttrListenerService] = renamed[key]
				moved[j] = entry
			}
		}
		attrs := make(map[string]any, len(n.Attrs))
		for k, v := range n.Attrs {
			attrs[k] = v
		}
		attrs["listeners"] = moved
		nodes[i].Attrs = attrs
	}
	o.Nodes = nodes
	return o
}

// runsHere says whether the known service is placed on a host of the observation. When host keys
// are available, one must match. Otherwise a traced hostname can match a host's name.
func runsHere(s KnownService, o Observation) bool {
	for _, n := range o.Nodes {
		if n.Kind != KindHost {
			continue
		}
		if slices.Contains(s.HostKeys, n.Key) {
			return true
		}
		if len(s.HostKeys) != 0 {
			continue
		}
		var names []string
		for _, a := range n.Aliases {
			if a.Type == AliasHostname {
				names = append(names, a.Value)
			}
		}
		for _, name := range s.HostNames {
			other, ok := normHostname(name)
			if ok && slices.ContainsFunc(names, func(self string) bool { return sameHost(self, other) }) {
				return true
			}
		}
	}
	return false
}

// IsInferredSource distinguishes a placement hint from an explicit service identity.
func IsInferredSource(source string) bool {
	switch source {
	case edgeproto.IdentitySourceLabel, edgeproto.IdentitySourceJVM, edgeproto.IdentitySourceSystemd:
		return true
	}
	return false
}
