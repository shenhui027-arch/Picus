package knowledge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestPickAlternates(t *testing.T) {
	chunk := func(ordinal, section int, text string) hitChunk {
		return hitChunk{id: int64(ordinal + 1), ordinal: ordinal, section: section, content: text}
	}
	v1, v2 := chunk(1, 1, "first vector"), chunk(2, 2, "second vector")
	k1, k2 := chunk(3, 3, "first keyword"), chunk(4, 4, "second keyword")
	outside := chunk(5, -1, "one page")
	otherPage := chunk(6, -1, "another page")
	vector, keyword, both := []string{"vector"}, []string{"keyword"}, []string{"vector", "keyword"}
	for _, tt := range []struct {
		name              string
		shown             ChunkRef
		vectors, keywords []hitChunk
		limit             int
		want              []alternateCandidate
	}{
		{"alternating with vector first", ChunkRef{}, []hitChunk{v1, v2}, []hitChunk{k1, k2}, 4,
			[]alternateCandidate{{v1, vector}, {k1, keyword}, {v2, vector}, {k2, keyword}}},
		{"shown and selected sections", ChunkRef{Section: 1}, []hitChunk{v1, v2}, []hitChunk{chunk(7, 2, "same section as v2"), k1}, 3,
			[]alternateCandidate{{v2, vector}, {k1, keyword}}},
		{"empty body", ChunkRef{}, []hitChunk{chunk(8, 1, " \n"), v1}, nil, 2, []alternateCandidate{{v1, vector}}},
		{"same chunk across routes", ChunkRef{}, []hitChunk{v1, v2}, []hitChunk{k1, v1, v2}, 3,
			[]alternateCandidate{{v1, both}, {k1, keyword}, {v2, both}}},
		{"sectionless chunks", ChunkRef{Section: -1, Ordinal: 5}, []hitChunk{outside, otherPage}, []hitChunk{outside, otherPage, k1}, 3,
			[]alternateCandidate{{otherPage, both}, {k1, keyword}}},
		{"limit", ChunkRef{}, []hitChunk{v1, v2}, []hitChunk{k1}, 1, []alternateCandidate{{v1, vector}}},
		{"zero limit", ChunkRef{}, []hitChunk{v1}, []hitChunk{k1}, 0, nil},
		{"no candidates", ChunkRef{}, nil, nil, 2, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickAlternates(tt.shown, tt.vectors, tt.keywords, tt.limit); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

type passageSearchResponse struct {
	SearchResult
	Semantic semanticInfo `json:"semantic"`
}

func (e *testEnv) searchPassages(params string) (passageSearchResponse, *httptest.ResponseRecorder) {
	e.t.Helper()
	rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+params, nil, "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("search %s: %d %s", params, rec.Code, rec.Body.String())
	}
	var out passageSearchResponse
	decode(e.t, rec, &out)
	return out, rec
}

func TestSearchAlternatesSyntheticManual(t *testing.T) {
	const path = "database-manual.md"
	const answerHeading = "连接上限怎么设"
	const answer = "max_connections 上调前，先给管理连接预留 10 个名额。"
	const vectorHeading = "高峰值班"
	files := []testFile{
		{path, "# 数据库参数手册\n\n## 字段清单\n\n" + strings.Repeat("max_connections / ", 16) +
			"用于工单分类。\n\n## " + answerHeading + "\n\n" + answer +
			"\n\n## " + vectorHeading + "\n\n数据库告警发生时，先确认主从复制是否正常。\n"},
		{"tls.md", "# 证书操作\n\n签发后检查证书链。\n"},
		{"queue.md", "# 队列巡检\n\n查看消费延迟。\n"},
	}
	check := func(t *testing.T, e *testEnv, params string, wantVector bool) {
		t.Helper()
		plain, rec := e.searchPassages(params)
		with, _ := e.searchPassages(params + "&alternates=2")
		if with.Semantic.Used != wantVector {
			t.Fatalf("semantic = %+v, want vector used %v", with.Semantic, wantVector)
		}
		var raw struct{ Items []map[string]json.RawMessage }
		decode(t, rec, &raw)
		for _, item := range raw.Items {
			if _, ok := item["alternates"]; ok {
				t.Fatalf("default search returned alternates: %s", item["alternates"])
			}
		}
		if len(plain.Items) != len(with.Items) {
			t.Fatalf("default search returned %d hits, with alternates returned %d", len(plain.Items), len(with.Items))
		}
		sawManual := false
		for i, item := range with.Items {
			before := plain.Items[i]
			if before.Document.ID != item.Document.ID || before.Chunk.Ordinal != item.Chunk.Ordinal || before.Snippet != item.Snippet {
				t.Fatalf("hit %d changed: before=%+v after=%+v", i, before, item)
			}
			if item.Document.Path != path {
				continue
			}
			sawManual = true
			if item.Chunk.HeadingPath != "字段清单" || len(item.Alternates) > 2 {
				t.Fatalf("representative or alternates: %+v", item)
			}
			sections := map[int]bool{item.Chunk.Section: true}
			sawAnswer, sawVector := false, false
			for _, a := range item.Alternates {
				if sections[a.Chunk.Section] {
					t.Fatalf("repeated section %+v", a)
				}
				sections[a.Chunk.Section] = true
				if !wantVector && !slices.Equal(a.Via, []string{"keyword"}) {
					t.Fatalf("keyword-only candidate via %v", a.Via)
				}
				if a.Chunk.HeadingPath == vectorHeading && slices.Equal(a.Via, []string{"vector"}) {
					sawVector = true
				}
				if a.Chunk.HeadingPath == answerHeading {
					sawAnswer = true
					sectionQuery := url.Values{"ordinal": {strconv.Itoa(a.Chunk.Ordinal)}, "max_bytes": {"4096"}, "version": {item.Document.Version}}
					rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/documents/"+itoa(item.Document.ID)+"/section?"+sectionQuery.Encode(), nil, "")
					if rec.Code != http.StatusOK {
						t.Fatalf("read alternate: %d %s", rec.Code, rec.Body.String())
					}
					var section documentSection
					decode(t, rec, &section)
					if !strings.Contains(section.Content, answer) {
						t.Fatalf("alternate section content = %q", section.Content)
					}
				}
			}
			if !sawAnswer || (wantVector && !sawVector) {
				t.Fatalf("answer section or vector-only section missing: %+v", item.Alternates)
			}
		}
		if !sawManual {
			t.Fatalf("manual missing: %+v", with.Items)
		}
	}

	params := q("max_connections")
	t.Run("keyword", func(t *testing.T) {
		e := newTestEnv(t)
		e.upload("operator", files, map[string]string{"type": "manual"})
		check(t, e, params, false)
		check(t, e, params+"&semantic=false", false)
		for _, value := range []string{"4", "x"} {
			rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+params+"&alternates="+value, nil, "")
			var body map[string]string
			decode(t, rec, &body)
			if rec.Code != http.StatusBadRequest || body["code"] != "knowledge.invalid_alternates" {
				t.Errorf("alternates=%s: %d %s", value, rec.Code, rec.Body.String())
			}
		}
	})
	t.Run("vector", func(t *testing.T) {
		e := newVectorEnv(t)
		e.upload("operator", files, map[string]string{"type": "manual"})
		e.indexAll()
		check(t, e.testEnv, params, true)
	})
}
