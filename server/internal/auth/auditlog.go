package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AuditEntry is one row of the audit log.
type AuditEntry struct {
	ID     int64           `json:"id"`
	At     time.Time       `json:"at"`
	Actor  string          `json:"actor"`
	Action string          `json:"action"`
	Target string          `json:"target"`
	Source string          `json:"source"`
	Detail json.RawMessage `json:"detail"`
}

// AuditFilter narrows the log. Actor and Action match as prefixes; a zero From or To is unbounded.
type AuditFilter struct {
	Actor, Action string
	Actions       []string // Exact matches keep callers' allowlists separate from prefix searches.
	TargetPrefix  string   // Keeps the entries whose target starts with it.
	From, To      time.Time
	Limit, Offset int
	NoTotal       bool // Skip the count when callers only need the entries.
}

// AuditBucketSpec defines one half-open [Start, End) time bucket computed in Go.
type AuditBucketSpec struct {
	Start time.Time
	End   time.Time
}

// AuditHeatSlot defines one explicit [Start, End) hour slot mapped onto (DOW, Hour).
type AuditHeatSlot struct {
	DOW   int32
	Hour  int32
	Start time.Time
	End   time.Time
}

type AuditCount struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type AuditBucketAgg struct {
	Index  int
	Module string
	Count  int
}

type AuditHeatCell struct {
	DOW   int `json:"dow"`
	Hour  int `json:"hour"`
	Count int `json:"count"`
}

type AuditActorModuleCell struct {
	Actor  string `json:"actor"`
	Module string `json:"module"`
	Count  int    `json:"count"`
}

// AuditSummaryFilter drives direct SQL aggregation over a half-open [From, To) window.
type AuditSummaryFilter struct {
	Actor   string
	Action  string
	From    time.Time
	To      time.Time
	TopN    int
	Buckets []AuditBucketSpec
	Heat    []AuditHeatSlot
}

type AuditSummaryData struct {
	Total       int
	Buckets     []AuditBucketAgg
	Modules     []AuditCount
	Actors      []AuditCount
	Actions     []AuditCount
	Sources     []AuditCount
	Heatmap     []AuditHeatCell
	ActorModule []AuditActorModuleCell
}

// likeEscaper makes a literal safe inside a LIKE pattern, so a prefix of "a_b" does not match "axb".
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

const auditModuleExpr = `CASE WHEN action = '' OR left(action, 1) = '.' THEN 'other' ELSE split_part(action, '.', 1) END`

func buildAuditWhere(f AuditFilter, exclusiveTo bool) (string, []any) {
	var (
		where []string
		args  []any
	)
	add := func(clause string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(clause, len(args)))
	}
	if f.Actor != "" {
		add(`actor LIKE $%d`, likeEscaper.Replace(f.Actor)+"%")
	}
	if f.Action != "" {
		add(`action LIKE $%d`, likeEscaper.Replace(f.Action)+"%")
	}
	if len(f.Actions) > 0 {
		add(`action = ANY($%d)`, f.Actions)
	}
	if f.TargetPrefix != "" {
		add(`target LIKE $%d`, likeEscaper.Replace(f.TargetPrefix)+"%")
	}
	if !f.From.IsZero() {
		add(`at >= $%d`, f.From)
	}
	if !f.To.IsZero() {
		if exclusiveTo {
			add(`at < $%d`, f.To)
		} else {
			add(`at <= $%d`, f.To)
		}
	}
	if len(where) == 0 {
		return "", args
	}
	return ` WHERE ` + strings.Join(where, ` AND `), args
}

// AuditLog returns one page of entries, newest first, and a total of zero when NoTotal is set.
func (s *Service) AuditLog(ctx context.Context, f AuditFilter) ([]AuditEntry, int, error) {
	filter, args := buildAuditWhere(f, false)
	var total int
	if !f.NoTotal {
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log`+filter, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count audit log: %w", err)
		}
	}
	args = append(args, f.Limit, f.Offset)
	rows, err := s.pool.Query(ctx,
		`SELECT id, at, actor, action, target, source, detail FROM audit_log`+filter+
			fmt.Sprintf(` ORDER BY at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit log: %w", err)
	}
	defer rows.Close()
	items := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.At, &e.Actor, &e.Action, &e.Target, &e.Source, &e.Detail); err != nil {
			return nil, 0, err
		}
		items = append(items, e)
	}
	return items, total, rows.Err()
}

