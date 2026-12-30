package catalogedit

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/catalog"
	"picus/internal/redact"
)

func TestProposalBaseVersionAndReceipt(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, catalogTestDB(t), "proposal")
	info, err := EntryVersion(ctx, f.pool, f.d.Dir, "cpu")
	if err != nil || info.Version != 0 {
		t.Fatalf("absent baseline = %d, err=%v", info.Version, err)
	}
	base := info.Version
	older := Edit{Key: "cpu", Value: json.RawMessage(`{"id":"cpu","threshold":3}`), BaseVersion: &base,
		ProposalExecutionID: "ab331436-4d75-4ce7-92c7-9aed946392d1"}
	newer := Edit{Key: "cpu", Value: json.RawMessage(`{"id":"cpu","threshold":7}`), BaseVersion: &base,
		ProposalExecutionID: "0464d054-09a8-410e-9fe7-eb5cab519047"}
	writes, initialPublishes := 0, f.publishes
	f.beforeWriteUI = func(string) error { writes++; return nil }
	got, err := f.Apply(ctx, f.d.Dir, []Edit{newer}, "admin", "newer")
	if err != nil || len(got) != 1 || got[0].Version != 1 {
		t.Fatalf("first approval = %+v, err=%v", got, err)
	}
	var receipt, audit string
	err = f.pool.QueryRow(ctx, `SELECT v.proposal_execution_id::text, a.detail->>'execution_id'
		FROM catalog_versions v JOIN audit_log a ON a.target=$1 AND a.action='catalog.create'
		WHERE v.category=$2 AND v.entry_key='cpu'`, target(f.d.Dir, "cpu"), f.d.Dir).Scan(&receipt, &audit)
	if err != nil || receipt != newer.ProposalExecutionID || audit != receipt {
		t.Fatalf("receipt=%q audit=%q err=%v", receipt, audit, err)
	}
	_, err = f.Apply(ctx, f.d.Dir, []Edit{older}, "admin", "older")
	var conflict *catalog.PublishError
	if !errors.As(err, &conflict) || conflict.Code != "catalog.conflict" || conflict.Params["latest"] != 1 ||
		!slices.Contains(conflict.Params["changed_fields"].([]string), "threshold") {
		t.Fatalf("missing version/field conflict: %+v", conflict)
	}
	if writes != 1 || f.publishes != initialPublishes+1 || f.value("cpu") != 7 || len(f.history(t, "cpu")) != 1 {
		t.Fatalf("stale proposal wrote live state: writes=%d publishes=%d value=%d", writes, f.publishes, f.value("cpu"))
	}
	// A site edit not yet recorded by Scan must still block publication.
	info, err = EntryVersion(ctx, f.pool, f.d.Dir, "cpu")
	if err != nil || info.Version != 1 {
		t.Fatalf("recorded baseline = %d, err=%v", info.Version, err)
	}
	base = info.Version
	f.write(t, uiPath("cpu"), "id: cpu\nthreshold: 6\n")
	if _, err := f.Apply(ctx, f.d.Dir, []Edit{older}, "admin", "stale again"); !errors.As(err, &conflict) ||
		conflict.Params["latest"] != 2 || conflict.Params["reload_required"] != true || writes != 1 {
		t.Fatalf("site edit was not protected: writes=%d err=%v", writes, err)
	}
}

