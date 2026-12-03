package edge

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestActionLedgerSweep(t *testing.T) {
	const finished = "op-00000000000000000000000000000001"
	const unfinished = "op-00000000000000000000000000000002"
	const recent = "op-00000000000000000000000000000003"
	now := time.Now().UTC()
	dir := filepath.Join(t.TempDir(), "action-ledger")
	ledger := &ActionLedger{Dir: dir, now: func() time.Time { return now }}
	for _, id := range []string{finished, unfinished} {
		if got, err := ledger.Begin(id, "fingerprint"); err != nil || got != nil {
			t.Fatalf("begin %s = %+v, %v", id, got, err)
		}
	}
	receipt := edgeproto.ActionResult{Output: "recorded"}
	if err := ledger.Finish(finished, receipt); err != nil {
		t.Fatal(err)
	}
	ledger = &ActionLedger{Dir: dir, now: func() time.Time { return now }}
	if got, err := ledger.Begin(finished, "fingerprint"); err != nil || got == nil || got.Result == nil || *got.Result != receipt {
		t.Fatalf("reopen = %+v, %v", got, err)
	}
	if _, err := ledger.Begin(finished, "other"); !errors.Is(err, ErrOpConflict) {
		t.Fatalf("conflicting begin = %v", err)
	}
	now = now.Add(LedgerRetention + time.Second)
	if _, err := ledger.Begin(recent, "fingerprint"); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, found, err := ledger.Get(finished); err != nil || found {
		t.Fatalf("expired receipt found = %t, %v", found, err)
	}
	if _, found, err := ledger.Get(unfinished); err != nil || found {
		t.Fatalf("expired unfinished record found = %t, %v", found, err)
	}
	if got, found, err := ledger.Get(recent); err != nil || !found || got.Result != nil {
		t.Fatalf("recent unfinished record = %+v, %t, %v", got, found, err)
	}
}
