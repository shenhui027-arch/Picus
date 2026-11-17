package knowledge

import (
	"context"
	"testing"

	"picus/internal/auth"
)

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
	if doc, ok, err := e.module.CaseOf(ctx, 9); err != nil || !ok || doc.ID != saved.ID || doc.CaseVersion == nil || *doc.CaseVersion != 3 {
		t.Fatalf("CaseOf = %+v %v %v", doc, ok, err)
	}
	if _, ok, _ := e.module.CaseOf(ctx, 10); ok {
		t.Fatal("CaseOf found a case for an incident without one")
	}
	// An upload cannot take the path of a case, or it would replace one and cut it from its incident.
	for _, reserved := range []string{"Cases/incident-9.md", "cases/investigation-123.md", "cases/Investigation-rejected-4.md"} {
		if _, _, code := documentPath(reserved); code != "knowledge.reserved_path" {
			t.Fatalf("uploading to %s: code %q", reserved, code)
		}
	}
}
