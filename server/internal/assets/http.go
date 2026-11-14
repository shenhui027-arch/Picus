package assets

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/topology"
)

// Path ids: {id} is a device id under /hosts and a topology node id under /middleware. A value that
// is not a positive integer answers 404 "assets.not_found" (the same as an instance that is gone).

type workloadsResponse struct {
	State string `json:"state"` // stateOK or stateNotInTopology
	// Node is the host's topology node, nil with stateNotInTopology.
	Node *topology.AssetNode `json:"node"`
	// Items are the nodes with a runs_on edge to the host (services, middleware, workloads), by
	// kind and then name.
	Items []topology.AssetRelation `json:"items"`
	Now   time.Time                `json:"now"`
}

// hostWorkloads answers GET /api/v1/assets/hosts/{id}/workloads.
func (m *Module) hostWorkloads(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	body := workloadsResponse{State: stateNotInTopology, Items: []topology.AssetRelation{}, Now: graph.Now()}
	if node, ok := graph.HostNode(id); ok {
		body.State, body.Node = stateOK, &node
		for _, relation := range graph.Relations(node.ID) {
			if relation.Relation == "runs_on" && relation.Direction == "in" {
				body.Items = append(body.Items, relation)
			}
		}
		sort.SliceStable(body.Items, func(i, j int) bool {
			if body.Items[i].Node.Kind != body.Items[j].Node.Kind {
				return body.Items[i].Node.Kind < body.Items[j].Node.Kind
			}
			return body.Items[i].Node.Name < body.Items[j].Node.Name
		})
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// The ways an incident concerns an asset.
const (
	matchDirect    = "direct"    // the incident's labels name the asset itself
	matchRunsOn    = "runs_on"   // host: they name something that runs on it
	matchHost      = "host"      // middleware: they name the machine it runs on
	matchDependent = "dependent" // middleware: they name something that depends on it
)

type relatedIncident struct {
	incidents.Incident
	Match string `json:"match"`
	// Via is the node the labels name, nil for matchDirect.
	Via *topology.AssetNode `json:"via"`
}

type incidentsResponse struct {
	State string `json:"state"` // stateOK or stateNotInTopology
	// Items are the active incidents (firing, acknowledged) and then those resolved or closed within
	// WindowDays, each group in the order Search returns it; at most maxRelated.
	Items []relatedIncident `json:"items"`
	// Truncated: one of the two reads held more incidents than maxScanned, or more than maxRelated
	// are related, so some related incident may be missing.
	Truncated  bool `json:"truncated"`
	WindowDays int  `json:"window_days"`
}

// hostIncidents answers GET /api/v1/assets/hosts/{id}/incidents: the incidents whose labels name
// the host (matchDirect) or a node running on it (matchRunsOn).
func (m *Module) hostIncidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	node, ok := graph.HostNode(id)
	if !ok {
		httpapi.WriteJSON(w, http.StatusOK, incidentsResponse{
			State: stateNotInTopology, Items: []relatedIncident{}, WindowDays: int(incidentWindow / (24 * time.Hour)),
		})
		return
	}
	targets := map[int64]string{node.ID: matchDirect}
	for _, relation := range graph.Relations(node.ID) {
		if relation.Relation == "runs_on" && relation.Direction == "in" {
			targets[relation.Node.ID] = matchRunsOn
		}
	}
	body, err := m.related(r.Context(), graph, targets)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// middlewareIncidents answers GET /api/v1/assets/middleware/{id}/incidents: the incidents whose
// labels name the instance (matchDirect), its host (matchHost) or one of its dependents
// (matchDependent). A node that is not a middleware instance answers 404 "assets.not_found".
func (m *Module) middlewareIncidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	instance, ok := graph.MiddlewareByID(id)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	targets := map[int64]string{instance.ID: matchDirect}
	if instance.Host != nil {
		targets[instance.Host.ID] = matchHost
	}
	for _, dependent := range instance.Dependents {
		targets[dependent.ID] = matchDependent
	}
	body, err := m.related(r.Context(), graph, targets)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// related reads the active and the recent incidents (two Search calls, maxScanned each) and keeps
// those naming a node of targets, which maps a node id to how it concerns the asset. An incident
// naming several target nodes is listed once, matchDirect first, then the lowest node id.
func (m *Module) related(ctx context.Context, graph *topology.Assets, targets map[int64]string) (incidentsResponse, error) {
	body := incidentsResponse{State: stateOK, Items: []relatedIncident{}, WindowDays: int(incidentWindow / (24 * time.Hour))}
	queries := []incidents.Query{
		{Statuses: []string{"firing", "acknowledged"}},
		{Statuses: []string{"resolved", "closed"}, Since: time.Now().Add(-incidentWindow)},
	}
	for _, query := range queries {
		items, total, err := m.incidents.Search(ctx, query, maxScanned)
		if err != nil {
			return incidentsResponse{}, err
		}
		body.Truncated = body.Truncated || total > maxScanned
		for _, inc := range items {
			var matchedID int64
			match := ""
			for _, id := range graph.IncidentNodes(inc) {
				if how, ok := targets[id]; ok {
					if match == "" || how == matchDirect {
						matchedID, match = id, how
					}
					if how == matchDirect {
						break
					}
				}
			}
			if match == "" {
				continue
			}
			item := relatedIncident{Incident: inc, Match: match}
			if match != matchDirect {
				node, _ := graph.Node(matchedID)
				item.Via = &node
			}
			body.Items = append(body.Items, item)
		}
	}
	if len(body.Items) > maxRelated {
		body.Items = body.Items[:maxRelated]
		body.Truncated = true
	}
	return body, nil
}

// hostChanges answers GET /api/v1/assets/hosts/{id}/changes with m.changes.DeviceChanges as is.
func (m *Module) hostChanges(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.changes.DeviceChanges(r.Context(), user, id))
}

type middlewareListResponse struct {
	Items []topology.MiddlewareInstance `json:"items"` // one page
	Total int                           `json:"total"` // matching q
	Now   time.Time                     `json:"now"`
}

// middlewareList answers GET /api/v1/assets/middleware?q=&page=&page_size=. q matches, ignoring
// case, a substring of the name, the subtype, the address or the host's name. page starts at 1;
// page_size defaults to defaultPageSize and is capped at maxPageSize; a value that is not a positive
// integer answers 400 "assets.page_invalid".
func (m *Module) middlewareList(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	query := r.URL.Query()
	page, pageSize := 1, defaultPageSize
	if query.Has("page") {
		page, err = strconv.Atoi(query.Get("page"))
		if err != nil || page <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assets.page_invalid", "page 和 page_size 必须是正整数")
			return
		}
	}
	if query.Has("page_size") {
		pageSize, err = strconv.Atoi(query.Get("page_size"))
		if err != nil || pageSize <= 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "assets.page_invalid", "page 和 page_size 必须是正整数")
			return
		}
	}
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}
	q := strings.ToLower(query.Get("q"))
	items := []topology.MiddlewareInstance{}
	for _, instance := range graph.Middleware() {
		matches := strings.Contains(strings.ToLower(instance.Name), q) ||
			strings.Contains(strings.ToLower(instance.Subtype), q) ||
			strings.Contains(strings.ToLower(instance.Address), q) ||
			(instance.Host != nil && strings.Contains(strings.ToLower(instance.Host.Name), q))
		if matches {
			items = append(items, instance)
		}
	}
	start := len(items)
	if page-1 <= len(items)/pageSize {
		start = (page - 1) * pageSize
	}
	end := min(start+pageSize, len(items))
	httpapi.WriteJSON(w, http.StatusOK, middlewareListResponse{Items: items[start:end], Total: len(items), Now: graph.Now()})
}

type middlewareDetailResponse struct {
	Instance topology.MiddlewareInstance `json:"instance"`
	Now      time.Time                   `json:"now"`
}

// middlewareDetail answers GET /api/v1/assets/middleware/{id}; 404 "assets.not_found" when no
// middleware node has the id.
func (m *Module) middlewareDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	instance, ok := graph.MiddlewareByID(id)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, middlewareDetailResponse{Instance: instance, Now: graph.Now()})
}
