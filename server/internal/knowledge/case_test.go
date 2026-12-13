package knowledge

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/auth"
)

func TestLateCaseSaveKeepsNewerBodyAndChunks(t *testing.T) {
	e := newTestEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	user := auth.User{Username: "operator"}
	old := CaseInput{IncidentID: 9, Version: 7, Title: "Incident", Markdown: "# Incident\n\nThe old root cause.\n"}
	newer := CaseInput{IncidentID: 9, Version: 8, Title: "Incident", Markdown: "# Incident\n\nThe corrected root cause.\n"}

	// Pause the old request during preparation, before it opens its write transaction.
	preparing := make(chan struct{})
	resume := make(chan struct{})
	var first atomic.Bool
	e.module.now = func() time.Time {
		if first.CompareAndSwap(false, true) {
			close(preparing)
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
		return time.Now()
	}
	late := make(chan error, 1)
	go func() {
		_, err := e.module.SaveCase(ctx, user, old)
		late <- err
	}()
	select {
	case <-preparing:
	case err := <-late:
		t.Fatalf("old save finished before the newer one began: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	saved, err := e.module.SaveCase(ctx, user, newer)
	if err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-late; !errors.Is(err, ErrCaseVersionConflict) {
		t.Fatalf("old save = %v, want %v", err, ErrCaseVersionConflict)
	}

	var version int64
	var body, chunks string
	if err := e.pool.QueryRow(ctx, `SELECT case_version, body, (SELECT string_agg(content, ' ' ORDER BY ordinal)
		FROM knowledge_chunks WHERE document_id = d.id) FROM knowledge_documents d WHERE id = $1`, saved.ID).
		Scan(&version, &body, &chunks); err != nil {
		t.Fatal(err)
	}
	if version != newer.Version || body != newer.Markdown || !strings.Contains(chunks, "The corrected root cause.") || strings.Contains(chunks, "The old root cause.") {
		t.Fatalf("after old save: version %d, body %q, chunks %q", version, body, chunks)
	}
}

func TestSaveCaseIsFoundByServiceAndReplacedOnResave(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := auth.User{Username: "operator"}
	input := CaseInput{IncidentID: 9, Version: 3, Title: "支付接口 5xx 升高 · 2026-11-15",
		Markdown: "# 支付接口 5xx 升高\n\n## 根因\n\npayment-api 的连接池配置错误。\n"}

	saved, err := e.module.SaveCase(ctx, user, input)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Type != "case" || saved.Source != "事件复盘" || saved.Path != "cases/incident-9.md" || saved.IncidentID == nil || *saved.IncidentID != 9 {
		t.Fatalf("saved = %+v", saved)
	}

	found, _ := e.search(q("payment-api") + "&type=case")
	if len(found.Items) != 1 || found.Items[0].Document.ID != saved.ID || found.Items[0].Document.IncidentID == nil {
		t.Fatalf("search by service: %+v", found.Items)
	}

	input.Markdown = "# 支付接口 5xx 升高\n\n## 根因\n\npayment-api 的连接池配置错误，已修正。\n"
	again, err := e.module.SaveCase(ctx, user, input)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != saved.ID {
		t.Fatalf("saving again made document %d, want to replace %d", again.ID, saved.ID)
	}
	var cases int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_documents WHERE doc_type = 'case'`).Scan(&cases); err != nil || cases != 1 {
		t.Fatalf("case documents = %d, err %v", cases, err)
	}
	if doc, ok, err := e.module.CaseOf(ctx, 9, 0); err != nil || !ok || doc.ID != saved.ID || doc.CaseVersion == nil || *doc.CaseVersion != 3 {
		t.Fatalf("CaseOf = %+v %v %v", doc, ok, err)
	}
	if _, ok, _ := e.module.CaseOf(ctx, 10, 0); ok {
		t.Fatal("CaseOf found a case for an incident without one")
	}
	// An upload cannot take the path of a case, or it would replace one and cut it from its incident.
	for _, reserved := range []string{"Cases/incident-9.md", "cases/investigation-123.md", "cases/Investigation-rejected-4.md"} {
		if _, _, code := documentPath(reserved); code != "knowledge.reserved_path" {
			t.Fatalf("uploading to %s: code %q", reserved, code)
		}
	}
}
