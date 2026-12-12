package restarts

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Query selects records for the given objects (none: every object) that overlap [From, To].
// It can filter by a case-insensitive name substring or require abnormal records, and returns
// at most Limit (0: no limit), newest first.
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
		where = append(where, "COALESCE(up_at, 'infinity') >= "+bind(q.From))
	}
	if !q.To.IsZero() {
		where = append(where, "COALESCE(down_at, up_at) <= "+bind(q.To))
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

// Coverage says whether [from, to) was watched for the objects. The hosts and forms that matter:
// a Key's own (from the key), a DeviceID's three forms (systemd, container, process), a ClusterID's
// pod form, and for a NodeID its topology scope and the hosts and forms of the records linked to
// it. Forms marked not_applicable are skipped. Each remaining form reports its covered intervals
// and reasons for missing observation. Through reports catch-up independently of the pull tolerance
// used by State. State is unknown without applicable forms, observed when all forms are observed,
// partial when some observation is available, and unobservable otherwise.
func (m *Module) Coverage(ctx context.Context, from, to time.Time, objects []ObjectRef) (Coverage, error) {
	out := Coverage{State: CoverageUnknown, Missing: []CoverageGap{}, Forms: []FormCoverage{}}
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
	rows, err := m.pool.Query(ctx, `SELECT o.host, o.form, o.observable, o.reason, o.detail, o.hooks, o.mode,
		o.first_observed_at, o.checked_at FROM restart_observers o WHERE o.host = ANY($1::text[])`, hosts)
	if err != nil {
		return out, err
	}
	observers := map[[2]string]Observer{}
	for rows.Next() {
		var o Observer
		if err := rows.Scan(&o.Host, &o.Form, &o.Observable, &o.Reason, &o.Detail, &o.Hooks, &o.Mode, &o.FirstObservedAt, &o.CheckedAt); err != nil {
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
	pulled := map[string]time.Time{}
	cursors := map[string]edgeCursor{}
	for rows.Next() {
		var host string
		var cursor edgeCursor
		var at time.Time
		if err := rows.Scan(&host, &cursor, &at); err != nil {
			rows.Close()
			return out, err
		}
		pulled[host], cursors[host] = at, cursor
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
		UNION ALL
		SELECT 'kube:' || id::text, name, 'infinity'::timestamptz, id FROM kube_clusters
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
	observed, covered := 0, 0
	retained := time.Now().UTC().Add(-time.Duration(m.opts.Config.RetentionDays) * 24 * time.Hour)
	for _, key := range forms {
		o := observers[key]
		if o.Reason == "not_applicable" {
			continue
		}
		host, form := key[0], key[1]
		at := pulled[host]
		cursor := cursors[host]
		var through time.Time
		switch {
		case form == FormPod:
			through = cursor.Through
			if through.IsZero() && o.Observable {
				// A legacy Kubernetes cursor has only pulled_at. The observer marks complete reads.
				through = at
			}
		case cursor.ObservedThrough != nil:
			through = cursor.ObservedThrough[form]
		case o.Observable:
			through = cursor.watermark(form)
		}
		coverage, missing := formCoverage(FormCoverage{Host: host, HostName: names[host], Form: form,
			FirstObservedAt: o.FirstObservedAt}, o, through, at, from, to, retained, gaps[key])
		out.Forms = append(out.Forms, coverage)
		out.Missing = append(out.Missing, missing...)
		if coverage.Through != nil && (out.Through == nil || coverage.Through.Before(*out.Through)) {
			out.Through = coverage.Through
		}
		if coverage.State == CoverageObserved {
			observed++
		}
		if len(coverage.Intervals) > 0 {
			covered++
		}
	}
	if len(out.Forms) > 0 {
		switch {
		case observed == len(out.Forms):
			out.State = CoverageObserved
		case covered > 0:
			out.State = CoveragePartial
		default:
			out.State = CoverageUnobservable
		}
	}
	return out, nil
}

// formCoverage clips the known reasons to the query window and subtracts reported gaps from the
// retained observation window. Gaps are ordered by start, so advancing start also merges overlaps.
func formCoverage(form FormCoverage, observer Observer, through, pulled, from, to, retained time.Time, gaps []CoverageGap) (FormCoverage, []CoverageGap) {
	form.State = CoverageUnobservable
	form.Intervals = []CoverageInterval{}
	var missing []CoverageGap
	add := func(reason, detail string, start, end time.Time) {
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if start.Before(end) {
			missing = append(missing, CoverageGap{Host: form.Host, HostName: form.HostName, Form: form.Form,
				Reason: reason, Detail: detail, From: &start, To: &end})
		}
	}

	start := from
	add("retention", "", from, retained)
	if retained.After(start) {
		start = retained
	}
	if first := form.FirstObservedAt; first != nil {
		add("not_observed_yet", "", from, *first)
		if first.After(start) {
			start = *first
		}
	} else {
		if observer.Reason == "" {
			add("not_observed_yet", "", from, to)
		}
		through = time.Time{}
	}
	// An Edge's clock can be ahead of the server. The receipt time bounds a reported mark.
	if pulled.Before(through) {
		through = pulled
	}
	if !through.IsZero() {
		form.Through = &through
	}
	for _, gap := range gaps {
		add(gap.Reason, gap.Detail, *gap.From, *gap.To)
	}
	tolerance := to.Add(-2 * pullInterval)
	if !observer.Observable && observer.Reason != "" {
		add(observer.Reason, observer.Detail, through, to)
	} else if observer.Observable && form.FirstObservedAt != nil &&
		(!through.After(start) || through.Before(tolerance)) {
		missingFrom := through
		if start.After(missingFrom) {
			missingFrom = start
		}
		add("not_pulled", "", missingFrom, to)
	}

	if form.Through == nil {
		return form, missing
	}
	end := to
	if through.Before(end) {
		end = through
	}
	for _, gap := range gaps {
		if !start.Before(end) || !gap.From.Before(end) {
			break
		}
		if start.Before(*gap.From) {
			form.Intervals = append(form.Intervals, CoverageInterval{From: start, To: *gap.From})
		}
		if gap.To.After(start) {
			start = *gap.To
		}
	}
	if start.Before(end) {
		form.Intervals = append(form.Intervals, CoverageInterval{From: start, To: end})
	}
	if len(form.Intervals) > 0 {
		form.State = CoverageObserved
		if len(missing) > 0 {
			form.State = CoveragePartial
		}
	}
	return form, missing
}

// Summarize counts records overlapping [from, to]: per object the count, the abnormal count
// and its newest record; the objects with the newest record first.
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
	rows, err := m.pool.Query(ctx, `SELECT host, form, observable, reason, detail, hooks, mode, first_observed_at, checked_at
		FROM restart_observers WHERE host = $1 ORDER BY form`, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Observer{}
	for rows.Next() {
		var o Observer
		if err := rows.Scan(&o.Host, &o.Form, &o.Observable, &o.Reason, &o.Detail, &o.Hooks, &o.Mode, &o.FirstObservedAt, &o.CheckedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
