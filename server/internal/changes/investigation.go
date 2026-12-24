package changes

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/kube"
)

type investigationChange = struct {
	Item    json.RawMessage
	Matched bool
}

// InvestigationChanges returns operation metadata, marking which targets the scope confirms.
// When a Kubernetes reader is wired via UseKube, recent workload rollout/image changes in the
// time window are surfaced alongside Picus change_records.
func (m *Module) InvestigationChanges(ctx context.Context, deviceIDs []int64, hostNames, componentNames []string, componentsResolved bool, start, end time.Time, limit int) ([]investigationChange, error) {
	var items []investigationChange
	if m.pool != nil {
		rows, err := m.pool.Query(ctx, `SELECT picked.item, scope.matched
        FROM (VALUES (true), (false)) AS scope(matched)
        CROSS JOIN LATERAL (
            SELECT c.id, c.created_at AS started_at, jsonb_build_object('id', c.id, 'title', c.title,
                'component', c.component, 'from_version', c.from_version, 'to_version', c.to_version,
                'started_at', c.created_at, 'finished_at', c.closed_at, 'status', c.status, 'result', c.outcome) AS item
            FROM change_records c
            WHERE c.created_at <= $4 AND COALESCE(c.closed_at, $4) >= $3
              AND scope.matched = (($7 AND COALESCE(lower(c.component) = ANY($6), false))
                  OR CASE WHEN cardinality($1::bigint[]) > 0 THEN EXISTS (
                      SELECT 1 FROM terminal_windows w WHERE w.change_id = c.id AND w.device_id = ANY($1)
                  ) OR EXISTS (
                      SELECT 1 FROM change_events e WHERE e.change_id = c.id AND e.device_id = ANY($1)
                  ) ELSE false END)
              AND (scope.matched OR (NOT $7 AND lower(c.component) = ANY($6)) OR EXISTS (
                  SELECT 1 FROM terminal_windows w WHERE w.change_id = c.id AND lower(w.device_name) = ANY($2)
              ))
            ORDER BY c.created_at DESC, c.id DESC LIMIT $5
        ) picked
        WHERE CASE WHEN scope.matched THEN cardinality($1) > 0 OR ($7 AND cardinality($6::text[]) > 0)
                   ELSE cardinality($2::text[]) > 0 OR (NOT $7 AND cardinality($6) > 0) END
        ORDER BY picked.started_at DESC, picked.id DESC`, deviceIDs, hostNames, start, end, limit, componentNames, componentsResolved)
		if err != nil {
			return nil, err
		}
		items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[investigationChange])
		if err != nil {
			return nil, err
		}
	}
	if m.kube == nil {
		return items, nil
	}
	kubeChanges, err := m.kube.WorkloadChanges(ctx, start, end)
	if err != nil || len(kubeChanges) == 0 {
		return items, nil
	}
	return mergeKubeChanges(items, kubeChanges, hostNames, componentNames, componentsResolved, limit), nil
}

func mergeKubeChanges(existing []investigationChange, kubeChanges []kube.WorkloadChange, hostNames, componentNames []string, componentsResolved bool, limit int) []investigationChange {
	compSet := make(map[string]bool, len(componentNames))
	for _, name := range componentNames {
		if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
			compSet[n] = true
		}
	}
	hostSet := make(map[string]bool, len(hostNames))
	for _, name := range hostNames {
		if n := strings.ToLower(strings.TrimSpace(name)); n != "" {
			hostSet[n] = true
		}
	}

	type dated struct {
		change    investigationChange
		startedAt time.Time
	}
	parseStartedAt := func(raw json.RawMessage) time.Time {
		var probe struct {
			StartedAt time.Time `json:"started_at"`
		}
		_ = json.Unmarshal(raw, &probe)
		return probe.StartedAt
	}
	var matched, uncertain []dated
	for _, item := range existing {
		d := dated{change: item, startedAt: parseStartedAt(item.Item)}
		if item.Matched {
			matched = append(matched, d)
		} else {
			uncertain = append(uncertain, d)
		}
	}

	for _, wc := range kubeChanges {
		nameLower := strings.ToLower(wc.Name)
		nsNameLower := strings.ToLower(wc.Namespace + "/" + wc.Name)
		kindNsNameLower := strings.ToLower(wc.Kind + "/" + wc.Namespace + "/" + wc.Name)
		compMatch := compSet[nameLower] || compSet[nsNameLower] || compSet[kindNsNameLower]
		hostMatch := false
		for _, node := range wc.Nodes {
			if hostSet[strings.ToLower(strings.TrimSpace(node))] {
				hostMatch = true
				break
			}
		}
		if !compMatch && !hostMatch {
			continue
		}
		title := fmt.Sprintf("Kubernetes %s %s/%s 版本变更", wc.Kind, wc.Namespace, wc.Name)
		if wc.Revision != "" {
			title += " (rev " + wc.Revision + ")"
		}
		payload := map[string]any{
			"source":       "kubernetes",
			"title":        title,
			"component":    wc.Name,
			"cluster":      wc.Cluster,
			"namespace":    wc.Namespace,
			"kind":         wc.Kind,
			"workload":     wc.Name,
			"from_version": strings.Join(wc.FromImages, ", "),
			"to_version":   strings.Join(wc.ToImages, ", "),
			"started_at":   wc.ChangedAt,
			"status":       wc.Status,
		}
		if wc.Revision != "" {
			payload["revision"] = wc.Revision
		}
		if wc.FromRevision != "" {
			payload["from_revision"] = wc.FromRevision
		}
		if len(wc.Nodes) > 0 {
			payload["hosts"] = wc.Nodes
		}
		if wc.Reason != "" {
			payload["reason"] = wc.Reason
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			continue
		}
		isMatched := componentsResolved && (compMatch || hostMatch)
		d := dated{change: investigationChange{Item: raw, Matched: isMatched}, startedAt: wc.ChangedAt}
		if isMatched {
			matched = append(matched, d)
		} else {
			uncertain = append(uncertain, d)
		}
	}

	sortDated := func(list []dated) []dated {
		sort.SliceStable(list, func(i, j int) bool {
			return list[i].startedAt.After(list[j].startedAt)
		})
		if limit > 0 && len(list) > limit {
			list = list[:limit]
		}
		return list
	}
	matched = sortDated(matched)
	uncertain = sortDated(uncertain)

	out := make([]investigationChange, 0, len(matched)+len(uncertain))
	for _, d := range matched {
		out = append(out, d.change)
	}
	for _, d := range uncertain {
		out = append(out, d.change)
	}
	return out
}
