package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Use the two-key namespace, separate from the migration and business locks.
const (
	siteClass = 0x50696375 // Picu
	siteKey   = 0x73000001 // s, site 1
)

var ErrSiteInUse = errors.New("已有 Picus 实例占用此数据库，请先停止原实例")

// HoldSite reserves one dedicated session before startup writes or migrations.
// The holder must call release after draining, even when ctx has already been
// cancelled. onLoss must stop the process: detached workers can outlive ctx.
func HoldSite(ctx context.Context, databaseURL string, onLoss func(error)) (release func(), err error) {
	cfg, err := parsePoolConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database config: %w", err)
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = "picus-site"
	var conn *pgx.Conn
	if err := waitForDatabase(ctx, func(ctx context.Context) error {
		var err error
		conn, err = pgx.ConnectConfig(ctx, cfg.ConnConfig)
		return err
	}); err != nil {
		return nil, err
	}
	closeConn := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}
	var held bool
	acquire, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = conn.QueryRow(acquire, "SELECT pg_try_advisory_lock($1, $2)", int32(siteClass), int32(siteKey)).Scan(&held)
	cancel()
	if err != nil || !held {
		closeConn()
		if err != nil {
			return nil, fmt.Errorf("获取平台单活锁: %w", err)
		}
		return nil, ErrSiteInUse
	}

	// Normal SIGTERM drains HTTP, Edge and jobs while still owning the database.
	watch, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer closeConn()
		if err := watchSite(watch, conn); err != nil && watch.Err() == nil {
			onLoss(err)
		}
	}()
	return func() { stop(); <-done }, nil
}

func watchSite(ctx context.Context, conn *pgx.Conn) error {
	for ctx.Err() == nil {
		// Read the socket between probes so a backend exit wakes us immediately.
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := conn.WaitForNotification(wait)
		expired := errors.Is(wait.Err(), context.DeadlineExceeded)
		cancel()
		if ctx.Err() != nil {
			break
		}
		if err != nil && !expired {
			return fmt.Errorf("单活会话已断开: %w", err)
		}
		// Never reacquire. A transaction-pooling proxy or a session reset could
		// leave the socket live but strip the lock.
		check, cancel := context.WithTimeout(ctx, 2*time.Second)
		var held bool
		err = conn.QueryRow(check, `SELECT EXISTS (
			SELECT 1 FROM pg_catalog.pg_locks WHERE locktype = 'advisory' AND granted
			AND pid = pg_backend_pid() AND classid = $1 AND objid = $2 AND objsubid = 2
		)`, uint32(siteClass), uint32(siteKey)).Scan(&held)
		cancel()
		if err != nil {
			return fmt.Errorf("无法确认平台单活锁: %w", err)
		}
		if !held {
			return errors.New("平台单活锁已丢失")
		}
	}
	return nil
}
