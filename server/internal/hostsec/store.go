package hostsec

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/devices"
	"picus/internal/hostrules"
)

type ruleStat struct {
	OpenCount          int   `json:"open_count"`
	DeviceCount        int   `json:"device_count"`
	NotApplicableCount int   `json:"not_applicable_count"`
	AvgDurationMS      int64 `json:"avg_duration_ms"`
}

type ruleEntry struct {
	ID             string            `json:"id"`
	Category       string            `json:"category"`
	Kind           string            `json:"kind"`
	Level          string            `json:"level"`
	Source         string            `json:"source"`
	CostMS         int               `json:"cost_ms"`
	Requires       []string          `json:"requires"`
	CoveredBy      string            `json:"covered_by"`
	Enabled        bool              `json:"enabled"`
	DefaultEnabled bool              `json:"default_enabled"`
	CatalogSource  string            `json:"catalog_source"`
	CatalogLayers  []string          `json:"catalog_layers"`
	UIValue        any               `json:"ui_value"`
	DefaultLevel   string            `json:"default_level"`
	DefaultLevels  *hostrules.Levels `json:"default_levels"`
	LevelEditable  bool              `json:"level_editable"`
	Version        int               `json:"version"`
	Params         []ruleParamEntry  `json:"params"`
	Levels         *hostrules.Levels `json:"levels"`
	ruleStat
}

type ruleParamEntry struct {
	Name    string      `json:"name"`
	Value   float64     `json:"value"`
	Default float64     `json:"default"`
	Range   *[2]float64 `json:"range"`
	Attr    string      `json:"attr"`
}

func (m *Module) ruleStats(ctx context.Context) (map[string]ruleStat, error) {
	rows, err := m.pool.Query(ctx, `WITH coverage AS (
		SELECT rule_id, count(*) AS device_count,
			count(*) FILTER (WHERE state IN ('not_applicable', 'unsupported')) AS not_applicable_count,
			avg(duration_ms)::bigint AS avg_duration_ms
		FROM host_security_checks GROUP BY rule_id
	), findings AS (
		SELECT rule_id, count(*) AS open_count FROM host_security_findings WHERE status = 'open' GROUP BY rule_id
	)
	SELECT rule_id, COALESCE(f.open_count, 0), COALESCE(c.device_count, 0),
		COALESCE(c.not_applicable_count, 0), COALESCE(c.avg_duration_ms, 0)
	FROM coverage c FULL JOIN findings f USING (rule_id)`)
	if err != nil {
		return nil, err
	}
	stats := map[string]ruleStat{}
	var id string
	var s ruleStat
	_, err = pgx.ForEachRow(rows, []any{&id, &s.OpenCount, &s.DeviceCount, &s.NotApplicableCount, &s.AvgDurationMS}, func() error {
		stats[id] = s
		return nil
	})
	return stats, err
}

func (m *Module) rules(ctx context.Context) ([]ruleEntry, error) {
	stats, err := m.ruleStats(ctx)
	if err != nil {
		return nil, err
	}
	unlock := catalog.Lock("host-checks")
	defer unlock()
	versions, err := catalogedit.LatestVersions(ctx, m.pool, "host-checks")
	if err != nil {
		return nil, err
	}
	all := hostrules.All()
	items := make([]ruleEntry, 0, len(all))
	for _, r := range all {
		s := stats[r.ID]
		below, _ := hostrules.BelowUI(r.ID)
		layers := []string{"builtin"}
		if below.CatalogSource == "file" {
			layers = append(layers, "file")
		}
		var uiValue any
		if r.CatalogSource == "ui" {
			layers = append(layers, "ui")
			value, err := catalogedit.YAMLValue([]byte(r.UIYAML))
			if err != nil {
				return nil, err
			}
			uiValue = value
		}
		if r.CoveredBy != "" {
			s = ruleStat{}
		}
		params := make([]ruleParamEntry, 0, len(r.Params))
		for i, param := range r.Params {
			params = append(params, ruleParamEntry{
				Name: param.Name, Value: param.Value, Default: below.Params[i].Value, Range: &param.Range, Attr: param.Attr,
			})
		}
		items = append(items, ruleEntry{
			ID: r.ID, Category: r.Category, Kind: r.Kind, Level: r.Level, Source: r.Source,
			CostMS: r.CostMS, Requires: append([]string{}, r.Requires...), CoveredBy: r.CoveredBy,
			Enabled: r.Enabled, DefaultEnabled: below.Enabled, CatalogSource: r.CatalogSource, Version: versions[r.ID].Version,
			CatalogLayers: layers, UIValue: uiValue, DefaultLevel: below.Level, DefaultLevels: below.Levels,
			LevelEditable: r.CoveredBy == "" && r.Judge == nil && r.Levels == nil,
			Params:        params, Levels: r.Levels, ruleStat: s,
		})
	}
	return items, nil
}

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type task struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Enabled         bool       `json:"enabled"`
	IntervalMinutes int        `json:"interval_minutes"`
	DeviceIDs       []int64    `json:"device_ids"`
	RuleIDs         []string   `json:"rule_ids"`
	NextRunAt       *time.Time `json:"next_run_at"`
	CreatedAt       time.Time  `json:"created_at"`
	LastRun         *run       `json:"last_run"`
}

