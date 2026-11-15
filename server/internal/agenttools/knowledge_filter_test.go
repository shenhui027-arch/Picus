package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A search filtered by service or environment that finds nothing is run once more without the
// filter, and the note says so: an empty answer under a filter must not read as "the knowledge
// base has nothing on this".
func TestKnowledgeSearchDropsAFilterThatFindsNothing(t *testing.T) {
	f := newFake(map[string]reply{
		"GET /api/v1/knowledge/repos": ok(`{"items":[]}`),
		knowledgeFind:                 ok(`{"items":[],"total":0,"semantic":{"used":true}}`),
	})
	res, err := toolNamed(t, Builtin(f.handler(), nil, nil), "search_knowledge").
		Run(context.Background(), viewer, json.RawMessage(`{"query":"连接数打满","service":"Orders","environment":"生产"}`))
	if err != nil {
		t.Fatal(err)
	}
	var searches []seenCall
	f.mu.Lock()
	for _, call := range f.calls {
		if call.path == "/api/v1/knowledge/search" {
			searches = append(searches, call)
		}
	}
	f.mu.Unlock()
	if len(searches) != 2 || searches[0].query.Get("service") != "Orders" || searches[0].query.Get("environment") != "生产" ||
		searches[1].query.Has("service") || searches[1].query.Has("environment") || searches[1].query.Get("q") != "连接数打满" {
		t.Fatalf("searches: %+v", searches)
	}
	var out struct {
		Note string `json:"note"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Note, "service=Orders") || !strings.Contains(out.Note, "environment=生产") || !strings.Contains(out.Note, "去掉过滤再查也没有") {
		t.Fatalf("note: %s", out.Note)
	}

	// Without a filter an empty answer is asked for once.
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
	if _, err := toolNamed(t, Builtin(f.handler(), nil, nil), "search_knowledge").Run(context.Background(), viewer, json.RawMessage(`{"query":"连接数打满"}`)); err != nil {
		t.Fatal(err)
	}
	n := 0
	f.mu.Lock()
	for _, call := range f.calls {
		if call.path == "/api/v1/knowledge/search" {
			n++
		}
	}
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d searches without a filter", n)
	}
}

// A hit says when its document was last checked, apart from when it was last edited: a recently
// edited document whose check is old must not read as trustworthy.
func TestKnowledgeSearchCarriesVerification(t *testing.T) {
	doc := func(id int, extra string) string {
		return fmt.Sprintf(`{"document":{"id":%d,"title":"t","type":"runbook","updated_at":"2026-11-01T00:00:00Z"%s},"chunk":{"ordinal":0,"section":0},"via":["keyword"],"snippet":"s"}`, id, extra)
	}
	f := newFake(map[string]reply{
		"GET /api/v1/knowledge/repos": ok(`{"items":[]}`),
		knowledgeFind: ok(`{"items":[` + strings.Join([]string{
			doc(1, `,"verified_at":"2026-10-20"`),
			doc(2, `,"verified_at":"2025-01-02","needs_verification":true`),
			doc(3, ""),
			doc(4, `,"incident_id":9`),
		}, ",") + `],"total":4,"semantic":{"used":true}}`),
	})
	res, err := toolNamed(t, Builtin(f.handler(), nil, nil), "search_knowledge").Run(context.Background(), viewer, json.RawMessage(`{"query":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Note string `json:"note"`
		Hits []struct {
			VerifiedAt   string `json:"verified_at"`
			Verification string `json:"verification"`
		} `json:"hits"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, h := range out.Hits {
		got += h.VerifiedAt + "/" + h.Verification + " "
	}
	if got != "2026-10-20/ 2025-01-02/expired /unverified / " || !strings.Contains(out.Note, "expired") {
		t.Fatalf("verification: %q, note %q", got, out.Note)
	}
}
