package assets

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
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
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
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
	Via       *topology.AssetNode `json:"via"`
	Ambiguous bool                `json:"ambiguous,omitempty"`
}

type incidentsResponse struct {
	State string `json:"state"` // stateOK or stateNotInTopology
	// Items are the active incidents (firing, acknowledged) and then those resolved or closed within
	// WindowDays, each group in the order Search returns it; at most maxRelated.
	Items []relatedIncident `json:"items"`
	// NextCursor resumes after the last examined candidate. Truncated means coverage is partial.
	NextCursor      string `json:"next_cursor,omitempty"`
	Truncated       bool   `json:"truncated"`
	TruncatedReason string `json:"truncated_reason,omitempty"` // page_limit or candidate_limit
	Scanned         int    `json:"scanned"`                    // candidates examined on this page, including exclusions
	WindowDays      int    `json:"window_days"`
}

// hostIncidents answers GET /api/v1/assets/hosts/{id}/incidents: the incidents whose labels name
// the host (matchDirect) or a node running on it (matchRunsOn).
func (m *Module) hostIncidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	graph, err := m.topology.Assets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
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
	m.related(w, r, graph, targets)
}

// middlewareIncidents answers GET /api/v1/assets/middleware/{id}/incidents: the incidents whose
// labels name the instance (matchDirect), its host (matchHost) or one of its dependents
// (matchDependent). A node that is not a middleware instance answers 404 "assets.not_found".
func (m *Module) middlewareIncidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	graph, err := m.topology.AssetsHaving(r.Context(), id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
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
	for _, joined := range instance.Joined {
		targets[joined.ID] = matchDirect // the same instance, as the traces name it
	}
	m.related(w, r, graph, targets)
}

// related serves all three assets from one topology snapshot and one bounded candidate read.
func (m *Module) related(w http.ResponseWriter, r *http.Request, graph *topology.Assets, targets map[int64]string) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	invalidCursor := err != nil
	var after *incidents.AssetCursor
	if values, present := query["cursor"]; present && !invalidCursor {
		invalidCursor = len(values) != 1 || len(values[0]) > 256
		if !invalidCursor {
			data, err := base64.RawURLEncoding.Strict().DecodeString(values[0])
			after = new(incidents.AssetCursor)
			invalidCursor = err != nil || json.Unmarshal(data, after) != nil ||
				!slices.Contains([]string{"P1", "P2", "P3", "P4"}, after.Severity) ||
				after.StartedAt.IsZero() || after.ID <= 0
		}
	}
	if invalidCursor {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "assets.page_invalid", "翻页标记无效")
		return
	}

	candidates, err := m.incidents.AssetCandidates(r.Context(), graph.IncidentScope(targets), time.Now().Add(-incidentWindow), after, maxScanned+1)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	body := incidentsResponse{State: stateOK, Items: []relatedIncident{}, WindowDays: int(incidentWindow / (24 * time.Hour))}
	for _, inc := range candidates {
		if body.Scanned == maxScanned {
			break
		}
		if item, ok := relatedItem(graph, targets, inc); ok {
			if len(body.Items) == maxRelated {
				break
			}
			body.Items = append(body.Items, item)
		}
		body.Scanned++
	}
	if body.Scanned < len(candidates) {
		last := candidates[body.Scanned-1]
		data, err := json.Marshal(incidents.AssetCursor{
			Recent:    last.Status == incidents.StatusResolved || last.Status == incidents.StatusClosed,
			Severity:  last.Severity,
			StartedAt: last.StartedAt.UTC(),
			ID:        last.ID,
		})
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		body.Truncated = true
		body.TruncatedReason = "page_limit"
		if body.Scanned == maxScanned {
			body.TruncatedReason = "candidate_limit"
		}
		body.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// relatedItem prefers a confirmed hit over a possible one, then direct, then the lowest node id.
func relatedItem(graph *topology.Assets, targets map[int64]string, inc incidents.Incident) (relatedIncident, bool) {
	bestRank := -1
	var matchedID int64
	var match string
	var ambiguous bool
	for id, possible := range graph.IncidentNodes(inc) {
		how, ok := targets[id]
		if !ok {
			continue
		}
		rank := 0
		if !possible {
			rank += 2
		}
		if how == matchDirect {
			rank++
		}
		if rank > bestRank || (rank == bestRank && id < matchedID) {
			bestRank, matchedID, match, ambiguous = rank, id, how, possible
		}
	}
	if bestRank < 0 {
		return relatedIncident{}, false
	}
	item := relatedIncident{Incident: inc, Match: match, Ambiguous: ambiguous}
	if match != matchDirect {
		node, _ := graph.Node(matchedID)
		item.Via = &node
	}
	return item, true
}

// hostChanges answers GET /api/v1/assets/hosts/{id}/changes with m.changes.DeviceChanges as is.
func (m *Module) hostChanges(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.changes.DeviceChanges(r.Context(), user, id))
}

