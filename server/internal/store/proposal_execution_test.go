package store_test

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestProposalExecutionUpgrade(t *testing.T) {
	ctx := t.Context()
	provider, db := migrationProvider(t)
	if _, err := provider.UpTo(ctx, 20261225130000); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO config_proposals
		(domain,entry_key,title,payload,validation,backtest,status,source,proposed_by)
		SELECT 'alert_rule',s,s,'{}','{"valid":true}','{"summary":"untrusted"}',s,'mcp','legacy'
		FROM unnest(ARRAY['pending','approved','applied','rejected']) AS s`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261226100000); err != nil {
		t.Fatal(err)
	}
	var preserved int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM config_proposals
		WHERE status=entry_key AND base_version IS NULL AND execution_id IS NULL
		  AND execution_started_at IS NULL AND validation='{}' AND backtest='{}'
		  AND submitter_evidence #>> '{validation,valid}'='true'
		  AND submitter_evidence #>> '{backtest,summary}'='untrusted'`).Scan(&preserved)
	if err != nil || preserved != 4 {
		t.Fatalf("preserved legacy proposals=%d err=%v", preserved, err)
	}
	if _, err := provider.Down(ctx); err == nil || !strings.Contains(err.Error(), "outstanding configuration proposals") {
		t.Fatalf("unsafe downgrade not blocked: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE config_proposals SET status = 'rejected' WHERE status='pending';
		UPDATE config_proposals SET status = 'uncertain' WHERE status='approved'`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Down(ctx); err == nil || !strings.Contains(err.Error(), "outstanding configuration proposals") {
		t.Fatalf("unresolved execution was lost: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE config_proposals SET status = 'applied' WHERE status='uncertain'`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM config_proposals
		WHERE validation='{"valid":true}' AND backtest='{"summary":"untrusted"}'`).Scan(&preserved); err != nil || preserved != 4 {
		t.Fatalf("legacy proposals after downgrade=%d err=%v", preserved, err)
	}
}

func TestProposalRollbackWaitsForSubmission(t *testing.T) {
	provider, db := migrationProvider(t)
	const version = 20261226100000
	if _, err := provider.UpTo(t.Context(), version); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO config_proposals (domain, title, payload, proposed_by)
		VALUES ('alert_rule', 'concurrent', '{}', 'operator')`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := provider.Down(ctx)
		done <- err
	}()
	for {
		var blocked bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_locks
			WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("downgrade returned before submission committed: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "outstanding configuration proposals") {
		t.Fatalf("downgrade missed concurrent submission: %v", err)
	}
	if got, err := provider.GetDBVersion(ctx); err != nil || got != version {
		t.Fatalf("version after refusal: %d, %v", got, err)
	}
}
