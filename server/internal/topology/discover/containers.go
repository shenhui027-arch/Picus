package discover

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// Container collection states, in the host's AttrContainers.
const (
	ContainersCollected  = "collected"   // the runtime was read; dropped/incomplete qualify the list
	ContainersNotEnabled = "not_enabled" // the machine's owner did not turn collection on
	ContainersFailed     = "failed"      // collection is on but the runtime could not be read
	ContainersUnknown    = "unknown"     // the Edge has not reported container collection
)

// containerIDPrefix is how long the short id is that Docker uses as a container's default host name.
const containerIDPrefix = 12

// ContainersState is the collection state an Edge's report implies.
func ContainersState(seen edgeproto.HostObservation) (state, reason, detail string) {
	if seen.Containers != nil {
		return ContainersCollected, "", ""
	}
	raw, ok := seen.Missing["containers"]
	if !ok {
		return ContainersUnknown, "", ""
	}
	reason, detail = splitReason(raw)
	if reason == edgeproto.MissingNotEnabled {
		return ContainersNotEnabled, reason, detail
	}
	return ContainersFailed, reason, detail
}

// hostContainers makes a node for each container the Edge listed, running on the host, and ties
// the traced services whose host.name names one of those containers (see ContainerNames) to it and
// to the host. It records the collection state on the host either way, and returns the ids of the
// containers a traced service was tied to.
func hostContainers(b *builder, self *Node, seen edgeproto.HostObservation, services []ServiceHost) map[string]bool {
	traced := map[string]bool{}
	state, reason, detail := ContainersState(seen)
	if state != ContainersCollected {
		self.Attrs[AttrContainers] = map[string]any{"state": state, "reason": reason, "detail": detail}
		return traced
	}
	inventory := map[string]any{"state": state, "count": len(seen.Containers), "dropped": seen.Truncated["containers"]}
	// A second runtime may have failed even when the first returned a valid list.
	if seen.Incomplete["containers"] != "" {
		inventory["incomplete"] = true
	}
	self.Attrs[AttrContainers] = inventory

	for _, c := range seen.Containers {
		if c.ID == "" {
			continue
		}
		ref := "ct:" + c.ID
		attrs := map[string]any{AttrImage: c.Image, AttrContainerState: c.State, AttrRuntime: c.Runtime, AttrPod: c.Pod, AttrNamespace: c.Namespace,
			AttrContainerHostname: c.Hostname}
		if c.StartedAt != nil {
			attrs[AttrStartedAt] = c.StartedAt.UTC().Format(time.RFC3339)
		}
		if c.Ports != nil {
			attrs[AttrPorts] = c.Ports
		}
		if len(c.Networks) > 0 {
			networks := make([]map[string]any, 0, len(c.Networks))
			for _, network := range c.Networks {
				aliases := map[string]bool{}
				for _, alias := range network.Aliases {
					if alias = strings.ToLower(strings.TrimSpace(alias)); alias != "" {
						aliases[alias] = true
					}
				}
				networks = append(networks, map[string]any{
					"name": network.Name, "ip": network.IP, "ipv6": network.IPv6, "aliases": sortedSet(aliases),
				})
			}
			attrs[AttrNetworks] = networks
		}
		name := c.Name
		if name == "" {
			name = c.ID[:min(len(c.ID), containerIDPrefix)]
		}
		b.node(Node{Ref: ref, Kind: KindContainer, Key: c.ID, Owner: self.Ref, Name: name, Attrs: attrs})
		b.edge(ref, self.Ref, RunsOn, map[string]any{"via": "runtime"})
	}

	for _, h := range services {
		if h.Service == "" {
			continue
		}
		var refs []string
		for _, c := range seen.Containers {
			if c.ID != "" && NewContainerNames([]string{c.ID}, []string{c.Pod, c.Hostname}).Has(h.Host) {
				refs = append(refs, "ct:"+c.ID)
				traced[c.ID] = true
			}
		}
		if len(refs) == 0 {
			continue
		}
		key := ServiceKey(h.Namespace, h.Environment, h.Service)
		svc := "svc:" + key
		b.node(Node{Ref: svc, Kind: KindService, Key: key, Name: h.Service, Weak: true,
			Attrs: map[string]any{AttrNamespace: h.Namespace, AttrEnvironment: h.Environment}})
		for _, ref := range refs {
			b.edge(svc, ref, RunsOn, map[string]any{"via": "trace", "host_name": h.Host})
		}
		b.edge(svc, self.Ref, RunsOn, map[string]any{"via": "container", "host_name": h.Host})
	}
	return traced
}

