package assets

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"picus/internal/auth"
	"picus/internal/home"
	"picus/internal/httpapi"
	"picus/internal/topology"
)

// The ways an incident concerns a service besides naming it.
const (
	matchServiceHost = "service_host" // they name a machine it runs on
	matchDependency  = "dependency"   // they name something it calls or depends on
)

type servicesResponse struct {
	Items []topology.ServiceEntry `json:"items"`
	Total int                     `json:"total"`
}

// services answers GET /api/v1/assets/services: every service the graph knows, optionally
// filtered by exact service identities encoded as [environment, namespace, name].
// fields=identity resolves links without loading a second set of live metrics.
func (m *Module) services(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	identities := query["identity"]
	selected := make(map[[3]string]bool, len(identities))
	for _, raw := range identities {
		var parts []*string
		if err := json.Unmarshal([]byte(raw), &parts); err != nil || len(parts) != 3 || slices.Contains(parts, nil) || *parts[2] == "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "telemetry.invalid_service_identity", "服务身份无效")
			return
		}
		selected[[3]string{*parts[0], *parts[1], *parts[2]}] = true
	}

	if query.Get("fields") == "identity" {
		items, err := m.topology.ServiceIdentities(r.Context())
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		if len(selected) > 0 {
			items = slices.DeleteFunc(items, func(item topology.ServiceIdentity) bool {
				return !selected[[3]string{item.Environment, item.Namespace, item.Name}]
			})
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
		return
	}
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items := graph.Services()
	if len(selected) > 0 {
		items = slices.DeleteFunc(items, func(item topology.ServiceEntry) bool {
			return !selected[[3]string{item.Environment, item.Namespace, item.Name}]
		})
	}
	httpapi.WriteJSON(w, http.StatusOK, servicesResponse{Items: items, Total: len(items)})
}

type serviceDetailResponse struct {
	Service topology.ServiceDetail `json:"service"`
	Now     time.Time              `json:"now"`
}

// service answers GET /api/v1/assets/services/{id}; {id} is a topology node id, 404
// "assets.not_found" when no service node has it.
func (m *Module) service(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, detail, ok := m.serviceOf(w, r)
	if ok {
		httpapi.WriteJSON(w, http.StatusOK, serviceDetailResponse{Service: detail, Now: graph.Now()})
	}
}

// serviceIncidents answers GET /api/v1/assets/services/{id}/incidents: the incidents whose labels
// name the service (matchDirect), a machine it runs on (matchServiceHost) or something it calls
// or depends on (matchDependency).
func (m *Module) serviceIncidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, detail, ok := m.serviceOf(w, r)
	if !ok {
		return
	}
	targets := map[int64]string{}
	for _, relation := range detail.Downstream {
		targets[relation.Node.ID] = matchDependency
		// A joined instance is also named by the traces' names for it.
		if instance, ok := graph.MiddlewareByID(relation.Node.ID); ok {
			for _, joined := range instance.Joined {
				targets[joined.ID] = matchDependency
			}
		}
	}
	for _, relation := range detail.Hosts {
		targets[relation.Node.ID] = matchServiceHost
	}
	targets[detail.ID] = matchDirect
	m.related(w, r, graph, targets)
}

type serviceChangesResponse struct {
	// State is stateOK, or stateNoManagedHost when none of the machines it runs on has an Edge:
	// changes are recorded per managed machine, so there is nothing that could be listed.
	State string `json:"state"`
	home.ChangeFeed
}

const stateNoManagedHost = "no_managed_host"

// serviceChanges answers GET /api/v1/assets/services/{id}/changes: the recent changes of every
// machine with an Edge that the service runs on (each DeviceChanges, cut by role there), newest
// first, at most maxServiceChanges. A source counts as failed when it failed for any machine.
func (m *Module) serviceChanges(w http.ResponseWriter, r *http.Request, user auth.User) {
	_, detail, ok := m.serviceOf(w, r)
	if !ok {
		return
	}
	var devices []int64
	var hosts []string
	for _, relation := range detail.Hosts {
		if relation.Node.DeviceID != 0 {
			devices = append(devices, relation.Node.DeviceID)
			hosts = append(hosts, relation.Node.Name)
		}
	}
	body := serviceChangesResponse{State: stateNoManagedHost, ChangeFeed: home.ChangeFeed{Items: []home.Change{}, Sources: []home.Source{}}}
	if len(devices) == 0 {
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	body.State = stateOK
	feeds := make([]home.ChangeFeed, len(devices))
	var wg sync.WaitGroup
	for i, device := range devices {
		wg.Add(1)
		go func() {
			defer wg.Done()
			feeds[i] = m.changes.DeviceChanges(r.Context(), user, device)
		}()
	}
	wg.Wait()
	failed := map[string]bool{}
	var names []string
	for i, feed := range feeds {
		for _, change := range feed.Items {
			// One machine's feed leaves its own Edge events unnamed; here they come from several.
			if change.Kind == home.ChangeEdge && change.Subject == "" {
				change.Subject = hosts[i]
			}
			body.Items = append(body.Items, change)
		}
		for _, source := range feed.Sources {
			if _, known := failed[source.Name]; !known {
				names = append(names, source.Name)
			}
			failed[source.Name] = failed[source.Name] || source.State != home.StateOK
		}
	}
	for _, name := range names {
		state := home.StateOK
		if failed[name] {
			state = home.StateError
		}
		body.Sources = append(body.Sources, home.Source{Name: name, State: state})
	}
	sort.SliceStable(body.Items, func(i, j int) bool { return body.Items[i].At.After(body.Items[j].At) })
	if len(body.Items) > maxServiceChanges {
		body.Items = body.Items[:maxServiceChanges]
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// maxServiceChanges is as many as one machine's feed holds.
const maxServiceChanges = 30

// serviceOf reads the {id} service, answering 404 when there is none and failing on a graph that
// cannot be read; ok is false when it already answered.
func (m *Module) serviceOf(w http.ResponseWriter, r *http.Request) (*topology.Assets, topology.ServiceDetail, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, topology.ServiceDetail{}, false
	}
	graph, err := m.topology.AssetsHaving(r.Context(), id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return nil, topology.ServiceDetail{}, false
	}
	detail, ok := graph.ServiceByID(id)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return nil, topology.ServiceDetail{}, false
	}
	return graph, detail, true
}
