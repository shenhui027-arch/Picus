package hostsec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/hostrules"
	"picus/internal/incidents"
)

// unknownFingerprint is what an Edge sends when it could not read an item's fingerprint this time.
const unknownFingerprint = "?"

const lockDeviceSQL = `SELECT pg_advisory_xact_lock(hashtext('hostsec:' || $1))`

// ingest stores coverage, baseline, findings and incidents in the device-locked run transaction.
func (m *Module) ingest(ctx context.Context, tx pgx.Tx, runID int64, d devices.Device, res edgeproto.SecurityScanResult, skipped map[string]string) error {
	if len(res.Checks) == 0 {
		return nil
	}
	now := time.Now().UTC()
	seen := make(map[string]bool, len(res.Checks))
	for _, c := range res.Checks {
		rule, ok := hostrules.Lookup(c.ID)
		if !ok || !rule.Enabled || rule.CoveredBy != "" || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		observedAt := res.At
		if observedAt.IsZero() || rule.Facts != nil {
			observedAt = now
		}
		applied, err := m.applyCheck(ctx, tx, runID, d, rule, c, now, observedAt)
		if err != nil {
			return err
		}
		if !applied {
			continue
		}
		switch c.State {
		case edgeproto.SecurityNotApplicable:
			skipped[c.ID] = c.State
			if c.Detail != "" {
				skipped[c.ID] += ": " + c.Detail
			}
		case edgeproto.SecurityUnsupported:
			skipped[c.ID] = c.State
		case edgeproto.SecurityFailed:
			if c.Detail == "no_answer" || c.Detail == "bad_answer" {
				skipped[c.ID] = c.State + ": " + c.Detail
				continue
			}
		}
		if err := m.syncIncident(ctx, tx, d, rule); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) applyCheck(ctx context.Context, tx pgx.Tx, runID int64, d devices.Device, rule hostrules.Rule, c edgeproto.SecurityCheck, now, observedAt time.Time) (bool, error) {
	var ready bool
	err := tx.QueryRow(ctx, `INSERT INTO host_security_checks
		(device_id, rule_id, state, detail, source, item_count, truncated, duration_ms, scanned_at, observed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (device_id, rule_id) DO UPDATE SET state = EXCLUDED.state, detail = EXCLUDED.detail,
		source = EXCLUDED.source, item_count = EXCLUDED.item_count, truncated = EXCLUDED.truncated,
		duration_ms = EXCLUDED.duration_ms, scanned_at = EXCLUDED.scanned_at, observed_at = EXCLUDED.observed_at
		WHERE host_security_checks.observed_at <= EXCLUDED.observed_at
		RETURNING baseline_ready`, d.ID, c.ID, c.State, c.Detail, c.Source, len(c.Items), c.Truncated, c.DurationMS, now, observedAt).Scan(&ready)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// An answer without an item list is not a look that found nothing.
	ran := (c.State == edgeproto.SecurityOK || c.State == edgeproto.SecurityDegraded) && c.Items != nil
	if !ran {
		return true, nil
	}
	complete := c.State == edgeproto.SecurityOK && !c.Truncated
	if rule.Kind == hostrules.Inventory && !ready {
		// The baseline is one complete look, taken whole: a partial one could miss an item, or keep
		// a fingerprint the complete look no longer has.
		if !complete {
			return true, nil
		}
		for _, item := range c.Items {
			if _, err := tx.Exec(ctx, `INSERT INTO host_security_baseline
				(device_id, rule_id, item_key, fingerprint, summary, source)
				VALUES ($1, $2, $3, $4, $5, 'auto') ON CONFLICT (device_id, rule_id, item_key) DO NOTHING`,
				d.ID, c.ID, item.Key, item.Fingerprint, item.Summary); err != nil {
				return false, err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE host_security_checks SET baseline_ready = true WHERE device_id = $1 AND rule_id = $2`, d.ID, c.ID)
		return true, err
	}

	rows, err := tx.Query(ctx, `SELECT item_key, fingerprint, source FROM host_security_baseline
		WHERE device_id = $1 AND rule_id = $2`, d.ID, c.ID)
	if err != nil {
		return false, err
	}
	type baselineMark struct {
		fingerprint string
		source      string
	}
	baseline := map[string]baselineMark{}
	var key string
	var mark baselineMark
	if _, err := pgx.ForEachRow(rows, []any{&key, &mark.fingerprint, &mark.source}, func() error {
		baseline[key] = mark
		return nil
	}); err != nil {
		return false, err
	}
	rows, err = tx.Query(ctx, `SELECT item_key, id FROM host_security_findings
		WHERE device_id = $1 AND rule_id = $2 AND status = 'open'`, d.ID, c.ID)
	if err != nil {
		return false, err
	}
	open := map[string]int64{}
	var id int64
	if _, err := pgx.ForEachRow(rows, []any{&key, &id}, func() error {
		open[key] = id
		return nil
	}); err != nil {
		return false, err
	}
	seen := make([]string, 0, len(c.Items))
	for _, item := range c.Items {
		seen = append(seen, item.Key)
		old, known := baseline[item.Key]
		if old.source == "ignored" {
			continue
		}
		change := hostrules.ChangeFound
		if rule.Kind == hostrules.Inventory {
			switch {
			case !known:
				change = hostrules.ChangeNew
			// "?" is a fingerprint the Edge could not read this time (a process it could not see):
			// unknown, not changed.
			case old.fingerprint != item.Fingerprint && item.Fingerprint != unknownFingerprint && old.fingerprint != unknownFingerprint:
				change = hostrules.ChangeChanged
			default:
				continue
			}
		} else if old.source == "accepted" && (old.fingerprint == "" || old.fingerprint == item.Fingerprint) {
			continue
		}
		lvl, ok := rule.Judged(change, item)
		if !ok {
			continue
		}
		delete(open, item.Key)
		if item.Evidence == nil {
			item.Evidence = []string{}
		}
		if item.Attrs == nil {
			item.Attrs = map[string]string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO host_security_findings
			(device_id, device_name, rule_id, item_key, fingerprint, change, level, status,
			 summary, evidence, attrs, first_seen_at, last_seen_at, first_run_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'open', $8, $9, $10, $11, $11, $12)
			ON CONFLICT (device_id, rule_id, item_key) WHERE status = 'open' DO UPDATE
			SET fingerprint = EXCLUDED.fingerprint, change = EXCLUDED.change,
				level = CASE WHEN array_position($13::text[], EXCLUDED.level) < array_position($13::text[], host_security_findings.level)
					THEN EXCLUDED.level ELSE host_security_findings.level END,
				summary = EXCLUDED.summary, evidence = EXCLUDED.evidence, attrs = EXCLUDED.attrs,
				last_seen_at = EXCLUDED.last_seen_at`,
			d.ID, d.Name, c.ID, item.Key, item.Fingerprint, change, lvl, item.Summary, item.Evidence, item.Attrs, now, runID, hostrules.LevelOrder); err != nil {
			return false, err
		}
	}
	if !complete {
		return true, nil
	}
	if rule.Kind == hostrules.Inventory {
		if _, err := tx.Exec(ctx, `DELETE FROM host_security_baseline
			WHERE device_id = $1 AND rule_id = $2 AND source = 'auto' AND NOT (item_key = ANY($3::text[]))`,
			d.ID, c.ID, seen); err != nil {
			return false, err
		}
	}
	if len(open) > 0 {
		closed := make([]int64, 0, len(open))
		for _, id := range open {
			closed = append(closed, id)
		}
		_, err = tx.Exec(ctx, `UPDATE host_security_findings SET status = 'fixed', closed_at = $2 WHERE id = ANY($1::bigint[])`,
			closed, now)
		return true, err
	}
	return true, nil
}

// occurrenceQuiet is how long an occurrence finding (one the logs date, such as a process the kernel
// killed for memory) keeps its incident going after it last happened. The finding itself stays open
// while the Edge still sees the occurrence in the logs it reads.
const occurrenceQuiet = 30 * time.Minute

// lastOccurred is when an occurrence finding last happened, from the time its item carries; false
// for a finding that is a standing state rather than something that happened.
func lastOccurred(attrs map[string]string) (time.Time, bool) {
	for _, name := range []string{"latest", "last"} {
		if at, err := time.Parse(time.RFC3339, attrs[name]); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// syncIncident links new findings to the device and rule's incident, or resolves it when no open finding qualifies.
// An occurrence that has not happened again for occurrenceQuiet no longer qualifies; one that happens
// after its incident was resolved is new again.
func (m *Module) syncIncident(ctx context.Context, tx pgx.Tx, d devices.Device, rule hostrules.Rule) error {
	type sighting struct {
		id         int64
		level      string
		itemKey    string
		incidentID *int64
		attrs      map[string]string
		active     bool
		resolvedAt *time.Time
	}
	now := time.Now().UTC()
	rows, err := tx.Query(ctx, `SELECT f.id, f.level, f.item_key, f.incident_id, f.attrs,
			COALESCE(i.status IN ('firing', 'acknowledged'), false), i.resolved_at
		FROM host_security_findings f LEFT JOIN incidents i ON i.id = f.incident_id
		WHERE f.device_id = $1 AND f.rule_id = $2 AND f.status = 'open'
		ORDER BY array_position($3::text[], f.level), f.id`, d.ID, rule.ID, hostrules.LevelOrder)
	if err != nil {
		return err
	}
	var f sighting
	var fresh []sighting
	var highest, severity string
	if _, err := pgx.ForEachRow(rows, []any{&f.id, &f.level, &f.itemKey, &f.incidentID, &f.attrs, &f.active, &f.resolvedAt}, func() error {
		s := m.opts.Config.Incident.Severity(f.level)
		last, occurrence := lastOccurred(f.attrs)
		if occurrence && now.Sub(last) > occurrenceQuiet {
			return nil
		}
		if s != "" {
			if highest == "" {
				highest, severity = f.level, s
			}
			if f.incidentID == nil || (occurrence && !f.active && f.resolvedAt != nil && last.After(*f.resolvedAt)) {
				f.itemKey = strings.ToValidUTF8(f.itemKey[:min(len(f.itemKey), 120)], "")
				fresh = append(fresh, f)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	quiet := !m.opts.Config.Notify
	if len(fresh) > 0 {
		deviceID := strconv.FormatInt(d.ID, 10)
		groupKey := "hostsec:" + deviceID + ":" + rule.ID
		ids := make([]int64, 0, len(fresh))
		var description strings.Builder
		for _, f := range fresh {
			ids = append(ids, f.id)
			fmt.Fprintf(&description, "[%s] %s：%s\n", f.level, rule.Title, f.itemKey)
		}
		fmt.Fprintf(&description, "修复建议：%s\n", rule.Fix)
		description.WriteString("在「主机安全」里查看证据与基线，或用 get_host_security 工具查询这台主机的全部隐患。")
		in := incidents.NewIncident{
			GroupKey:         groupKey,
			Title:            rule.ID + " (" + d.Name + ")",
			TitleTranslation: incidents.TitleTranslation{TitleKey: "hostSecurity.title", TitleParams: map[string]string{"check": rule.ID, "host": d.Name}},
			Description:      description.String(),
			Severity:         severity,
			Quiet:            quiet,
			Alert:            true,
			AlertName:        rule.ID,
			Labels: map[string]string{
				"source": "host_security", "host": d.Name, "device_id": deviceID,
				"host_security_rule": rule.ID, "host_security_category": rule.Category, "host_security_level": highest,
			},
			TimelineCode:   TimelineHostSecurityFound,
			TimelineParams: map[string]any{"rule": rule.Title, "count": len(fresh), "item": fresh[0].itemKey},
		}
		// Join the incident this host and rule have going, whichever key it was opened under.
		if err := tx.QueryRow(ctx, `SELECT i.group_key FROM host_security_findings f JOIN incidents i ON i.id = f.incident_id
			WHERE f.device_id = $1 AND f.rule_id = $2 AND i.status IN ('firing', 'acknowledged')
			ORDER BY i.id DESC LIMIT 1`, d.ID, rule.ID).Scan(&in.GroupKey); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		recurrenceKey := groupKey + ":" + strconv.FormatInt(fresh[0].id, 10)
		for {
			inc, err := m.incs.Open(ctx, tx, in)
			if err != nil {
				return err
			}
			if inc.Status == incidents.StatusFiring || inc.Status == incidents.StatusAcknowledged {
				_, err = tx.Exec(ctx, `UPDATE host_security_findings SET incident_id = $2 WHERE id = ANY($1::bigint[])`, ids, inc.ID)
				return err
			}
			// Open can return a resolved incident. Reopening the same finding again also needs a new key.
			if in.GroupKey == groupKey {
				in.GroupKey = recurrenceKey
			} else {
				in.GroupKey = recurrenceKey + ":" + strconv.FormatInt(inc.ID, 10)
			}
		}
	}
	if highest != "" {
		return nil
	}
	rows, err = tx.Query(ctx, `SELECT DISTINCT i.id FROM host_security_findings f JOIN incidents i ON i.id = f.incident_id
		WHERE f.device_id = $1 AND f.rule_id = $2 AND i.status IN ('firing', 'acknowledged') ORDER BY i.id`, d.ID, rule.ID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := m.incs.ResolveSystem(ctx, tx, id, TimelineHostSecurityResolved, nil, quiet); err != nil {
			return err
		}
	}
	return nil
}
