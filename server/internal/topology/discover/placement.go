package discover

import (
	"strconv"
	"strings"
)

// PlacementReporter identifies the two edges emitted by the container name fallback.
const PlacementReporter = "placement"

// UnplacedService is a traced service that has no direct placement evidence.
type UnplacedService struct {
	Name, Namespace, Environment string
}

// KnownContainer is a container the store still knows about, including on an unavailable Edge.
type KnownContainer struct {
	DeviceID int64
	ID, Name string
	Aliases  []string
}

// FromContainerNames requires a unique name across the stored and current container inventories.
// Nginx and runtimes that call setproctitle can overwrite /proc/<pid>/environ, hiding the OTel
// identity from Edge even when the container was configured with it.
func FromContainerNames(hosts []HostLinks, known []KnownContainer, services []UnplacedService) Observation {
	b := newBuilder(SourceEdge, PlacementReporter)
	type identity struct {
		deviceID int64
		id       string
	}
	type candidate struct {
		host ManagedHost
		name string
	}
	byName := map[string]map[identity]bool{}
	addName := func(id identity, name string) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return
		}
		if byName[name] == nil {
			byName[name] = map[identity]bool{}
		}
		byName[name][id] = true
	}
	for _, c := range known {
		id := identity{c.DeviceID, c.ID}
		addName(id, c.Name)
		for _, alias := range c.Aliases {
			addName(id, alias)
		}
	}
	eligible := map[identity]candidate{}
	for _, h := range hosts {
		if state, _, _ := ContainersState(h.Seen); state != ContainersCollected {
			continue
		}
		for _, c := range h.Seen.Containers {
			if c.ID == "" {
				continue
			}
			id := identity{h.Host.DeviceID, c.ID}
			addName(id, c.Name)
			for _, network := range c.Networks {
				for _, alias := range network.Aliases {
					addName(id, alias)
				}
			}
			// An explicit identity still counts for uniqueness because DNS can resolve to it. An
			// inferred one is no evidence against what the traces name.
			if _, declared := c.Labels["picus.service"]; (c.Service == nil || c.Service.Inferred()) && !declared && !exitedOneShot(c) {
				eligible[id] = candidate{host: h.Host, name: c.Name}
			}
		}
	}

	ambiguous := 0
	for _, service := range services {
		matches := byName[strings.ToLower(strings.TrimSpace(service.Name))]
		if len(matches) != 1 {
			if len(matches) > 1 {
				ambiguous++
			}
			continue
		}
		for id := range matches {
			match, ok := eligible[id]
			if !ok {
				continue
			}
			device := strconv.FormatInt(id.deviceID, 10)
			host, ct := "host:"+device, "ct:"+device+":"+id.id
			key := ServiceKey(service.Namespace, service.Environment, service.Name)
			svc := "svc:" + key
			b.node(Node{Ref: svc, Kind: KindService, Key: key, Name: service.Name, Weak: true,
				Attrs: map[string]any{AttrNamespace: service.Namespace, AttrEnvironment: service.Environment}})
			b.node(Node{Ref: host, Kind: KindHost, Key: DeviceKey(id.deviceID), Name: match.host.Name, Weak: true})
			b.node(Node{Ref: ct, Kind: KindContainer, Key: id.id, Owner: host, Name: match.name, Weak: true})
			b.edge(svc, ct, RunsOn, map[string]any{"via": "container_name"})
			b.edge(svc, host, RunsOn, map[string]any{"via": "container"})
		}
	}
	if ambiguous > 0 {
		b.note("placement_ambiguous", map[string]any{"count": ambiguous})
	}
	return b.finish()
}
