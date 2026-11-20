package catalogedit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/jackc/pgx/v5"
)

type dbReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type versionInfo struct {
	Version   int        `json:"version"`
	UpdatedAt *time.Time `json:"updated_at"`
	UpdatedBy *string    `json:"updated_by"`
}

type versionRow struct {
	ID         int64     `json:"id"`
	Category   string    `json:"category"`
	Key        string    `json:"entry_key"`
	Version    int       `json:"version"`
	Op         string    `json:"op"`
	Source     string    `json:"source"`
	Layer      string    `json:"layer"`
	File       string    `json:"file"`
	Before     *string   `json:"before_yaml"`
	After      *string   `json:"after_yaml"`
	Actor      *string   `json:"actor"`
	Note       string    `json:"note"`
	RollbackOf *int64    `json:"rollback_of"`
	CreatedAt  time.Time `json:"created_at"`
}

const versionCols = "id, category, entry_key, version, op, source, layer, file, before_yaml, after_yaml, actor, note, rollback_of, created_at"

func scanVersion(row pgx.Row) (versionRow, error) {
	var v versionRow
	err := row.Scan(&v.ID, &v.Category, &v.Key, &v.Version, &v.Op, &v.Source, &v.Layer, &v.File, &v.Before, &v.After, &v.Actor, &v.Note, &v.RollbackOf, &v.CreatedAt)
	return v, err
}

func getVersion(ctx context.Context, db dbReader, id int64) (versionRow, error) {
	return scanVersion(db.QueryRow(ctx, "SELECT "+versionCols+" FROM catalog_versions WHERE id=$1", id))
}

func entryVersion(ctx context.Context, db dbReader, dir, key string) (versionInfo, error) {
	var v versionInfo
	err := db.QueryRow(ctx, `SELECT version, created_at, actor FROM catalog_versions
		WHERE category=$1 AND entry_key=$2 ORDER BY version DESC LIMIT 1`, dir, key).Scan(&v.Version, &v.UpdatedAt, &v.UpdatedBy)
	if err == pgx.ErrNoRows {
		err = nil
	}
	return v, err
}

func latestVersions(ctx context.Context, db dbReader, dir string) (map[string]versionInfo, error) {
	rows, err := db.Query(ctx, `SELECT DISTINCT ON (entry_key) entry_key, version, created_at, actor
		FROM catalog_versions WHERE category=$1 ORDER BY entry_key, version DESC`, dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latest := make(map[string]versionInfo)
	for rows.Next() {
		var key string
		var info versionInfo
		if err := rows.Scan(&key, &info.Version, &info.UpdatedAt, &info.UpdatedBy); err != nil {
			return nil, err
		}
		latest[key] = info
	}
	return latest, rows.Err()
}

func recordVersion(ctx context.Context, tx pgx.Tx, v versionRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO catalog_versions
		(category, entry_key, version, op, source, layer, file, before_yaml, after_yaml, actor, note, rollback_of)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		v.Category, v.Key, v.Version, v.Op, v.Source, v.Layer, v.File, v.Before, v.After, v.Actor, v.Note, v.RollbackOf)
	return err
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func recordFile(ctx context.Context, tx pgx.Tx, dir, path string, data []byte) error {
	if data == nil {
		_, err := tx.Exec(ctx, "DELETE FROM catalog_files WHERE category=$1 AND path=$2", dir, path)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO catalog_files (category,path,sha256,content) VALUES ($1,$2,$3,$4)
		ON CONFLICT (category,path) DO UPDATE SET sha256=EXCLUDED.sha256, content=EXCLUDED.content, seen_at=now()`,
		dir, path, sha(data), string(data))
	return err
}

func nullableYAML(data []byte) *string {
	if data == nil {
		return nil
	}
	value := string(data)
	return &value
}

func yamlBytes(value *string) []byte {
	if value == nil {
		return nil
	}
	return []byte(*value)
}

func (s *Service) begin(ctx context.Context, dir string) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('catalog:'||$1, 0))", dir); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	return tx, nil
}
