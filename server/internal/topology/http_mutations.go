package topology

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/topology/discover"
)

type nodeRequest struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Subtype     string `json:"subtype"`
	Description string `json:"description"`
}

func (m *Module) createNodeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body nodeRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if !kinds[body.Kind] {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_kind", "节点类型不正确")
		return
	}
	if name == "" || utf8.RuneCountInString(name) > maxNodeName {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_name", fmt.Sprintf("名称不能为空，且不超过 %d 个字", maxNodeName))
		return
	}
	if utf8.RuneCountInString(body.Subtype) > maxNodeName || utf8.RuneCountInString(body.Description) > 1000 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.text_too_long", "类型说明或描述太长")
		return
	}
	attrs := map[string]any{}
	if s := strings.TrimSpace(body.Subtype); s != "" {
		attrs[discover.AttrSubtype] = s
	}
	if s := strings.TrimSpace(body.Description); s != "" {
		attrs[discover.AttrDescription] = s
	}
	id, err := m.store.createNode(r.Context(), user.Username, body.Kind, name, attrs)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.assets.invalidate()
	n := &gnode{row: &nodeRow{ID: id, Kind: body.Kind, Name: name, Attrs: attrs, Manual: true},
		sources: []string{string(discover.SourceManual)}, status: statusUnknown}
	httpapi.WriteJSON(w, http.StatusCreated, presentNode(n))
}

func (m *Module) deleteNodeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	switch err := m.deleteNode(r.Context(), user.Username, id); {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.node_not_found", "节点不存在，可能已被删除")
	case errors.Is(err, errNodeManaged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.node_managed", "不能删除已纳管的节点")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		m.assets.invalidate()
		w.WriteHeader(http.StatusNoContent)
	}
}

type edgeRequest struct {
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Relation string `json:"relation"`
}

func (m *Module) createEdgeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body edgeRequest
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	valid := false
	for _, rel := range discover.Relations {
		valid = valid || string(rel) == body.Relation
	}
	switch {
	case !valid:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_relation_kind", "关系类型不正确")
		return
	case body.From <= 0 || body.To <= 0 || body.From == body.To:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.invalid_relation_nodes", "请选择两个不同的节点")
		return
	}
	e, err := m.store.createEdge(r.Context(), user.Username, body.From, body.To, body.Relation)
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "topology.node_not_found", "节点不存在，可能已被删除")
		return
	case errors.Is(err, errExists):
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.relation_exists", "这条关系已经存在")
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.assets.invalidate()
	httpapi.WriteJSON(w, http.StatusCreated, presentEdge(&gedge{
		ID: "e" + strconv.FormatInt(e.ID, 10), IDs: []int64{e.ID}, From: e.From, To: e.To, Relation: e.Relation, Manual: true,
		ManualIDs: []int64{e.ID}, Sources: []edgeSource{{Source: e.Source, Via: "manual"}},
	}))
}

func (m *Module) deleteEdgeHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := m.store.deleteEdge(r.Context(), user.Username, id); errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.relation_not_found", "关系不存在，可能已被删除")
		return
	} else if errors.Is(err, errEdgeNotManual) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "topology.relation_not_manual", "自动发现的关系不能删除")
		return
	} else if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.assets.invalidate()
	w.WriteHeader(http.StatusNoContent)
}
