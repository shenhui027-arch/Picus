package kube

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
)

var (
	errNotFound  = errors.New("kube: no such cluster")
	errNameTaken = errors.New("kube: a cluster with this name exists")
)

// row is a row of kube_clusters.
type row struct {
	ID           int64
	Name         string
	Mode         string // "direct", "edge"
	APIURL       string
	DeviceID     *int64
	AuthType     string
	Credentials  []byte // sealed; nil for an edge cluster
	HasCA        bool
	TLSVerify    bool
	Status       string
	StatusParams map[string]any
	Version      string
	CheckedAt    *time.Time
	UpdatedAt    time.Time
	UpdatedBy    string
}

type store struct{ pool *pgxpool.Pool }

const rowColumns = `id, name, mode, api_url, device_id, auth_type, credentials, has_ca, tls_verify,
	status, status_params, version, checked_at, updated_at, updated_by`

func scanRow(s pgx.Row) (row, error) {
	var r row
	err := s.Scan(&r.ID, &r.Name, &r.Mode, &r.APIURL, &r.DeviceID, &r.AuthType, &r.Credentials, &r.HasCA, &r.TLSVerify,
		&r.Status, &r.StatusParams, &r.Version, &r.CheckedAt, &r.UpdatedAt, &r.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound
	}
	return r, err
}

func nameTaken(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// auditDetail is what the audit log keeps of a cluster: never its credentials.
func auditDetail(r row) map[string]any {
	return map[string]any{"mode": r.Mode, "api_url": r.APIURL, "device_id": r.DeviceID, "auth_type": r.AuthType}
}

// list returns every cluster, by name.
func (s *store) list(ctx context.Context) ([]row, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+rowColumns+` FROM kube_clusters ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list kube clusters: %w", err)
	}
	defer rows.Close()
	out := []row{}
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kube cluster: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// get returns one cluster or errNotFound.
func (s *store) get(ctx context.Context, id int64) (row, error) {
	r, err := scanRow(s.pool.QueryRow(ctx, `SELECT `+rowColumns+` FROM kube_clusters WHERE id = $1`, id))
	if err != nil && !errors.Is(err, errNotFound) {
		return r, fmt.Errorf("get kube cluster: %w", err)
	}
	return r, err
}

// create inserts r (ID, timestamps and status ignored) and audits "kube.cluster.create" in the same
// transaction, with auth.AuditDetailIn(ctx, tx, actor.Username, action, r.Name, detail): detail
// carries mode, api_url, device_id and auth_type, never credentials. A taken name is errNameTaken.
func (s *store) create(ctx context.Context, actor auth.User, r row) (row, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return row{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	saved, err := scanRow(tx.QueryRow(ctx,
		`INSERT INTO kube_clusters (name, mode, api_url, device_id, auth_type, credentials, has_ca, tls_verify, updated_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 RETURNING `+rowColumns,
		r.Name, r.Mode, r.APIURL, r.DeviceID, r.AuthType, r.Credentials, r.HasCA, r.TLSVerify, actor.Username))
	if nameTaken(err) {
		return row{}, errNameTaken
	}
	if err != nil {
		return row{}, fmt.Errorf("insert kube cluster: %w", err)
	}
	if err := auth.AuditDetailIn(ctx, tx, actor.Username, "kube.cluster.create", saved.Name, auditDetail(saved)); err != nil {
		return row{}, fmt.Errorf("audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return row{}, fmt.Errorf("commit: %w", err)
	}
	return saved, nil
}

// update replaces name, mode, api_url, device_id, auth_type, credentials, has_ca and tls_verify of
// r.ID, clears the last test (status, status_params, version, checked_at), sets updated_at / _by,
// and audits "kube.cluster.update" in the same transaction. errNotFound, errNameTaken.
func (s *store) update(ctx context.Context, actor auth.User, r row) (row, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return row{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	saved, err := scanRow(tx.QueryRow(ctx,
		`UPDATE kube_clusters SET name = $2, mode = $3, api_url = $4, device_id = $5, auth_type = $6, credentials = $7,
		        has_ca = $8, tls_verify = $9, status = '', status_params = '{}', version = '', checked_at = NULL,
		        updated_at = now(), updated_by = $10
		 WHERE id = $1
		 RETURNING `+rowColumns,
		r.ID, r.Name, r.Mode, r.APIURL, r.DeviceID, r.AuthType, r.Credentials, r.HasCA, r.TLSVerify, actor.Username))
	if nameTaken(err) {
		return row{}, errNameTaken
	}
	if errors.Is(err, errNotFound) {
		return row{}, errNotFound
	}
	if err != nil {
		return row{}, fmt.Errorf("update kube cluster: %w", err)
	}
	if err := auth.AuditDetailIn(ctx, tx, actor.Username, "kube.cluster.update", saved.Name, auditDetail(saved)); err != nil {
		return row{}, fmt.Errorf("audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return row{}, fmt.Errorf("commit: %w", err)
	}
	return saved, nil
}

// remove deletes the cluster and audits "kube.cluster.delete" (target: its name) in the same
// transaction. errNotFound.
func (s *store) remove(ctx context.Context, actor auth.User, id int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var name string
	err = tx.QueryRow(ctx, `DELETE FROM kube_clusters WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return fmt.Errorf("delete kube cluster: %w", err)
	}
	if err := auth.AuditDetailIn(ctx, tx, actor.Username, "kube.cluster.delete", name, nil); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// recordTest stores the outcome of a connection test: status "ok" or the reason's code, its
// params, the version, checked_at now. It does not touch updated_at (the client cache keys on it)
// and is not audited: it changes no configuration.
func (s *store) recordTest(ctx context.Context, id int64, result TestResult) error {
	status, params := "ok", map[string]any{}
	if !result.OK {
		status = "failed"
		if result.Reason != nil {
			status = result.Reason.Code
			if result.Reason.Params != nil {
				params = result.Reason.Params
			}
		}
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE kube_clusters SET status = $2, status_params = $3, version = $4, checked_at = now() WHERE id = $1`,
		id, status, params, result.Version)
	if err != nil {
		return fmt.Errorf("record kube cluster test: %w", err)
	}
	return nil
}
