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

// FromContainerNames ties a service to a uniquely named container across the current Edge reports.
// Nginx and runtimes that call setproctitle can overwrite /proc/<pid>/environ, hiding the OTel
// identity from Edge even when the container was configured with it.
func FromContainerNames(hosts []HostLinks, services []UnplacedService) Observation {
	b := newBuilder(SourceEdge, PlacementReporter)
	type candidate struct {
		host     ManagedHost
		id, name string
	}
	byName := map[string][]candidate{}
	for _, h := range hosts {
		if state, _, _ := ContainersState(h.Seen); state != ContainersCollected {
			continue
		}
		for _, c := range h.Seen.Containers {
			if _, declared := c.Labels["picus.service"]; c.ID == "" || c.Service != nil || declared {
				continue
			}
			names := map[string]bool{strings.ToLower(c.Name): true}
			for _, network := range c.Networks {
				for _, alias := range network.Aliases {
					names[strings.ToLower(strings.TrimSpace(alias))] = true
				}
			}
			delete(names, "")
			item := candidate{host: h.Host, id: c.ID, name: c.Name}
			for name := range names {
				byName[name] = append(byName[name], item)
			}
		}
	}

	ambiguous := 0
	for _, service := range services {
		matches := byName[strings.ToLower(service.Name)]
		if len(matches) != 1 {
			if len(matches) > 1 {
				ambiguous++
			}
			continue
		}
		match := matches[0]
		id := strconv.FormatInt(match.host.DeviceID, 10)
		host, ct := "host:"+id, "ct:"+id+":"+match.id
		key := ServiceKey(service.Namespace, service.Environment, service.Name)
		svc := "svc:" + key
		b.node(Node{Ref: svc, Kind: KindService, Key: key, Name: service.Name, Weak: true,
			Attrs: map[string]any{AttrNamespace: service.Namespace, AttrEnvironment: service.Environment}})
		b.node(Node{Ref: host, Kind: KindHost, Key: DeviceKey(match.host.DeviceID), Name: match.host.Name, Weak: true})
		b.node(Node{Ref: ct, Kind: KindContainer, Key: match.id, Owner: host, Name: match.name, Weak: true})
		b.edge(svc, ct, RunsOn, map[string]any{"via": "container_name"})
		b.edge(svc, host, RunsOn, map[string]any{"via": "container"})
	}
	if ambiguous > 0 {
		b.note("placement_ambiguous", map[string]any{"count": ambiguous})
	}
	return b.finish()
}
