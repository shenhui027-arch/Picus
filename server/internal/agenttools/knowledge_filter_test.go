package agenttools

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Linked documents come only when asked for, without snippets, and the note says they are not ranked.
func TestKnowledgeSearchLinkedDocuments(t *testing.T) {
	f := newFake(map[string]reply{
		knowledgeFind: ok(`{"items":[{"document":{"id":7,"version":"1a2b3c4d5e6f.3","title":"MySQL","type":"runbook","path":"runbooks/mysql.md","updated_at":"2026-11-13T02:00:00Z"},
			"chunk":{"ordinal":0,"section":1},"snippet":"连接数打满"}],"total":1,"semantic":{"used":true},
			"neighbors":[{"document":{"id":12,"title":"检查单","type":"sop","path":"sop/db-change.md"},"via_document":{"id":7,"title":"MySQL","path":"runbooks/mysql.md"},"direction":"out"}]}`),
	})
	tool := toolNamed(t, Builtin(f.handler(), nil, func() time.Time { return testNow }), "search_knowledge")
	run := func(args string) (map[string]json.RawMessage, string) {
		t.Helper()
		f.mu.Lock()
		f.calls = nil
		f.mu.Unlock()
		res, err := tool.Run(context.Background(), viewer, json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]json.RawMessage
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, call := range f.calls {
			if call.path == "/api/v1/knowledge/search" {
				return out, call.query.Get("neighbors")
			}
		}
		t.Fatal("no search")
		return nil, ""
	}

	out, asked := run(`{"query":"连接数打满","neighbors":true}`)
	var linked []map[string]any
	if err := json.Unmarshal(out["linked"], &linked); err != nil || asked != "true" {
		t.Fatalf("linked = %s, neighbors = %q (%v)", out["linked"], asked, err)
	}
	want := []map[string]any{{"document_id": float64(12), "title": "检查单", "path": "sop/db-change.md", "type": "sop",
		"link": "/knowledge/documents/12", "via_title": "MySQL", "direction": "out"}}
	if !reflect.DeepEqual(linked, want) {
		t.Fatalf("linked = %v", linked)
	}
	var note string
	_ = json.Unmarshal(out["note"], &note)
	if !strings.Contains(note, "linked 是命中文档链接到的或链接到它们的文档，没有按相关性排序") {
		t.Fatalf("note: %s", note)
	}

	if out, asked := run(`{"query":"连接数打满"}`); out["linked"] != nil || asked != "" {
		t.Fatalf("linked without being asked: %s, neighbors = %q", out["linked"], asked)
	}
}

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
