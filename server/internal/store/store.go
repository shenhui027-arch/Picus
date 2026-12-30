// Package store owns the PostgreSQL connection pool and the schema migrations.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const (
	// minPoolMaxConns leaves generous headroom above jobs.maxWorkers (10) and concurrent
	// background loops so workers cannot starve HTTP requests.
	minPoolMaxConns        int32 = 32
	defaultMaxConnLifetime       = 30 * time.Minute
	defaultMaxConnIdleTime       = 5 * time.Minute
	defaultHealthCheck           = time.Minute
)

//go:embed migrations/*.sql
var migrations embed.FS

// Lineage identifies the baseline and must match the value in install.sh.
const Lineage = "picus-v0.1.0"

// ErrForeignLineage indicates that the database has migrations from another lineage.
var ErrForeignLineage = errors.New("foreign database lineage")

// Open waits for the database, applies pending migrations and returns the pool.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := parsePoolConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database config: %w", err)
	}
	if err := migrate(ctx, cfg.ConnConfig); err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open database pool: %w", err)
	}
	return pool, nil
}

// DatabaseReadiness checks the live pool in one read-only statement. Open allows
// out-of-order migrations, so a high max(version_id) cannot rule out a gap.
func DatabaseReadiness(pool *pgxpool.Pool) func(context.Context) error {
	files, err := migrations.ReadDir("migrations")
	versions := make([]int64, 0, len(files))
	for _, file := range files {
		prefix, _, _ := strings.Cut(file.Name(), "_")
		var version int64
		version, err = strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			break
		}
		versions = append(versions, version)
	}
	// PostgreSQL represents a bigint advisory key as two halves, with objsubid=1.
	lockID := int64(lock.DefaultLockID)
	return func(ctx context.Context) error {
		if err != nil || len(versions) == 0 {
			return errors.New("cannot determine required database migrations")
		}
		var ready bool
		if err := pool.QueryRow(ctx, `SELECT
			NOT pg_is_in_recovery() AND NOT current_setting('transaction_read_only')::boolean
			AND EXISTS (SELECT 1 FROM public.schema_lineage WHERE lineage = $1)
			AND NOT EXISTS (SELECT 1 FROM public.jobs WHERE `+RestoreMarker+`)
			AND NOT EXISTS (SELECT unnest($2::bigint[]) EXCEPT
				SELECT version_id FROM public.goose_db_version WHERE is_applied)
			AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_locks
				WHERE locktype = 'advisory' AND granted AND objsubid = 1
				AND classid = $3 AND objid = $4
				AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database()))`,
			Lineage, versions, uint32(lockID>>32), uint32(lockID)).Scan(&ready); err != nil {
			return err
		}
		if !ready {
			return errors.New("database not ready")
		}
		return nil
	}
}

func parsePoolConfig(databaseURL string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	if !hasPoolParam(databaseURL, "pool_max_conns") && cfg.MaxConns < minPoolMaxConns {
		cfg.MaxConns = minPoolMaxConns
	}
	if !hasPoolParam(databaseURL, "pool_max_conn_lifetime") {
		cfg.MaxConnLifetime = defaultMaxConnLifetime
	}
	if !hasPoolParam(databaseURL, "pool_max_conn_idle_time") {
		cfg.MaxConnIdleTime = defaultMaxConnIdleTime
	}
	if !hasPoolParam(databaseURL, "pool_health_check_period") {
		cfg.HealthCheckPeriod = defaultHealthCheck
	}
	return cfg, nil
}

func hasPoolParam(databaseURL, key string) bool {
	if u, err := url.Parse(databaseURL); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		return u.Query().Has(key)
	}
	for field := range strings.FieldsSeq(databaseURL) {
		if k, _, ok := strings.Cut(field, "="); ok && k == key {
			return true
		}
	}
	return false
}

// The database container may still be starting when the server does.
func waitForDatabase(ctx context.Context, connect func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		err := connect(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("database not reachable: %w", errors.Join(ctx.Err(), err))
		case <-time.After(time.Second):
		}
	}
}

func migrate(ctx context.Context, cfg *pgx.ConnConfig) error {
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	if err := waitForDatabase(ctx, db.PingContext); err != nil {
		return err
	}

	var hasVersionTable bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('public.goose_db_version') IS NOT NULL`).Scan(&hasVersionTable); err != nil {
		return fmt.Errorf("check migration table: %w", err)
	}
	if hasVersionTable {
		var hasMigrations, hasLineageTable bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM public.goose_db_version WHERE version_id > 0
		), to_regclass('public.schema_lineage') IS NOT NULL`).Scan(&hasMigrations, &hasLineageTable); err != nil {
			return fmt.Errorf("check migration history: %w", err)
		}
		if hasMigrations {
			var validLineage bool
			if hasLineageTable {
				if err := db.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT 1 FROM public.schema_lineage WHERE lineage = $1
				)`, Lineage).Scan(&validLineage); err != nil {
					return fmt.Errorf("check database lineage: %w", err)
				}
			}
			if !validLineage {
				return fmt.Errorf("这个数据库不是 Picus v0.1.0 基线建立的（旧开发版本留下的库），不会自动迁移或清理。请为 Picus 换一个空数据库，或者备份后删除这个库再启动：%w", ErrForeignLineage)
			}
			// A restored backup may still be needed by a previous binary. Do not
			// run DDL on a held database, even if ordinary startup is retried.
			var held bool
			if err := db.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM public.jobs WHERE `+RestoreMarker+` AND args <> '{}'::jsonb)`).Scan(&held); err != nil {
				return fmt.Errorf("check database restore hold: %w", err)
			}
			if held {
				return ErrRestoreHeld
			}
		}
	}

	// goose expects the migration files at the root of the file system it is given.
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	// Concurrent starts must re-read the applied versions on the same locked
	// connection that runs the DDL. A second instance may have finished while we waited.
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("configure migration lock: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, files,
		goose.WithSessionLocker(locker), goose.WithAllowOutofOrder(true))
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// UniqueViolation returns taken when err is PostgreSQL's unique_violation (23505), and err itself otherwise.
func UniqueViolation(err, taken error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return taken
	}
	return err
}
