package alertrules

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// db is what both the pool and a transaction offer.
type db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const columns = `id, name, expr, for_duration, severity, labels, summary, description, enabled, created_at, created_by, updated_at, updated_by`

var errNotFound = refuse(http.StatusNotFound, "not_found", "规则不存在或已被删除", nil)

func scan(row pgx.Row) (Stored, error) {
	var r Stored
	err := row.Scan(&r.ID, &r.Name, &r.Expr, &r.For, &r.Severity, &r.Labels, &r.Summary, &r.Description, &r.Enabled,
		&r.CreatedAt, &r.CreatedBy, &r.UpdatedAt, &r.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{}, errNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Stored{}, refuse(http.StatusConflict, "name_taken", "已有同名的规则", nil)
	}
	if err != nil {
		return Stored{}, fmt.Errorf("scan alert rule: %w", err)
	}
	if r.Labels == nil {
		r.Labels = map[string]string{}
	}
	return r, nil
}

func listRules(ctx context.Context, q db, enabledOnly bool) ([]Stored, error) {
	rows, err := q.Query(ctx, `SELECT `+columns+` FROM alert_rules WHERE enabled OR NOT $1 ORDER BY name`, enabledOnly)
	if err != nil {
		return nil, fmt.Errorf("list alert rules: %w", err)
	}
	defer rows.Close()
	out := []Stored{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func getRule(ctx context.Context, q db, id int64) (Stored, error) {
	return scan(q.QueryRow(ctx, `SELECT `+columns+` FROM alert_rules WHERE id = $1`, id))
}

func countRules(ctx context.Context, q db) (int, error) {
	var count int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM alert_rules`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count alert rules: %w", err)
	}
	return count, nil
}

func insertRule(ctx context.Context, q db, r Stored, actor string) (Stored, error) {
	return scan(q.QueryRow(ctx, `INSERT INTO alert_rules (name, expr, for_duration, severity, labels, summary, description, enabled, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9) RETURNING `+columns,
		r.Name, r.Expr, r.For, r.Severity, r.Labels, r.Summary, r.Description, r.Enabled, actor))
}

func updateRule(ctx context.Context, q db, id int64, r Stored, actor string) (Stored, error) {
	return scan(q.QueryRow(ctx, `UPDATE alert_rules SET name = $2, expr = $3, for_duration = $4, severity = $5, labels = $6,
		summary = $7, description = $8, enabled = $9, updated_at = now(), updated_by = $10 WHERE id = $1 RETURNING `+columns,
		id, r.Name, r.Expr, r.For, r.Severity, r.Labels, r.Summary, r.Description, r.Enabled, actor))
}

func deleteRule(ctx context.Context, q db, id int64) (Stored, error) {
	return scan(q.QueryRow(ctx, `DELETE FROM alert_rules WHERE id = $1 RETURNING `+columns, id))
}