type middlewareSubtypeCount struct {
	Subtype string `json:"subtype"`
	Count   int    `json:"count"`
}

type middlewareSummary struct {
	Liveness map[string]int           `json:"liveness"`
	Subtypes []middlewareSubtypeCount `json:"subtypes"`
	Stale    int                      `json:"stale"`
}

type middlewareListResponse struct {
	Items           []topology.MiddlewareInstance `json:"items"` // one page
	Total           int                           `json:"total"` // matching q
	MiddlewareTotal int                           `json:"middleware_total"`
	Now             time.Time                     `json:"now"`
	Summary         *middlewareSummary            `json:"summary,omitempty"`
}

func summarizeMiddleware(all []topology.MiddlewareInstance) *middlewareSummary {
	liveness := map[string]int{
		topology.LivenessUp:      0,
		topology.LivenessDown:    0,
		topology.LivenessUnknown: 0,
	}
	subtypesMap := map[string]int{}
	stale := 0
	for _, instance := range all {
		switch instance.Liveness {
		case topology.LivenessUp, topology.LivenessDown, topology.LivenessUnknown:
			liveness[instance.Liveness]++
		default:
			liveness[topology.LivenessUnknown]++
		}
		if instance.Stale {
			stale++
		}
		sub := strings.ToLower(strings.TrimSpace(instance.Subtype))
		subtypesMap[sub]++
	}
	subtypes := make([]middlewareSubtypeCount, 0, len(subtypesMap))
	for subtype, count := range subtypesMap {
		subtypes = append(subtypes, middlewareSubtypeCount{Subtype: subtype, Count: count})
	}
	sort.Slice(subtypes, func(i, j int) bool {
		if subtypes[i].Count != subtypes[j].Count {
			return subtypes[i].Count > subtypes[j].Count
		}
		return subtypes[i].Subtype < subtypes[j].Subtype
	})
	return &middlewareSummary{
		Liveness: liveness,
		Subtypes: subtypes,
		Stale:    stale,
	}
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
	all := graph.Middleware()
	q := strings.ToLower(query.Get("q"))
	items := []topology.MiddlewareInstance{}
	for _, instance := range all {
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
	httpapi.WriteJSON(w, http.StatusOK, middlewareListResponse{
		Items:           items[start:end],
		Total:           len(items),
		MiddlewareTotal: graph.MiddlewareCount(),
		Now:             graph.Now(),
		Summary:         summarizeMiddleware(all),
	})
}

type middlewareDetailResponse struct {
	Instance        topology.MiddlewareInstance `json:"instance"`
	MiddlewareTotal int                         `json:"middleware_total"`
	Now             time.Time                   `json:"now"`
}

// middlewareDetail answers GET /api/v1/assets/middleware/{id}; 404 "assets.not_found" when no
// middleware node has the id.
func (m *Module) middlewareDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	graph, err := m.topology.AssetsHaving(r.Context(), id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	instance, ok := graph.MiddlewareByID(id)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "assets.not_found", "资源不存在")
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, middlewareDetailResponse{
		Instance: instance, MiddlewareTotal: graph.MiddlewareCount(), Now: graph.Now(),
	})
}

// pathID reads the {id} of the path, answering 404 for anything but a positive integer.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "assets.not_found", "资源不存在")
}
