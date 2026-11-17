package restarts

import (
	"net/http"
	"strconv"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	defaultWindow = 7 * 24 * time.Hour
	maxWindow     = 90 * 24 * time.Hour
	defaultLimit  = 200
	maxLimit      = 1000
)

// listHandler answers GET /api/v1/restarts:
//
//	object=<key>      repeatable; one object
//	node_id=<id>      repeatable; the objects linked to a topology node
//	device_id=<id>    repeatable; every object of a host
//	cluster_id=<id>   repeatable; every pod container of a cluster
//	name=<text>       a substring of the name, case-insensitive
//	from, to          RFC 3339; default the last defaultWindow up to now; at most maxWindow
//	hours=<n>         instead of from/to: the last n hours (1–2160)
//	abnormal=true     only abnormal ones
//	limit=<n>         default defaultLimit, at most maxLimit
//
// The answer is {"items": [...], "total": n, "from", "to", "coverage": Coverage} (coverage of the
// selected objects; of none, unknown), items newest first. A bad parameter is 400 with the code
// "restarts.bad_query".
func (m *Module) listHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	from, to, ok := parseWindow(w, r, defaultWindow)
	if !ok {
		return
	}
	refs, ok := parseRefs(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := defaultLimit
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > maxLimit {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", "limit 必须是 1 到 1000 的整数")
			return
		}
		limit = n
	}
	abnormal := false
	if q.Has("abnormal") {
		value, err := strconv.ParseBool(q.Get("abnormal"))
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", "abnormal 必须是布尔值")
			return
		}
		abnormal = value
	}
	list, total, err := m.List(r.Context(), Query{Objects: refs, From: from, To: to, Name: q.Get("name"), AbnormalOnly: abnormal, Limit: limit})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	coverage, err := m.Coverage(r.Context(), from, to, refs)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": list, "total": total, "from": from, "to": to, "coverage": coverage})
}

// summaryHandler answers GET /api/v1/restarts/summary?hours=<n> (default 24, 1–2160) with Summary.
func (m *Module) summaryHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	if q.Has("from") || q.Has("to") {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", "汇总查询的时间窗口请用 hours 指定")
		return
	}
	from, to, ok := parseWindow(w, r, 24*time.Hour)
	if !ok {
		return
	}
	summary, err := m.Summarize(r.Context(), from, to)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, summary)
}

// observersHandler answers GET /api/v1/restarts/observers?device_id=<id> (or cluster_id) with
// {"items": [Observer]}.
func (m *Module) observersHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	refs, ok := parseRefs(w, r)
	if !ok {
		return
	}
	if len(refs) != 1 || (refs[0].DeviceID == 0 && refs[0].ClusterID == 0) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", "请指定一个 device_id 或 cluster_id")
		return
	}
	host := deviceHost(refs[0].DeviceID)
	if refs[0].ClusterID != 0 {
		host = clusterHost(refs[0].ClusterID)
	}
	list, err := m.Observers(r.Context(), host)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
}

// parseWindow reads from/to or hours as listHandler describes; ok is false (and the 400 written)
// when they are bad.
func parseWindow(w http.ResponseWriter, r *http.Request, def time.Duration) (from, to time.Time, ok bool) {
	q := r.URL.Query()
	to = time.Now().UTC()
	bad := func(message string) (time.Time, time.Time, bool) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", message)
		return time.Time{}, time.Time{}, false
	}
	if q.Has("hours") {
		if q.Has("from") || q.Has("to") {
			return bad("hours 与 from/to 只能使用一种")
		}
		n, err := strconv.Atoi(q.Get("hours"))
		if err != nil || n < 1 || n > 2160 {
			return bad("hours 必须是 1 到 2160 的整数")
		}
		return to.Add(-time.Duration(n) * time.Hour), to, true
	}
	if q.Has("to") {
		parsed, err := time.Parse(time.RFC3339, q.Get("to"))
		if err != nil {
			return bad("to 必须是 RFC3339 时间")
		}
		to = parsed
	}
	from = to.Add(-def)
	if q.Has("from") {
		parsed, err := time.Parse(time.RFC3339, q.Get("from"))
		if err != nil {
			return bad("from 必须是 RFC3339 时间")
		}
		from = parsed
	}
	if !from.Before(to) || to.Sub(from) > maxWindow {
		return bad("时间窗口必须为正，且不能超过 90 天")
	}
	return from, to, true
}

// parseRefs reads object, node_id, device_id and cluster_id; ok is false (and the 400 written) when
// an id is not a positive integer.
func parseRefs(w http.ResponseWriter, r *http.Request) (refs []ObjectRef, ok bool) {
	q := r.URL.Query()
	refs = []ObjectRef{}
	for _, key := range q["object"] {
		if key == "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", "object 不能为空")
			return nil, false
		}
		refs = append(refs, ObjectRef{Key: key})
	}
	for _, name := range []string{"node_id", "device_id", "cluster_id"} {
		for _, text := range q[name] {
			id, err := strconv.ParseInt(text, 10, 64)
			if err != nil || id <= 0 {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", name+" 必须是正整数")
				return nil, false
			}
			var ref ObjectRef
			switch name {
			case "node_id":
				ref.NodeID = id
			case "device_id":
				ref.DeviceID = id
			case "cluster_id":
				ref.ClusterID = id
			}
			refs = append(refs, ref)
		}
	}
	return refs, true
}
