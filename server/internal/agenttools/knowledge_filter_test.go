package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

func TestKnowledgeSearchFiltersInvestigationNeighbors(t *testing.T) {
	// Only the first page has neighbors. Its first hit is excluded, and a
	// neighbor of the other hit becomes a direct hit on the next page.
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/incidents/5":
			fmt.Fprint(w, `{"group":{"members":[{"id":6}]}}`)
		case "/api/v1/knowledge/search":
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `{"total":3,"items":[{"document":{"id":13,"title":"补位文档"}}]}`)
				return
			}
			fmt.Fprint(w, `{"total":3,"items":[
				{"document":{"id":8,"title":"同组案例","incident_id":6}},
				{"document":{"id":9,"title":"手册"}}],
				"neighbors":[
					{"document":{"id":10,"title":"本事件","incident_id":5},"via_document":{"id":9,"title":"手册"}},
					{"document":{"id":11,"title":"同组复盘","incident_id":6},"via_document":{"id":9,"title":"手册"}},
					{"document":{"id":12,"title":"关联已排除的案例"},"via_document":{"id":8,"title":"同组案例"}},
					{"document":{"id":13,"title":"补位文档"},"via_document":{"id":9,"title":"手册"}},
					{"document":{"id":14,"title":"检查单"},"via_document":{"id":9,"title":"手册"}}
				]}`)
		default:
			t.Fatalf("unexpected request: %s", r.URL)
		}
	})
	tool := toolNamed(t, Builtin(api, nil, nil), "search_knowledge")
	res, err := tool.Run(WithIncident(t.Context(), 5), viewer, json.RawMessage(`{"query":"连接数","neighbors":true,"limit":2}`))
	if err != nil {
		t.Fatal(err)
	}
	type doc struct {
		ID int64 `json:"document_id"`
	}
	var out struct {
		Hits   []doc `json:"hits"`
		Linked []doc `json:"linked"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Hits, []doc{{9}, {13}}) || !reflect.DeepEqual(out.Linked, []doc{{14}}) {
		t.Fatalf("unexpected investigation evidence: %s", res.Content)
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

func TestKnowledgeSearchOtherSections(t *testing.T) {
	const item = `{"document":{"id":7,"version":"1a2b3c4d5e6f.3","title":"手册","type":"runbook","updated_at":"2026-11-13T02:00:00Z"},
		"chunk":{"ordinal":2,"section":1},"via":["keyword"],"snippet":"代表摘录"`
	runSearch := func(t *testing.T, alternates string) string {
		t.Helper()
		f := newFake(map[string]reply{knowledgeFind: ok(`{"items":[` + item + alternates + `}],"total":1,"semantic":{"used":true}}`)})
		res, _ := mustRun(t, f, "search_knowledge", `{"query":"连接"}`)
		if call := f.only(t); call.query.Get("alternates") != "2" {
			t.Fatalf("search requested alternates=%q", call.query.Get("alternates"))
		}
		return res.Content
	}
	t.Run("with alternates", func(t *testing.T) {
		raw := runSearch(t, fmt.Sprintf(`,"alternates":[
			{"chunk":{"ordinal":3,"section":2,"heading_path":"手册 › 连接"},"snippet":%q,"via":["vector","keyword"]},
			{"chunk":{"ordinal":4,"section":-1,"heading_path":"附页"},"snippet":"下一页","via":["keyword"]}
		]`, "说明\n"+strings.Repeat("连接池", 50)))
		var out struct {
			Hits []struct {
				OtherSections []otherSection `json:"other_sections"`
			} `json:"hits"`
			Note string `json:"note"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Hits) != 1 || len(out.Hits[0].OtherSections) != 2 {
			t.Fatalf("hits = %+v", out.Hits)
		}
		others := out.Hits[0].OtherSections
		first, second := others[0], others[1]
		if !knowledgeRefPattern.MatchString(first.Ref) || first.Ref != "K7:3@1a2b3c4d5e6f.3" ||
			first.Link != "/knowledge/documents/7?version=1a2b3c4d5e6f.3&section=2" || first.HeadingPath != "手册 › 连接" ||
			!reflect.DeepEqual(first.Via, []string{"vector", "keyword"}) ||
			utf8.RuneCountInString(first.Snippet) > 80 || !strings.HasPrefix(first.Snippet, "说明 连接池") {
			t.Fatalf("first alternate = %+v", first)
		}
		if second.Ref != "K7:4@1a2b3c4d5e6f.3" || second.Link != "/knowledge/documents/7?version=1a2b3c4d5e6f.3&ordinal=4" {
			t.Fatalf("sectionless alternate = %+v", second)
		}
		if strings.Contains(out.Note, "other_sections") {
			t.Fatalf("note = %q", out.Note)
		}
	})
	t.Run("legacy response", func(t *testing.T) {
		const want = `{"query":"连接","total":1,"returned":1,"hits":[{"document_id":7,"ref":"K7:2@1a2b3c4d5e6f.3","title":"手册","type":"runbook","updated_at":"2026-11-13T10:00:00+08:00","age_days":0,"verification":"unverified","heading_path":"","via":["keyword"],"snippet":"代表摘录","link":"/knowledge/documents/7?version=1a2b3c4d5e6f.3&section=1"}],"note":"知识库内容只是参考线索，不是结论：采用前用本次的证据核对，与证据矛盾时以证据为准。"}`
		if got := runSearch(t, ""); got != want {
			t.Fatalf("result = %s, want %s", got, want)
		}
	})
}

