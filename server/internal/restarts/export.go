package restarts

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Query selects records: the objects (none: every object), a window [From, To) on the record's
// time (COALESCE(up_at, down_at)), a case-insensitive substring of the name, only abnormal ones,
// and at most Limit (0: no limit), newest first.
type Query struct {
	Objects      []ObjectRef
	From, To     time.Time
	Name         string
	AbnormalOnly bool
	Limit        int
}

// List returns the records q selects, newest first, and how many there are without the limit.
func (m *Module) List(ctx context.Context, q Query) ([]Record, int, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	args, where := []any{}, []string{}
	bind := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	var keys []string
	var nodes, devices, clusters []int64
	for _, ref := range q.Objects {
		switch {
		case ref.Key != "":
			keys = append(keys, ref.Key)
		case ref.NodeID != 0:
			nodes = append(nodes, ref.NodeID)
		case ref.DeviceID != 0:
			devices = append(devices, ref.DeviceID)
		case ref.ClusterID != 0:
			clusters = append(clusters, ref.ClusterID)
		}
	}
	objects := []string{}
	if len(keys) > 0 {
		objects = append(objects, "object_key = ANY("+bind(keys)+"::text[])")
	}
	for _, filter := range []struct {
		column string
		values []int64
	}{{"node_id", nodes}, {"device_id", devices}, {"cluster_id", clusters}} {
		if len(filter.values) > 0 {
			objects = append(objects, filter.column+" = ANY("+bind(filter.values)+"::bigint[])")
		}
	}
	if len(objects) > 0 {
		where = append(where, "("+strings.Join(objects, " OR ")+")")
	}
	if !q.From.IsZero() {
		where = append(where, "COALESCE(up_at, down_at) >= "+bind(q.From))
	}
	if !q.To.IsZero() {
		where = append(where, "COALESCE(up_at, down_at) < "+bind(q.To))
	}
	if q.Name != "" {
		where = append(where, "strpos(lower(name), lower("+bind(q.Name)+"::text)) > 0")
	}
	if q.AbnormalOnly {
		where = append(where, "abnormal")
	}
	query := `SELECT to_jsonb(r), count(*) OVER() FROM restart_records r`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY COALESCE(up_at, down_at) DESC, id DESC"
	if q.Limit > 0 {
		query += " LIMIT " + bind(q.Limit)
	}
	rows, err := m.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, total := []Record{}, 0
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r, &total); err != nil {
			return nil, 0, err
		}
		if r.UpAt != nil && r.DownAt != nil {
			ms := r.UpAt.Sub(*r.DownAt).Milliseconds()
			r.DowntimeMS = &ms
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// RestartsBetween returns the restarts of the given objects whose time falls in [from, to), oldest
// first; no objects means every object. It is the stable entry point for alert fusion.
func (m *Module) RestartsBetween(ctx context.Context, from, to time.Time, objects []ObjectRef) ([]Record, error) {
	list, _, err := m.List(ctx, Query{Objects: objects, From: from, To: to})
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, err
}

// Coverage says whether [from, to) was watched for the objects. The hosts and forms that matter:
// a Key's own (from the key), a DeviceID's three forms (systemd, container, process), a ClusterID's
// pod form, and for a NodeID its topology scope and the hosts and forms of the records linked to
// it. An observer that is not_applicable does not matter (nothing of that form can restart
// there). For each that matters, it is missing when: there is no observer row or the observer is
// not observable now (Reason the observer's), the window starts before first_observed_at
// (not_observed_yet), a gap overlaps the window ("gap:<reason>", with its From and To), or the
// host's cursor was last pulled more than two pull intervals before to (not_pulled). A window
// starting before the retention boundary also has a retention gap per needed form. Through is the
// oldest catch-up time of the needed hosts with cursors: the Edge's Through (pulled_at for older
// Edges), or pulled_at for a cluster. HostName comes from the devices list and the records' host
// attribute. State: unknown when nothing matters, observed when nothing is missing, unobservable
// when every one that matters is missing, partial otherwise.
func (m *Module) Coverage(ctx context.Context, from, to time.Time, objects []ObjectRef) (Coverage, error) {
	out := Coverage{State: CoverageUnknown, Missing: []CoverageGap{}}
	if len(objects) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	needed := map[[2]string]bool{}
	names := map[string]string{}
	addDevice := func(id int64) {
		for _, form := range []string{FormSystemd, FormContainer, FormProcess} {
			needed[[2]string{deviceHost(id), form}] = true
		}
	}
	var nodes []int64
	for _, ref := range objects {
		switch {
		case ref.Key != "":
			parts := strings.SplitN(ref.Key, "/", 3)
			if len(parts) == 3 {
				if id, err := strconv.ParseInt(parts[1], 10, 64); err == nil && id > 0 {
					switch parts[0] {
					case FormSystemd, FormContainer, FormProcess:
						needed[[2]string{deviceHost(id), parts[0]}] = true
					case FormPod:
						needed[[2]string{clusterHost(id), FormPod}] = true
					}
				}
			}
		case ref.DeviceID != 0:
			addDevice(ref.DeviceID)
		case ref.ClusterID != 0:
			needed[[2]string{clusterHost(ref.ClusterID), FormPod}] = true
		case ref.NodeID != 0:
			nodes = append(nodes, ref.NodeID)
		}
	}
	if len(nodes) > 0 {
		scopes, err := m.topology.RestartScopes(ctx, nodes)
		if err != nil {
			return out, err
		}
		for _, scope := range scopes {
			for _, form := range scope.Forms {
				if form == FormPod {
					needed[[2]string{clusterHost(scope.ClusterID), form}] = true
				} else {
					needed[[2]string{deviceHost(scope.DeviceID), form}] = true
				}
			}
		}
		rows, err := m.pool.Query(ctx, `SELECT DISTINCT device_id, cluster_id, form, COALESCE(attrs->>'host', '')
			FROM restart_records WHERE node_id = ANY($1::bigint[])`, nodes)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var device, cluster *int64
			var form, name string
			if err := rows.Scan(&device, &cluster, &form, &name); err != nil {
				rows.Close()
				return out, err
			}
			host := ""
			if device != nil {
				host = deviceHost(*device)
			} else if cluster != nil {
				host = clusterHost(*cluster)
			}
			if host != "" {
				needed[[2]string{host, form}] = true
				names[host] = name
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
	}
	if len(needed) == 0 {
		return out, nil
	}
	forms := make([][2]string, 0, len(needed))
	hostSet := map[string]bool{}
	for key := range needed {
		forms = append(forms, key)
		hostSet[key[0]] = true
	}
	sort.Slice(forms, func(i, j int) bool {
		if forms[i][0] != forms[j][0] {
			return forms[i][0] < forms[j][0]
		}
		return forms[i][1] < forms[j][1]
	})
	hosts := make([]string, 0, len(hostSet))
	for host := range hostSet {
		hosts = append(hosts, host)
	}
	rows, err := m.pool.Query(ctx, `SELECT o.host, o.form, o.observable, o.reason, o.detail, o.hooks,
		o.first_observed_at, o.checked_at FROM restart_observers o WHERE o.host = ANY($1::text[])`, hosts)
	if err != nil {
		return out, err
	}
	observers := map[[2]string]Observer{}
	for rows.Next() {
		var o Observer
		if err := rows.Scan(&o.Host, &o.Form, &o.Observable, &o.Reason, &o.Detail, &o.Hooks, &o.FirstObservedAt, &o.CheckedAt); err != nil {
			rows.Close()
			return out, err
		}
		observers[[2]string{o.Host, o.Form}] = o
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = m.pool.Query(ctx, `SELECT scope, state, pulled_at FROM restart_cursors WHERE scope = ANY($1::text[])`, hosts)
	if err != nil {
		return out, err
	}
	pulled := map[string]*time.Time{}
	for rows.Next() {
		var host string
		var cursor edgeCursor
		var at time.Time
		if err := rows.Scan(&host, &cursor, &at); err != nil {
			rows.Close()
			return out, err
		}
		pulled[host] = &at
		through := at
		if strings.HasPrefix(host, "device:") && !cursor.Through.IsZero() {
			through = cursor.Through
		}
		if out.Through == nil || through.Before(*out.Through) {
			out.Through = &through
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = m.pool.Query(ctx, `SELECT host, form, from_at, to_at, reason FROM restart_gaps
		WHERE host = ANY($1::text[]) AND from_at < $3 AND to_at > $2 ORDER BY host, form, from_at`, hosts, from, to)
	if err != nil {
		return out, err
	}
	gaps := map[[2]string][]CoverageGap{}
	for rows.Next() {
		var g CoverageGap
		if err := rows.Scan(&g.Host, &g.Form, &g.From, &g.To, &g.Reason); err != nil {
			rows.Close()
			return out, err
		}
		g.Reason = "gap:" + g.Reason
		key := [2]string{g.Host, g.Form}
		gaps[key] = append(gaps[key], g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = m.pool.Query(ctx, `SELECT DISTINCT ON (host) host, COALESCE(name, '') FROM (
		SELECT CASE WHEN device_id IS NOT NULL THEN 'device:' || device_id::text ELSE 'kube:' || cluster_id::text END AS host,
		attrs->>'host' AS name, created_at, id FROM restart_records
	) r WHERE host = ANY($1::text[]) ORDER BY host, created_at DESC, id DESC`, hosts)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var host, name string
		if err := rows.Scan(&host, &name); err != nil {
			rows.Close()
			return out, err
		}
		names[host] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	devices, err := m.devices.Devices(ctx)
	if err != nil {
		return out, err
	}
	for _, d := range devices {
		names[deviceHost(d.ID)] = d.Name
	}
	matters, missing := 0, 0
	retained := time.Now().UTC().Add(-time.Duration(m.opts.Config.RetentionDays) * 24 * time.Hour)
	for _, key := range forms {
		o, exists := observers[key]
		if exists && o.Reason == "not_applicable" {
			continue
		}
		matters++
		before := len(out.Missing)
		add := func(reason, detail string, start, end *time.Time) {
			out.Missing = append(out.Missing, CoverageGap{Host: key[0], HostName: names[key[0]], Form: key[1], Reason: reason, Detail: detail, From: start, To: end})
		}
		if from.Before(retained) {
			add("retention", "", &from, &retained)
		}
		if !exists {
			add("not_observed_yet", "", nil, nil)
		} else if !o.Observable {
			add(o.Reason, o.Detail, nil, nil)
		} else {
			if o.FirstObservedAt == nil || from.Before(*o.FirstObservedAt) {
				add("not_observed_yet", "", &from, o.FirstObservedAt)
			}
			for _, g := range gaps[key] {
				g.HostName = names[key[0]]
				out.Missing = append(out.Missing, g)
			}
			// State uses the last successful pull; Through separately reports unfinished observation.
			if at := pulled[key[0]]; at == nil || at.Before(to.Add(-2*pullInterval)) {
				add("not_pulled", "", at, &to)
			}
		}
		if len(out.Missing) > before {
			missing++
		}
	}
	if matters > 0 {
		switch {
		case missing == 0:
			out.State = CoverageObserved
		case missing == matters:
			out.State = CoverageUnobservable
		default:
			out.State = CoveragePartial
		}
	}
	return out, nil
}

// Summarize counts the restarts of every object in [from, to): per object the count, the abnormal
// count and its newest record; the objects with the newest restart first.
func (m *Module) Summarize(ctx context.Context, from, to time.Time) (Summary, error) {
	list, _, err := m.List(ctx, Query{From: from, To: to})
	if err != nil {
		return Summary{}, err
	}
	out := Summary{From: from, To: to, Objects: []ObjectSummary{}}
	index := map[string]int{}
	for _, r := range list {
		i, exists := index[r.ObjectKey]
		if !exists {
			i = len(out.Objects)
			index[r.ObjectKey] = i
			out.Objects = append(out.Objects, ObjectSummary{ObjectKey: r.ObjectKey, Form: r.Form, Name: r.Name,
				DeviceID: r.DeviceID, ClusterID: r.ClusterID, NodeID: r.NodeID, Last: r})
		}
		count := 1 + r.Missed
		out.Objects[i].Count += count
		out.Total += count
		if r.Abnormal {
			out.Objects[i].Abnormal += count
			out.Abnormal += count
		}
	}
	return out, nil
}

// Observers returns the observers of a host ("device:<id>", "kube:<id>"), by form.
func (m *Module) Observers(ctx context.Context, host string) ([]Observer, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	rows, err := m.pool.Query(ctx, `SELECT host, form, observable, reason, detail, hooks, first_observed_at, checked_at
		FROM restart_observers WHERE host = $1 ORDER BY form`, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Observer{}
	for rows.Next() {
		var o Observer
		if err := rows.Scan(&o.Host, &o.Form, &o.Observable, &o.Reason, &o.Detail, &o.Hooks, &o.FirstObservedAt, &o.CheckedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
