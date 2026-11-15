package agenttools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A code tool whose hits come from a source cut short by its index limits says so, with the folders
// left out; a search that found nothing names every such source.
func TestCodeToolsSayWhatWasNotIndexed(t *testing.T) {
	f := newFake(map[string]reply{
		"GET /api/v1/knowledge/repos": ok(`{"items":[{"id":1,"name":"core","status":"partial","unindexed":["fe","docs"]},{"id":2,"name":"web","status":"ok"}]}`),
		symbolDefs:                    ok(`{"items":[{"name":"Start","kind":"func","document_id":7,"repo":"core","path":"be/a.go","commit":"abc","start_line":3,"end_line":5}],"total":1}`),
		knowledgeFind:                 ok(`{"items":[],"total":0,"semantic":{"used":true}}`),
	})
	tools := Builtin(f.handler(), nil, nil)
	for name, args := range map[string]string{"find_definition": `{"name":"Start"}`, "search_knowledge": `{"query":"NullPointerException"}`} {
		res, err := toolNamed(t, tools, name).Run(context.Background(), viewer, json.RawMessage(args))
		if err != nil {
			t.Fatal(name, err)
		}
		var out struct {
			Partial []partialRepo `json:"partial_repos"`
			Note    string        `json:"note"`
		}
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Partial) != 1 || out.Partial[0].Repo != "core" || strings.Join(out.Partial[0].Unindexed, ",") != "fe,docs" || !strings.Contains(out.Note, "只索引了一部分") {
			t.Fatalf("%s: %s", name, res.Content)
		}
	}
}
