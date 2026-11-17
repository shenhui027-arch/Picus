package discover

import (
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
// the traced services whose host.name names one of those containers (see ContainerNames) to it and
// to the host. It records the collection state on the host either way.
func hostContainers(b *builder, self *Node, seen edgeproto.HostObservation, services []ServiceHost) {
	state, reason, detail := ContainersState(seen)
	if state != ContainersCollected {
		self.Attrs[AttrContainers] = map[string]any{"state": state, "reason": reason, "detail": detail}
		return
	}
	self.Attrs[AttrContainers] = map[string]any{"state": state, "count": len(seen.Containers), "dropped": seen.Truncated["containers"]}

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