// AuditSummary aggregates audit_log directly in Postgres using explicit timestamptz boundaries.
func (s *Service) AuditSummary(ctx context.Context, f AuditSummaryFilter) (AuditSummaryData, error) {
	topN := f.TopN
	if topN <= 0 {
		topN = 8
	}
	baseFilter, baseArgs := buildAuditWhere(AuditFilter{
		Actor:  f.Actor,
		Action: f.Action,
		From:   f.From,
		To:     f.To,
	}, true)
	out := AuditSummaryData{
		Buckets:     []AuditBucketAgg{},
		Modules:     []AuditCount{},
		Actors:      []AuditCount{},
		Actions:     []AuditCount{},
		Sources:     []AuditCount{},
		Heatmap:     []AuditHeatCell{},
		ActorModule: []AuditActorModuleCell{},
	}

	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*)::int FROM audit_log`+baseFilter, baseArgs...).Scan(&out.Total); err != nil {
			return fmt.Errorf("count audit summary total: %w", err)
		}

		if len(f.Buckets) > 0 {
			bIdx := make([]int32, len(f.Buckets))
			bStart := make([]time.Time, len(f.Buckets))
			bEnd := make([]time.Time, len(f.Buckets))
			for i, b := range f.Buckets {
				bIdx[i], bStart[i], bEnd[i] = int32(i), b.Start, b.End
			}
			bArgs := append(append([]any{}, baseArgs...), bIdx, bStart, bEnd)
			n := len(baseArgs)
			rows, err := tx.Query(ctx, fmt.Sprintf(`
				WITH filtered AS (SELECT at, %s AS mod FROM audit_log%s),
				buckets(i, s, e) AS (SELECT * FROM unnest($%d::int[], $%d::timestamptz[], $%d::timestamptz[]))
				SELECT b.i, f.mod, count(*)::int
				FROM filtered f
				JOIN buckets b ON f.at >= b.s AND f.at < b.e
				GROUP BY b.i, f.mod
				ORDER BY b.i ASC, count(*) DESC, f.mod ASC`, auditModuleExpr, baseFilter, n+1, n+2, n+3), bArgs...)
			if err != nil {
				return fmt.Errorf("query audit bucket summary: %w", err)
			}
			defer rows.Close()
			for rows.Next() {
				var row AuditBucketAgg
				if err := rows.Scan(&row.Index, &row.Module, &row.Count); err != nil {
					return fmt.Errorf("scan audit bucket summary: %w", err)
				}
				out.Buckets = append(out.Buckets, row)
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}

		queryCounts := func(expr, extraWhere string, limit int) ([]AuditCount, error) {
			filter := baseFilter
			if extraWhere != "" {
				if filter == "" {
					filter = ` WHERE ` + extraWhere
				} else {
					filter += ` AND ` + extraWhere
				}
			}
			args := append([]any{}, baseArgs...)
			limitSQL := ""
			if limit > 0 {
				args = append(args, limit)
				limitSQL = fmt.Sprintf(` LIMIT $%d`, len(args))
			}
			rows, err := tx.Query(ctx, fmt.Sprintf(`
				SELECT %s AS k, count(*)::int AS c
				FROM audit_log%s
				GROUP BY k
				ORDER BY c DESC, k ASC%s`, expr, filter, limitSQL), args...)
			if err != nil {
				return nil, err
			}
			items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[AuditCount])
			if err != nil {
				return nil, err
			}
			if items == nil {
				return []AuditCount{}, nil
			}
			return items, nil
		}

		var err error
		if out.Modules, err = queryCounts(auditModuleExpr, "", 0); err != nil {
			return fmt.Errorf("query audit modules: %w", err)
		}
		if out.Actors, err = queryCounts("actor", "actor <> ''", topN); err != nil {
			return fmt.Errorf("query audit actors: %w", err)
		}
		if out.Actions, err = queryCounts("action", "action <> ''", topN); err != nil {
			return fmt.Errorf("query audit actions: %w", err)
		}
		if out.Sources, err = queryCounts("source", "source <> ''", topN); err != nil {
			return fmt.Errorf("query audit sources: %w", err)
		}

		if len(f.Heat) > 0 {
			dows := make([]int32, len(f.Heat))
			hours := make([]int32, len(f.Heat))
			hStart := make([]time.Time, len(f.Heat))
			hEnd := make([]time.Time, len(f.Heat))
			for i, h := range f.Heat {
				dows[i], hours[i], hStart[i], hEnd[i] = h.DOW, h.Hour, h.Start, h.End
			}
			hArgs := append(append([]any{}, baseArgs...), dows, hours, hStart, hEnd)
			n := len(baseArgs)
			rows, err := tx.Query(ctx, fmt.Sprintf(`
				WITH filtered AS (SELECT at FROM audit_log%s),
				slots(dow, hour, s, e) AS (SELECT * FROM unnest($%d::int[], $%d::int[], $%d::timestamptz[], $%d::timestamptz[]))
				SELECT sl.dow, sl.hour, count(*)::int
				FROM filtered f
				JOIN slots sl ON f.at >= sl.s AND f.at < sl.e
				GROUP BY sl.dow, sl.hour
				ORDER BY sl.dow ASC, sl.hour ASC`, baseFilter, n+1, n+2, n+3, n+4), hArgs...)
			if err != nil {
				return fmt.Errorf("query audit heatmap: %w", err)
			}
			out.Heatmap, err = pgx.CollectRows(rows, pgx.RowToStructByPos[AuditHeatCell])
			if err != nil {
				return fmt.Errorf("scan audit heatmap: %w", err)
			}
			if out.Heatmap == nil {
				out.Heatmap = []AuditHeatCell{}
			}
		}

		if len(out.Actors) > 0 {
			actorKeys := make([]string, len(out.Actors))
			for i, a := range out.Actors {
				actorKeys[i] = a.Key
			}
			amArgs := append(append([]any{}, baseArgs...), actorKeys)
			amFilter := baseFilter
			if amFilter == "" {
				amFilter = fmt.Sprintf(` WHERE actor = ANY($%d::text[])`, len(amArgs))
			} else {
				amFilter += fmt.Sprintf(` AND actor = ANY($%d::text[])`, len(amArgs))
			}
			rows, err := tx.Query(ctx, fmt.Sprintf(`
				SELECT actor, %s AS mod, count(*)::int AS c
				FROM audit_log%s
				GROUP BY actor, mod
				ORDER BY actor ASC, c DESC, mod ASC`, auditModuleExpr, amFilter), amArgs...)
			if err != nil {
				return fmt.Errorf("query audit actor-module matrix: %w", err)
			}
			out.ActorModule, err = pgx.CollectRows(rows, pgx.RowToStructByPos[AuditActorModuleCell])
			if err != nil {
				return fmt.Errorf("scan audit actor-module matrix: %w", err)
			}
			if out.ActorModule == nil {
				out.ActorModule = []AuditActorModuleCell{}
			}
		}
		return nil
	})
	return out, err
}