// identityRunsOn ties services to where they run by what the processes say of themselves, which
// needs no trace to carry a host name:
//
//   - a container whose processes name an OpenTelemetry identity (Container.Service): its service
//     svc:<ServiceKey(namespace, environment, name)> runs_on the container (via "otel") and the
//     host (via "container"); a container of a collected list only;
//   - a container labelled picus.service=<name> and without an identity: the same with
//     ServiceKey("", "", name), via "declared". When both are there and the names differ, the
//     identity wins and a "declared_conflict" note names the container, both names;
//   - a container labelled picus.depends_on=<a>,<b>: depends_on edges (via "declared") from its
//     service (else the container) to svc:<ServiceKey(namespace, environment, target)>, namespace
//     and environment those of its service; at most 16 targets, blank ones skipped;
//   - a container without either, whose labels name a service (labelIdentity), or whose processes
//     an identity is inferred for (a JVM's): the same, via "label" or the inferred identity's
//     source; not for a container that is a component (notServices) or that a traced service was
//     tied to by its host name (traced), or a one-shot container that has exited;
//   - a host listener with a service identity: its service runs_on the host, with the identity
//     source and process name in the detail. A container listener with an explicit OpenTelemetry
//     identity also places its service on the host when the container node is missing. Inferred
//     listener identities apply only to host processes that are not components.
//
// Service nodes are weak, as hostContainers makes them, and record how they are known in
// AttrIdentitySource; a service with a namespace belongs_to the application of that namespace.
// Declared edges never replace observed ones, they are edges of their own.
func identityRunsOn(b *builder, self *Node, seen edgeproto.HostObservation, traced map[string]bool, components notServices) {
	service := func(name, ns, env, source string) string {
		key := ServiceKey(ns, env, name)
		ref := "svc:" + key
		b.node(Node{Ref: ref, Kind: KindService, Key: key, Name: name, Weak: true,
			Attrs: map[string]any{AttrNamespace: ns, AttrEnvironment: env, AttrIdentitySource: source}})
		if ns != "" {
			appKey := joinKey(env, ns)
			appRef := "app:" + appKey
			b.node(Node{Ref: appRef, Kind: KindApplication, Key: appKey, Name: ns, Weak: true,
				Attrs: map[string]any{AttrNamespace: ns, AttrEnvironment: env}})
			b.edge(ref, appRef, BelongsTo, map[string]any{"via": source})
		}
		return ref
	}
	for _, l := range seen.Listeners {
		if l.Service == nil || l.Service.Name == "" || InfrastructureProcess(l.Process) ||
			l.Service.Inferred() && components.pids[l.PID] {
			continue
		}
		if l.Container != "" && (l.Service.Inferred() || b.has("ct:"+l.Container)) {
			continue
		}
		via := identitySource(l.Service)
		svc := service(l.Service.Name, l.Service.Namespace, l.Service.Environment, via)
		if edge := b.edge(svc, self.Ref, RunsOn, map[string]any{"via": via, "process": l.Process}); edge != nil {
			addOTLPTargets(edge, l.Service)
			processes, _ := edge.Detail[AttrServiceProcesses].([]string)
			if l.Process != "" && !slices.Contains(processes, l.Process) {
				edge.Detail[AttrServiceProcesses] = append(processes, l.Process)
			}
			socket := l.Protocol + "/" + strconv.Itoa(int(l.Port))
			listeners, _ := edge.Detail[AttrServiceListeners].([]string)
			if l.Port > 0 && !slices.Contains(listeners, socket) {
				edge.Detail[AttrServiceListeners] = append(listeners, socket)
			}
		}
	}

	if state, _, _ := ContainersState(seen); state != ContainersCollected {
		return
	}
	for _, c := range seen.Containers {
		ct := "ct:" + c.ID
		if !b.has(ct) {
			continue
		}
		declared := strings.TrimSpace(c.Labels["picus.service"])
		name, ns, env, via := declared, "", "", "declared"
		if identity := c.Service; identity != nil && identity.Name != "" && !identity.Inferred() {
			name, ns, env, via = identity.Name, identity.Namespace, identity.Environment, "otel"
			if declared != "" && declared != name {
				container := c.Name
				if container == "" {
					container = c.ID[:min(len(c.ID), containerIDPrefix)]
				}
				b.note("declared_conflict", map[string]any{"container": container, "declared": declared, "observed": name})
			}
		} else if declared == "" && !components.containers[c.ID] && !traced[c.ID] && !exitedOneShot(c) {
			identity := labelIdentity(c)
			if identity == nil && c.Service.Inferred() && c.Service.Name != "" {
				identity = c.Service
			}
			if identity != nil {
				name, ns, env, via = identity.Name, identity.Namespace, identity.Environment, identitySource(identity)
			}
		}

		from := ct
		if name != "" {
			from = service(name, ns, env, via)
			addOTLPTargets(b.edge(from, ct, RunsOn, map[string]any{"via": via}), c.Service)
			b.edge(from, self.Ref, RunsOn, map[string]any{"via": "container"})
		}

		depends := strings.TrimSpace(c.Labels["picus.depends_on"])
		if depends == "" {
			continue
		}
		count := 0
		for _, target := range strings.Split(depends, ",") {
			target = strings.TrimSpace(target)
			if target == "" {
				continue
			}
			key := ServiceKey(ns, env, target)
			to := "svc:" + key
			b.node(Node{Ref: to, Kind: KindService, Key: key, Name: target, Weak: true,
				Attrs: map[string]any{AttrNamespace: ns, AttrEnvironment: env}})
			b.edge(from, to, DependsOn, map[string]any{"via": "declared"})
			count++
			if count == 16 {
				break
			}
		}
	}
}

// ContainerNames are the names a process inside a known container may report as its host.name: a
// container's full id, a prefix of it at least 12 characters long (Docker, containerd, CRI-O and
// Podman make the 12-character short id a container's host name by default, which the
// OpenTelemetry SDKs report), the host name the runtime was told to give it instead, or the name of
// its pod (a pod's host name). A container's own name is not one of them: it is no host name, and
// anybody may name a container after a real host.
type ContainerNames struct {
	ids   []string        // lower case
	names map[string]bool // host names and pod names, lower case
}

// NewContainerNames indexes the full ids, and the host names and pod names, of some containers;
// empty ones are skipped.
func NewContainerNames(ids, names []string) ContainerNames {
	n := ContainerNames{names: map[string]bool{}}
	for _, id := range ids {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" {
			n.ids = append(n.ids, id)
		}
	}
	for _, name := range names {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			n.names[name] = true
		}
	}
	return n
}

// Has says whether host names one of the containers.
func (n ContainerNames) Has(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if n.names[h] {
		return true
	}
	for _, id := range n.ids {
		if h == id || (len(h) >= containerIDPrefix && strings.HasPrefix(id, h)) {
			return true
		}
	}
	return false
}