type run struct {
	ID            int64        `json:"id"`
	TaskName      string       `json:"task_name"`
	Trigger       string       `json:"trigger"`
	TriggeredBy   string       `json:"triggered_by"`
	Status        string       `json:"status"`
	CreatedAt     time.Time    `json:"created_at"`
	StartedAt     *time.Time   `json:"started_at"`
	DurationMS    int64        `json:"duration_ms"`
	DeviceTotal   int          `json:"device_total"`
	DeviceDone    int          `json:"device_done"`
	RuleTotal     int          `json:"rule_total"`
	NewCount      int          `json:"new_count"`
	OpenCount     int          `json:"open_count"`
	FailedDevices int          `json:"failed_devices"`
	Skipped       []runSkipped `json:"skipped"`
}

type runSkipped struct {
	RuleID  string `json:"rule_id"`
	Devices int    `json:"devices"`
}

// runColumns projects only the fields public to the list, task history, and run detail.
const runColumns = `r.id, r.task_name, r.trigger, r.triggered_by, r.status,
	r.created_at, r.started_at,
	GREATEST((extract(epoch FROM COALESCE(r.finished_at, now()) - r.started_at) * 1000)::bigint, 0) AS duration_ms,
	r.device_total, progress.device_done, COALESCE(cardinality(r.rule_ids), 0) AS rule_total,
	r.new_count, r.open_count, progress.failed_devices,
	COALESCE((SELECT jsonb_agg(to_jsonb(s) ORDER BY s.devices DESC, s.rule_id) FROM (
		SELECT skipped.key AS rule_id, count(*) AS devices
		FROM host_security_run_devices d CROSS JOIN LATERAL jsonb_each_text(d.skipped) skipped
		WHERE d.run_id = r.id AND split_part(skipped.value, ':', 1) IN ('not_applicable', 'unsupported', 'edge_outdated')
		GROUP BY skipped.key
	) s), '[]'::jsonb) AS skipped`

const runProgressSQL = `CROSS JOIN LATERAL (
	SELECT count(*) AS device_done, count(*) FILTER (WHERE status <> 'ok') AS failed_devices
	FROM host_security_run_devices WHERE run_id = r.id
) progress`

