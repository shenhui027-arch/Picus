package discover

import (
	"slices"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// Container collection states, in the host's AttrContainers.
const (
	ContainersCollected  = "collected"   // the runtime was read; the container nodes are the full list
	ContainersNotEnabled = "not_enabled" // the machine's owner did not turn collection on
	ContainersFailed     = "failed"      // collection is on but the runtime could not be read
	ContainersUnknown    = "unknown"     // the Edge did not say (too old to know about containers)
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
// the traced services whose host.name is one of those containers (its short id, its name or its
// pod) to it. It records the collection state on the host either way.
func hostContainers(b *builder, self *Node, seen edgeproto.HostObservation, services []ServiceHost) {
	state, reason, detail := ContainersState(seen)
	if state != ContainersCollected {
		self.Attrs[AttrContainers] = map[string]any{"state": state, "reason": reason, "detail": detail}
		return
	}
	self.Attrs[AttrContainers] = map[string]any{"state": state, "count": len(seen.Containers), "dropped": seen.Truncated["containers"]}

	byHostName := map[string][]string{} // lower-case host name -> container refs
	for _, c := range seen.Containers {
		if c.ID == "" {
			continue
		}
		ref := "ct:" + c.ID
		attrs := map[string]any{AttrImage: c.Image, AttrContainerState: c.State, AttrRuntime: c.Runtime, AttrPod: c.Pod, AttrNamespace: c.Namespace}
		if c.StartedAt != nil {
			attrs[AttrStartedAt] = c.StartedAt.UTC().Format(time.RFC3339)
		}
		if c.Ports != nil {
			attrs[AttrPorts] = c.Ports
		}
		name := c.Name
		if name == "" {
			name = c.ID[:min(len(c.ID), containerIDPrefix)]
		}
		b.node(Node{Ref: ref, Kind: KindContainer, Key: c.ID, Owner: self.Ref, Name: name, Attrs: attrs})
		b.edge(ref, self.Ref, RunsOn, map[string]any{"via": "runtime"})
		names := []string{strings.ToLower(c.ID[:min(len(c.ID), containerIDPrefix)]), strings.ToLower(c.Name), strings.ToLower(c.Pod)}
		for _, n := range names {
			if n != "" && !slices.Contains(byHostName[n], ref) {
				byHostName[n] = append(byHostName[n], ref)
			}
		}
	}

	for _, h := range services {
		refs := byHostName[strings.ToLower(strings.TrimSpace(h.Host))]
		if len(refs) == 0 || h.Service == "" {
			continue
		}
		key := ServiceKey(h.Namespace, h.Environment, h.Service)
		svc := "svc:" + key
		b.node(Node{Ref: svc, Kind: KindService, Key: key, Name: h.Service, Weak: true,
			Attrs: map[string]any{AttrNamespace: h.Namespace, AttrEnvironment: h.Environment}})
		for _, ref := range refs {
			b.edge(svc, ref, RunsOn, map[string]any{"via": "trace", "host_name": h.Host})
		}
	}
}

// ContainerHostNames are the names a process inside one of these containers may report as its
// host.name: the short id, the container name and the pod name, lower case.
func ContainerHostNames(containers []edgeproto.Container) []string {
	var out []string
	for _, c := range containers {
		for _, n := range []string{c.ID[:min(len(c.ID), containerIDPrefix)], c.Name, c.Pod} {
			if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}
