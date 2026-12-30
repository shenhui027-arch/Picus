package pages

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/redact"
)

const reportGapCountSQL = `jsonb_array_length(r.gaps) + jsonb_array_length(r.system_gaps)`

// ReadNativeSource projects registered fields from viewer-readable platform objects in the
// publication transaction. The snapshot will recheck the same source access on every read.
func ReadNativeSource(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, user auth.User, ref string) (Source, error) {
	kind, rawID, _ := strings.Cut(ref, ":")
	id, err := strconv.ParseInt(rawID, 10, 64)
	missing := Issue{At: "refs", Code: "ref_not_found", Hint: ref + "：请选择可访问的来源"}
	if err != nil || id <= 0 || !user.Can("viewer") {
		return Source{}, missing
	}
	var query string
	switch kind {
	case "incident":
		query = `SELECT i.title, jsonb_build_object(
			'started_at', i.started_at, 'finished_at', COALESCE(i.closed_at, i.resolved_at),
			'status', i.status, 'severity', i.severity, 'alert_count', i.alert_count,
			'object', COALESCE(NULLIF(i.object,''), i.service), 'service', i.service,
			'events', COALESCE((SELECT jsonb_agg(jsonb_build_object('at', t.at, 'kind', COALESCE(NULLIF(t.code, ''), t.kind), 'label', left(t.text, 160)) ORDER BY t.id)
				FROM (SELECT id, at, kind, code, text FROM incident_timeline WHERE incident_id = i.id ORDER BY id DESC LIMIT 120) t), '[]'::jsonb))
			FROM incidents i WHERE i.id = $1`
	case "report":
		query = `SELECT COALESCE(NULLIF(r.headline,''), i.title), jsonb_build_object(
			'started_at', r.started_at, 'finished_at', r.finished_at, 'status', r.status,
			'duration_ms', r.duration_ms, 'object', COALESCE(NULLIF(r.object,''), NULLIF(i.object,''), i.service),
			'agreement', NULLIF(r.rca_agreement,''), 'evidence_count', jsonb_array_length(r.evidence),
			'gap_count', ` + reportGapCountSQL + `,
			'check_count', jsonb_array_length(r.refutation_checks),
			'events', jsonb_build_array(jsonb_build_object('at', r.started_at, 'kind', 'investigation_started'),
				jsonb_build_object('at', r.finished_at, 'kind', 'investigation_finished')))
			FROM investigation_reports r JOIN incidents i ON r.incident_id = i.id
			WHERE r.id = $1 AND r.finished_at IS NOT NULL`
	case "inspection_run":
		// Hold the source until the referring page version is committed. Retention
		// skips locked runs and rechecks version references after taking its lock.
		query = `SELECT t.name, jsonb_build_object(
			'started_at', r.started_at, 'finished_at', r.finished_at, 'status', r.status, 'devices', r.device_total,
			'pass', r.pass_count, 'warn', r.warn_count, 'fail', r.fail_count, 'nodata', r.nodata_count,
			'covered_devices', c.covered, 'coverage', c.covered,
			'events', jsonb_build_array(jsonb_build_object('at', r.started_at, 'kind', 'inspection_started'),
				jsonb_build_object('at', r.finished_at, 'kind', 'inspection_finished')),
			'rows', COALESCE((SELECT jsonb_agg(to_jsonb(s) ORDER BY s.device_name, s.check_id, s.device_id)
				FROM (SELECT device_name, device_id, check_id, status FROM inspection_results WHERE run_id = r.id
					ORDER BY device_name, check_id, device_id LIMIT 121) s), '[]'::jsonb))
			FROM inspection_runs r JOIN inspection_tasks t ON t.id = r.task_id
			CROSS JOIN LATERAL (SELECT CASE WHEN r.device_completed IS NOT NULL THEN r.device_covered ELSE
				(SELECT count(DISTINCT device_id) FROM inspection_results WHERE run_id = r.id AND status <> 'nodata') END AS covered) c
			WHERE r.id = $1 AND r.status = 'done' FOR KEY SHARE OF r`
	default:
		return Source{}, missing
	}
	source := Source{Ref: ref, Kind: kind, SourceType: kind, SourceID: id, MinRole: "viewer", State: "unknown"}
	var data []byte
	err = q.QueryRow(ctx, query, id).Scan(&source.Summary, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return Source{}, missing
	}
	if err != nil {
		return Source{}, err
	}
	masked, _ := redact.String(string(data))
	source.Result = json.RawMessage(masked)
	source.Summary, _ = redact.String(source.Summary)
	return source, nil
}