func (m *Module) tasks(ctx context.Context, db queryer, id int64) ([]task, error) {
	rows, err := db.Query(ctx, `SELECT to_jsonb(t) || jsonb_build_object('last_run', (
		SELECT to_jsonb(summary) FROM (
			SELECT `+runColumns+` FROM (
				SELECT * FROM host_security_runs WHERE task_id = t.id ORDER BY created_at DESC, id DESC LIMIT 1
			) r `+runProgressSQL+`
		) summary
	)) FROM host_security_tasks t WHERE ($1::bigint = 0 OR t.id = $1) ORDER BY t.id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]task{}, rows, pgx.RowTo[task])
}

func (m *Module) runs(ctx context.Context, taskID int64, limit int) ([]run, error) {
	rows, err := m.pool.Query(ctx, `SELECT to_jsonb(summary) FROM (
		SELECT `+runColumns+` FROM (
			SELECT * FROM host_security_runs WHERE ($1::bigint = 0 OR task_id = $1)
			ORDER BY created_at DESC, id DESC LIMIT $2
		) r `+runProgressSQL+`
	) summary ORDER BY summary.created_at DESC, summary.id DESC`, taskID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]run{}, rows, pgx.RowTo[run])
}

type runDevice struct {
	DeviceID   int64           `json:"device_id"`
	DeviceName string          `json:"device_name"`
	Status     string          `json:"status"`
	Detail     string          `json:"detail"`
	DurationMS int64           `json:"duration_ms"`
	NewCount   int             `json:"new_count"`
	Skipped    []deviceSkipped `json:"skipped"`
}

type deviceSkipped struct {
	RuleID string `json:"rule_id"`
	Reason string `json:"reason"`
}

type runDetails struct {
	run
	Devices []runDevice `json:"devices"`
}

func (m *Module) runDetails(ctx context.Context, runID int64) (runDetails, error) {
	var out runDetails
	err := m.pool.QueryRow(ctx, `SELECT to_jsonb(summary) FROM (
		SELECT `+runColumns+`,
			COALESCE((SELECT jsonb_agg(to_jsonb(entry) ORDER BY entry.device_name, entry.device_id) FROM (
				SELECT planned.device_id, COALESCE(d.device_name, dev.name, '') AS device_name,
					COALESCE(d.status, 'pending') AS status, COALESCE(d.detail, '') AS detail,
					COALESCE(d.duration_ms, 0) AS duration_ms, COALESCE(d.new_count, 0) AS new_count,
					COALESCE((SELECT jsonb_agg(jsonb_build_object('rule_id', key, 'reason', value) ORDER BY key)
						FROM jsonb_each_text(d.skipped)), '[]'::jsonb) AS skipped
				FROM unnest(r.device_ids) planned(device_id)
				LEFT JOIN host_security_run_devices d ON d.run_id = r.id AND d.device_id = planned.device_id
				LEFT JOIN devices dev ON dev.id = planned.device_id
				WHERE r.started_at IS NOT NULL
			) entry), '[]'::jsonb) AS devices
		FROM host_security_runs r `+runProgressSQL+` WHERE r.id = $1
	) summary`, runID).Scan(&out)
	return out, err
}

type finding struct {
	ID          int64      `json:"id"`
	DeviceID    int64      `json:"device_id"`
	DeviceName  string     `json:"device_name"`
	RuleID      string     `json:"rule_id"`
	Category    string     `json:"category"`
	ItemKey     string     `json:"item_key"`
	Change      string     `json:"change"`
	Level       string     `json:"level"`
	Status      string     `json:"status"`
	Summary     string     `json:"summary"`
	FirstSeenAt time.Time  `json:"first_seen_at"`
	LastSeenAt  time.Time  `json:"last_seen_at"`
	ClosedAt    *time.Time `json:"closed_at"`
	ClosedBy    string     `json:"closed_by"`
	Note        string     `json:"note"`
	IncidentID  *int64     `json:"incident_id"`
}

type findingDetails struct {
	finding
	Fingerprint    string            `json:"fingerprint"`
	Evidence       []string          `json:"evidence"`
	Attrs          map[string]string `json:"attrs"`
	Baseline       *baselineEntry    `json:"baseline"`
	TopologyNodeID *int64            `json:"topology_node_id"`
}

type baselineEntry struct {
	ID          int64     `json:"id"`
	Fingerprint string    `json:"fingerprint"`
	Summary     string    `json:"summary"`
	Source      string    `json:"source"`
	AcceptedBy  string    `json:"accepted_by"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"created_at"`
}

type baselineItem struct {
	baselineEntry
	RuleID  string `json:"rule_id"`
	ItemKey string `json:"item_key"`
}

const findingDetailSQL = `SELECT to_jsonb(f) || jsonb_build_object('baseline', (
	SELECT to_jsonb(b) - 'device_id' - 'rule_id' - 'item_key' FROM host_security_baseline b
	WHERE b.device_id = f.device_id AND b.rule_id = f.rule_id AND b.item_key = f.item_key
)) FROM host_security_findings f WHERE f.id = $1`

type findingQuery struct {
	deviceID                         int64
	status, level, rule, category, q string
	limit, offset                    int
}

func (m *Module) findings(ctx context.Context, q findingQuery) (items []finding, total int, counts map[string]int, err error) {
	var categoryIDs []string
	if q.category != "" {
		categoryIDs = []string{}
		for _, r := range hostrules.All() {
			if r.Category == q.category {
				categoryIDs = append(categoryIDs, r.ID)
			}
		}
	}
	err = m.pool.QueryRow(ctx, `WITH filtered AS (
		SELECT id, device_id, device_name, rule_id, item_key, change, level, status, summary,
			first_seen_at, last_seen_at, closed_at, closed_by, note, incident_id,
			array_position($8::text[], level) AS level_order
		FROM host_security_findings
		WHERE ($1::bigint = 0 OR device_id = $1)
		  AND ($3::text = '' OR level = $3)
		  AND ($4::text = '' OR rule_id = $4)
		  AND ($5::text = '' OR strpos(lower(summary), lower($5)) > 0
			OR strpos(lower(item_key), lower($5)) > 0 OR strpos(lower(device_name), lower($5)) > 0)
		  AND ($9::text[] IS NULL OR rule_id = ANY($9))
	), matching AS (SELECT * FROM filtered WHERE $2::text = 'all' OR status = $2)
	SELECT COALESCE(jsonb_agg(to_jsonb(page) - 'level_order' ORDER BY level_order, last_seen_at DESC, id DESC), '[]'::jsonb),
		(SELECT count(*) FROM matching),
		(SELECT jsonb_build_object(
			'open', count(*) FILTER (WHERE status = 'open'),
			'accepted', count(*) FILTER (WHERE status = 'accepted'),
			'ignored', count(*) FILTER (WHERE status = 'ignored'),
			'fixed', count(*) FILTER (WHERE status = 'fixed')) FROM filtered)
	FROM (SELECT * FROM matching ORDER BY level_order, last_seen_at DESC, id DESC LIMIT $6 OFFSET $7) page`,
		q.deviceID, q.status, q.level, q.rule, q.q, q.limit, q.offset, hostrules.LevelOrder, categoryIDs).Scan(&items, &total, &counts)
	for i := range items {
		if r, ok := hostrules.Lookup(items[i].RuleID); ok {
			items[i].Category = r.Category
		}
	}
	return items, total, counts, err
}

func (m *Module) baseline(ctx context.Context, deviceID int64, ruleID string) ([]baselineItem, error) {
	rows, err := m.pool.Query(ctx, `SELECT to_jsonb(b) FROM host_security_baseline b
		WHERE device_id = $1 AND rule_id = $2 ORDER BY summary, id LIMIT 1000`, deviceID, ruleID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]baselineItem{}, rows, pgx.RowTo[baselineItem])
}

type deviceScan struct {
	Status      string     `json:"status"`
	Detail      string     `json:"detail"`
	Root        string     `json:"root"`
	ScannedAt   *time.Time `json:"scanned_at"`
	AttemptedAt *time.Time `json:"attempted_at"`
	Scanning    bool       `json:"scanning"`
}

type ruleStatus struct {
	ID            string     `json:"id"`
	Category      string     `json:"category"`
	Kind          string     `json:"kind"`
	Enabled       bool       `json:"enabled"`
	CoveredBy     string     `json:"covered_by"`
	State         string     `json:"state"`
	Detail        string     `json:"detail"`
	Source        string     `json:"source"`
	ItemCount     int        `json:"item_count"`
	Truncated     bool       `json:"truncated"`
	BaselineReady bool       `json:"baseline_ready"`
	BaselineCount int        `json:"baseline_count"`
	DurationMS    int64      `json:"duration_ms"`
	ScannedAt     *time.Time `json:"scanned_at"`
}

func (m *Module) scanStatus(ctx context.Context, deviceID int64) (deviceScan, []ruleStatus, error) {
	var scan deviceScan
	var recorded []ruleStatus
	err := m.pool.QueryRow(ctx, `SELECT COALESCE(s.status, 'pending'), COALESCE(s.detail, ''), COALESCE(s.root, ''),
		s.scanned_at, s.attempted_at,
		EXISTS (SELECT 1 FROM host_security_runs r WHERE r.status IN ('queued', 'running')
			AND (d.id = ANY(r.device_ids) OR (r.status = 'queued' AND r.device_ids IS NULL))),
		COALESCE((
			SELECT jsonb_agg(to_jsonb(c) || jsonb_build_object('id', c.rule_id, 'baseline_count', (
				SELECT count(*) FROM host_security_baseline b WHERE b.device_id = c.device_id AND b.rule_id = c.rule_id
			))) FROM host_security_checks c WHERE c.device_id = d.id
		), '[]'::jsonb)
		FROM (SELECT $1::bigint AS id) d LEFT JOIN host_security_devices s ON s.device_id = d.id`, deviceID).
		Scan(&scan.Status, &scan.Detail, &scan.Root, &scan.ScannedAt, &scan.AttemptedAt, &scan.Scanning, &recorded)
	if err != nil {
		return deviceScan{}, nil, err
	}
	byID := make(map[string]ruleStatus, len(recorded))
	for _, c := range recorded {
		byID[c.ID] = c
	}
	all := hostrules.All()
	out := make([]ruleStatus, 0, len(all))
	for _, r := range all {
		c, ok := byID[r.ID]
		if !ok {
			c.State = "pending"
		}
		c.ID, c.Category, c.Kind, c.CoveredBy = r.ID, r.Category, r.Kind, r.CoveredBy
		c.Enabled = r.Enabled
		if !c.Enabled {
			c.State = "disabled"
		}
		out = append(out, c)
	}
	return scan, out, nil
}

type levelCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
}

type deviceOverview struct {
	DeviceID   int64       `json:"device_id"`
	DeviceName string      `json:"device_name"`
	Status     string      `json:"status"`
	Detail     string      `json:"detail"`
	ScannedAt  *time.Time  `json:"scanned_at"`
	Open       levelCounts `json:"open"`
}

// OpenFindingCounts 使用安全概览的设备范围和未关闭发现口径。
func (m *Module) OpenFindingCounts(ctx context.Context) (total, highRisk int, enabled bool, err error) {
	list, err := m.devs.Devices(ctx)
	if err != nil {
		return 0, 0, false, err
	}
	_, counts, err := m.deviceOverviews(ctx, list)
	highRisk = counts.Critical + counts.High
	return highRisk + counts.Medium + counts.Low, highRisk, m.opts.Config.Enabled, err
}

func (m *Module) deviceOverviews(ctx context.Context, list []devices.Device) ([]deviceOverview, levelCounts, error) {
	byID := make(map[int64]string, len(list))
	ids := make([]int64, 0, len(list))
	for _, d := range list {
		ids = append(ids, d.ID)
		byID[d.ID] = d.Name
	}
	rows, err := m.pool.Query(ctx, `WITH open_counts AS (
		SELECT device_id, count(*) FILTER (WHERE level = 'critical') AS critical,
			count(*) FILTER (WHERE level = 'high') AS high, count(*) FILTER (WHERE level = 'medium') AS medium,
			count(*) FILTER (WHERE level = 'low') AS low
		FROM host_security_findings WHERE status = 'open' AND device_id = ANY($1::bigint[]) GROUP BY device_id
	)
	SELECT d.id, COALESCE(s.status, 'pending'), COALESCE(s.detail, ''), s.scanned_at,
		COALESCE(o.critical, 0), COALESCE(o.high, 0), COALESCE(o.medium, 0), COALESCE(o.low, 0)
	FROM unnest($1::bigint[]) d(id) LEFT JOIN host_security_devices s ON s.device_id = d.id
	LEFT JOIN open_counts o ON o.device_id = d.id`, ids)
	if err != nil {
		return nil, levelCounts{}, err
	}
	out := make([]deviceOverview, 0, len(list))
	var d deviceOverview
	var total levelCounts
	_, err = pgx.ForEachRow(rows, []any{&d.DeviceID, &d.Status, &d.Detail, &d.ScannedAt,
		&d.Open.Critical, &d.Open.High, &d.Open.Medium, &d.Open.Low}, func() error {
		d.DeviceName = byID[d.DeviceID]
		out = append(out, d)
		total.Critical += d.Open.Critical
		total.High += d.Open.High
		total.Medium += d.Open.Medium
		total.Low += d.Open.Low
		return nil
	})
	slices.SortStableFunc(out, func(a, b deviceOverview) int {
		return strings.Compare(a.DeviceName, b.DeviceName)
	})
	return out, total, err
}