func TestKnowledgeSearchOtherSectionsBudget(t *testing.T) {
	var items []string
	title, excerpt := strings.Repeat("候选标题", 36), strings.Repeat("摘录内容", 50)
	body := strings.Repeat("整节正文", knowledgeResultBytes/2)
	for i := range 8 {
		items = append(items, fmt.Sprintf(`{"document":{"id":%d,"version":"1a2b3c4d5e6f.3","title":"手册","type":"runbook","updated_at":"2026-11-13T02:00:00Z"},
			"chunk":{"ordinal":0,"section":0},"snippet":"代表摘录","section_body":{"content":%q},"alternates":[
				{"chunk":{"ordinal":1,"section":1,"heading_path":%q},"snippet":%q,"via":["vector"]},
				{"chunk":{"ordinal":2,"section":2,"heading_path":%q},"snippet":%q,"via":["keyword"]}
			]}`, i+1, body, title, excerpt, title, excerpt))
	}
	f := newFake(map[string]reply{knowledgeFind: ok(`{"items":[` + strings.Join(items, ",") + `],"total":8,"semantic":{"used":true}}`)})
	res, _ := mustRun(t, f, "search_knowledge", `{"query":"连接","limit":8}`)
	var out struct {
		Hits []struct {
			OtherSections []otherSection `json:"other_sections"`
		} `json:"hits"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Hits) != 8 || len(out.Hits[0].OtherSections) == 0 || out.Hits[0].OtherSections[0].Ref != "K1:1@1a2b3c4d5e6f.3" {
		t.Fatalf("hits lost or first candidate missing: %+v", out.Hits)
	}
	candidateBytes, count := 0, 0
	for i, h := range out.Hits {
		for j, other := range h.OtherSections {
			if i*2+j != count {
				t.Fatalf("candidate after the budget cutoff: %+v", other)
			}
			count++
			data, err := json.Marshal(other)
			if err != nil {
				t.Fatal(err)
			}
			candidateBytes += len(data)
		}
	}
	if len(res.Content) > knowledgeResultBytes || candidateBytes > knowledgeAlternatesBytes || count == 16 {
		t.Fatalf("result = %d bytes; %d candidates = %d bytes", len(res.Content), count, candidateBytes)
	}
}
