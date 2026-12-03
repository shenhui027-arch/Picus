// Package store owns the PostgreSQL connection pool and the schema migrations.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Lineage identifies the baseline and must match the value in install.sh.
const Lineage = "picus-v0.1.0"

// ErrForeignLineage indicates that the database has migrations from another lineage.
var ErrForeignLineage = errors.New("foreign database lineage")

// Open waits for the database, applies pending migrations and returns the pool.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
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

func migrate(ctx context.Context, cfg *pgx.ConnConfig) error {
	db := stdlib.OpenDB(*cfg)
	defer db.Close()

	// The database container may still be starting when the server does.
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := db.PingContext(ctx)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("database not reachable: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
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
		}
	}

	// goose expects the migration files at the root of the file system it is given.
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	// Modules are developed in parallel and name their migrations by timestamp, so one with an
	// older timestamp can be merged after a newer one has already been applied somewhere.
	provider, err := goose.NewProvider(goose.DialectPostgres, db, files, goose.WithAllowOutofOrder(true))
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