func TestProposalConfirmOnlyObservesRecordedRedactor(t *testing.T) {
	ctx := t.Context()
	d, ok := catalog.Lookup("redaction")
	if !ok || d.Publish != nil {
		t.Fatal("missing local redaction domain")
	}
	prev, snapshot := redact.Default(), catalog.ActiveSnapshot(d.Dir)
	t.Cleanup(func() {
		unlock := catalog.Lock(d.Dir)
		defer unlock()
		redact.SetDefault(prev)
		catalog.Activated(d.Dir, snapshot, nil)
	})
	f := &fixture{Service: New(catalogTestDB(t), t.TempDir(), slog.Default()), d: d}
	const id = "5448c3f0-452b-4e7a-aa03-72dcb7b7eb15"
	const key = "recovered-mask"
	base := 0
	edit := Edit{Key: key, BaseVersion: &base, ProposalExecutionID: id,
		Value: json.RawMessage(`{"name":"recovered-mask","pattern":"maskthis[0-9]+"}`)}
	if _, err := f.Apply(ctx, d.Dir, []Edit{edit}, "reviewer", ""); err != nil {
		t.Fatal(err)
	}
	// The ledger and file survived, but a same-name rule from the previous
	// activation is still live. Checking the receipt cannot activate anything.
	stale, err := redact.New(redact.Config{Builtin: true, Names: []string{key}, Patterns: []string{"previous[0-9]+"}})
	if err != nil {
		t.Fatal(err)
	}
	redact.SetDefault(stale)
	if found, err := f.ConfirmEntry(ctx, id, d.Dir, key, 1, "reviewer"); err == nil || found || redact.Default() != stale {
		t.Fatalf("unconfirmed snapshot changed the live redactor: found=%v err=%v", found, err)
	}
	// A normal site load is still allowed to activate the recorded snapshot.
	if _, err := catalog.Reload(f.root, d.Dir); err != nil {
		t.Fatal(err)
	}
	activated := redact.Default()
	if found, err := f.ConfirmEntry(ctx, id, d.Dir, key, 1, "reviewer"); err != nil || !found || redact.Default() != activated {
		t.Fatalf("confirm local activation: found=%v err=%v", found, err)
	}
	if _, n := redact.String("maskthis123"); n != 1 {
		t.Fatal("recorded redactor was not activated")
	}
	f.write(t, uiPath(key), "name: recovered-mask\npattern: other[0-9]+\n")
	if found, err := f.ConfirmEntry(ctx, id, d.Dir, key, 1, "reviewer"); err == nil || found || redact.Default() != activated {
		t.Fatalf("stale receipt activated unrecorded changes: found=%v err=%v", found, err)
	}
}

func TestProposalWriterHoldsLocksThroughPublishWithoutPoolDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := catalogTestDB(t).Config()
	cfg.MaxConns, cfg.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	f := newFixture(t, pool, "proposal-lock")
	profile := newFixture(t, pool, "proposal-dependency")
	profile.root = f.root
	profile.write(t, "site.yaml", "id: latency\nthreshold: 3\n")
	dep := &EntryDependency{Dir: profile.d.Dir, Key: "latency", SHA256: sha(effectiveYAML(f.root, profile.d, "latency")),
		CandidateYAML: "id: cpu\nthreshold: 2\n"}
	publishes := 0
	f.d.Publish = func(ctx context.Context) error {
		publishes++
		for _, dir := range []string{f.d.Dir, profile.d.Dir} {
			var obtained bool
			if err := pool.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended('catalog:'||$1,0))", dir).Scan(&obtained); err != nil {
				return err
			}
			if obtained {
				return errors.New("another database session acquired the write lock during publication")
			}
		}
		return nil
	}
	base := 0
	request := editRequest{key: "cpu", op: "put", baseVersion: &base, payload: yamlInput("id: cpu\nthreshold: 2\n").payload,
		dependency: dep, proposalExecutionID: "fd0adf78-e805-4d39-a18f-20ead5c9d978"}
	if _, err := f.commitBatch(ctx, f.d, []editRequest{request}, "admin", "", nil); err != nil || publishes != 1 {
		t.Fatalf("write with nested pool access: publishes=%d err=%v", publishes, err)
	}
	base++
	profile.write(t, "site.yaml", "id: latency\nthreshold: 7\n")
	request.proposalExecutionID = "e91788ac-0109-439b-b5af-3d4037cfe99c"
	_, err = f.commitBatch(ctx, f.d, []editRequest{request}, "admin", "", nil)
	var refused *apiError
	if !errors.As(err, &refused) || refused.code != "catalog.dependency_changed" || publishes != 1 || len(f.history(t, "cpu")) != 1 {
		t.Fatalf("changed dependency published: publishes=%d err=%v", publishes, err)
	}
}
