package agenttools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const knowledgeReadRoute = "GET /api/v1/knowledge/documents/{id}/section"
const knowledgeReadRef = "K7:2@1a2b3c4d5e6f.3"

func readPage(document, fields string) string {
	return `{"document":{"id":7,"title":"连接池排查","type":"runbook","path":"运维/连接池.md","updated_at":"2026-11-13T02:00:00Z"` + document + `},"section":1,"heading":"排查步骤",` + fields + `}`
}

func TestReadKnowledgeReadsTheSectionRoute(t *testing.T) {
	text := "先核对指标。\n\n再核对日志。"
	f := newFake(map[string]reply{knowledgeReadRoute: ok(readPage(`,"verified_at":"2026-11-12"`, fmt.Sprintf(`"content":%q,"section_runes":14,"truncated":false`, text)))})
	res, out := mustRun(t, f, "read_knowledge", `{"ref":"`+knowledgeReadRef+`"}`)
	if out["content"] != text || out["heading"] != "排查步骤" || out["link"] != "/knowledge/documents/7?version=1a2b3c4d5e6f.3&section=1" ||
		out["document_id"] != float64(7) || out["ref"] != knowledgeReadRef || out["truncated"] != false || out["next_from"] != nil || out["next_offset"] != nil {
		t.Fatalf("out = %v", out)
	}
	if out["returned_runes"] != float64(utf8.RuneCountInString(text)) || out["verification"] != nil {
		t.Fatalf("counts and verification = %v", out)
	}
	call := f.only(t)
	if call.path != "/api/v1/knowledge/documents/7/section" || call.user != viewer || call.query.Get("ordinal") != "2" ||
		call.query.Get("version") != "1a2b3c4d5e6f.3" || call.query.Get("max_bytes") != strconv.Itoa(maxReadBytes) {
		t.Fatalf("call = %+v", call)
	}
	if title, heading, link, ok := KnowledgeSource(res.Content); !ok || title != "连接池排查" || heading != "排查步骤" || link != out["link"] {
		t.Fatalf("source = %q %q %q %v", title, heading, link, ok)
	}
}

func TestReadKnowledgeContinuesWithOffset(t *testing.T) {
	for _, offset := range []int{0, 9213} {
		body := readPage("", fmt.Sprintf(`"content":"本页","section_runes":10000,"truncated":true,"next_from":2,"next_offset":%d`, offset))
		f := newFake(map[string]reply{knowledgeReadRoute: ok(body)})
		_, out := mustRun(t, f, "read_knowledge", `{"ref":"`+knowledgeReadRef+`","from":2,"offset":9}`)
		call := f.only(t)
		if call.query.Get("from") != "2" || call.query.Get("offset") != "9" || out["next_from"] != float64(2) {
			t.Fatalf("call = %+v, out = %v", call, out)
		}
		position := "from=2"
		if offset > 0 {
			position += fmt.Sprintf(" offset=%d", offset)
			if out["next_offset"] != float64(offset) {
				t.Fatalf("offset = %v", out)
			}
		} else if out["next_offset"] != nil {
			t.Fatalf("zero offset should be omitted: %v", out)
		}
		note := out["note"].(string)
		if !strings.Contains(note, "要接着看，带上 "+position+" 再调一次。") || strings.Contains(note, "offset=0") || strings.Contains(note, "只给了开头") {
			t.Fatalf("note = %s", note)
		}
	}
}

func TestReadKnowledgeVerification(t *testing.T) {
	for _, c := range []struct {
		name, metadata, verified, state, note string
	}{
		{"unverified", "", "", "unverified", "这篇文档从未核实过。"},
		{"expired", `,"verified_at":"2026-01-01","needs_verification":true`, "2026-01-01", "expired", "这篇文档的核实已过期（上次核实 2026-01-01）。"},
		{"current", `,"verified_at":"2026-11-12"`, "2026-11-12", "", ""},
		{"repository", `,"repo_id":2,"source":"core","repo_path":"pool.go","repo_commit":"0123456789abcdef","verified_at":"2026-01-01","needs_verification":true`, "", "", ""},
		{"case", `,"type":"case","incident_id":41,"verified_at":"2026-01-01","needs_verification":true`, "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(map[string]reply{knowledgeReadRoute: ok(readPage(c.metadata, `"content":"原文","section_runes":2,"start_line":10,"end_line":20`))})
			_, out := mustRun(t, f, "read_knowledge", `{"ref":"`+knowledgeReadRef+`"}`)
			for key, want := range map[string]string{"verified_at": c.verified, "verification": c.state} {
				if want == "" && out[key] != nil || want != "" && out[key] != want {
					t.Fatalf("%s = %v, want %q", key, out[key], want)
				}
			}
			note := out["note"].(string)
			if c.note != "" && !strings.Contains(note, c.note) || c.note == "" && strings.Contains(note, "核实") {
				t.Fatalf("note = %q", note)
			}
			if c.name == "repository" && (out["link"] != "/knowledge/documents/7?version=1a2b3c4d5e6f.3&lines=10-20" || out["commit"] != "0123456789ab" || out["repo"] != "core" || out["path"] != "pool.go") {
				t.Fatalf("repository = %v", out)
			}
		})
	}
}

func TestReadKnowledgeWarnsAboutReviewAndAge(t *testing.T) {
	updated := testNow.Add(-400 * 24 * time.Hour).Format(time.RFC3339)
	body := readPage(fmt.Sprintf(`,"updated_at":%q,"needs_review":true`, updated), `"content":"先核对","section_runes":3`)
	_, out := mustRun(t, newFake(map[string]reply{knowledgeReadRoute: ok(body)}), "read_knowledge", `{"ref":"`+knowledgeReadRef+`"}`)
	note := out["note"].(string)
	if out["needs_review"] != true || !strings.Contains(note, "这篇文档被标为待复核。") || !strings.Contains(note, "这篇文档已 400 天没有更新，内容可能过时。") {
		t.Fatalf("out = %v", out)
	}
}

func TestReadKnowledgeErrors(t *testing.T) {
	// A repository file's version also names how repository files are cut.
	if !knowledgeRefPattern.MatchString("K7:2@1a2b3c4d5e6f.3.2") || !knowledgeRefPattern.MatchString(knowledgeReadRef) {
		t.Fatal("a current ref is refused")
	}
	for _, c := range []struct{ args, want string }{
		{`{"ref":"K7:2"}`, "这是旧格式的 ref（没有内容版本），不能再用：请重新 search_knowledge，用新结果里的 ref"},
		{`{"ref":"7:2@1a2b3c4d5e6f.3"}`, "ref 应为"},
		{`{"ref":"` + knowledgeReadRef + `","from":-1}`, "from 和 offset"},
		{`{"ref":"` + knowledgeReadRef + `","offset":-1}`, "from 和 offset"},
	} {
		f := newFake(nil)
		_, err := run(t, f, nil, "read_knowledge", c.args)
		wantUserError(t, err, c.want)
		if len(f.all()) != 0 {
			t.Fatal("invalid arguments reached the route")
		}
	}
	for _, c := range []struct {
		status     int
		code, want string
	}{
		{http.StatusConflict, "knowledge.document_changed", "这篇文档在检索之后更新过，ref 已失效，请重新 search_knowledge"},
		{http.StatusNotFound, "knowledge.document_not_found", "这篇文档不存在或已删除，请重新 search_knowledge"},
		{http.StatusNotFound, "knowledge.chunk_not_found", "这篇文档里没有 ref 指的那个片段（文档内容没有变，是 ref 写错了）：请原样使用 search_knowledge 结果里的 ref，不要自己改写片段号"},
		{http.StatusBadRequest, "knowledge.invalid_from", "位置无效"},
	} {
		body, _ := json.Marshal(map[string]string{"error": "位置无效", "code": c.code})
		_, err := run(t, newFake(map[string]reply{knowledgeReadRoute: {c.status, string(body)}}), nil, "read_knowledge", `{"ref":"`+knowledgeReadRef+`"}`)
		wantUserError(t, err, c.want)
	}
}

func TestSearchKnowledgeVerificationMatchesReads(t *testing.T) {
	for _, c := range []struct{ metadata, verified, state string }{
		{"", "", "unverified"},
		{`,"verified_at":"2026-01-01","needs_verification":true`, "2026-01-01", "expired"},
		{`,"verified_at":"2026-11-12"`, "2026-11-12", ""},
		{`,"type":"case","incident_id":41,"verified_at":"2026-01-01","needs_verification":true`, "", ""},
		{`,"repo_id":2,"source":"core","verified_at":"2026-01-01","needs_verification":true`, "", ""},
	} {
		body := `{"items":[{"document":{"id":7,"version":"1a2b3c4d5e6f.3","type":"runbook","title":"排查","updated_at":"2026-11-13T02:00:00Z"` + c.metadata + `},"chunk":{"ordinal":2,"section":1}}],"total":1}`
		f := newFake(map[string]reply{
			knowledgeFind:                 ok(body),
			"GET /api/v1/knowledge/repos": ok(`{"items":[{"id":2,"name":"core","status":"ok"}]}`),
		})
		_, out := mustRun(t, f, "search_knowledge", `{"query":"排查"}`)
		hit := asMap(t, asList(t, out["hits"])[0])
		if hit["ref"] != knowledgeReadRef {
			t.Fatalf("ref = %v", hit["ref"])
		}
		for key, want := range map[string]string{"verified_at": c.verified, "verification": c.state} {
			if want == "" && hit[key] != nil || want != "" && hit[key] != want {
				t.Fatalf("%s = %v, want %q", key, hit[key], want)
			}
		}
	}
}

func TestKnowledgeSourceReadsOnlyTheHead(t *testing.T) {
	for _, c := range []struct {
		result string
		ok     bool
	}{
		{`[E4] {"document_id":7,"title":"排查","heading":"步骤","link":"/knowledge/documents/7?section=1","content":"截断`, true},
		{`{"title":"排查","heading":"步骤","link":"/knowledge/documents/7?section=1"`, true},
		{`{"other":{"title":"假标题","link":"假链接"},"content":"正文"}`, false},
		{`{"title":"排查","heading":"步骤","content":"正文","link":"假链接"}`, false},
		{`{"heading":"步骤","link":"/knowledge/documents/7"}`, false},
		{`[E4] 没有结果`, false},
	} {
		title, heading, link, ok := KnowledgeSource(c.result)
		if ok != c.ok || ok && (title != "排查" || heading != "步骤" || link != "/knowledge/documents/7?section=1") {
			t.Errorf("%q: source = %q %q %q %v", c.result, title, heading, link, ok)
		}
	}
}

func TestKnowledgeHitSourceIsTheHitTheFindingNames(t *testing.T) {
	result := `[E3] {"hits":[{"title":"Redis","heading":"概述","link":"/knowledge/documents/1?section=0"},{"title":"Redis 连接池排查手册","heading":"处置","link":"/knowledge/documents/2?section=3"}]}`
	if title, heading, link, ok := KnowledgeHitSource(result, "《Redis 连接池排查手册》提到先扩容（仅供参考）"); !ok || title != "Redis 连接池排查手册" || heading != "处置" || link != "/knowledge/documents/2?section=3" {
		t.Fatalf("the longest named title: %q %q %q %v", title, heading, link, ok)
	}
	// Several hits and none named: no source, rather than the first one's.
	if title, _, _, ok := KnowledgeHitSource(result, "知识库里有类似处理"); ok {
		t.Fatalf("unnamed among several: %q", title)
	}
	// The only hit needs no naming.
	if title, _, _, ok := KnowledgeHitSource(`{"hits":[{"title":"磁盘清理","heading":"步骤","link":"/knowledge/documents/1?section=2"}]}`, "知识库里有类似处理"); !ok || title != "磁盘清理" {
		t.Fatalf("the only hit: %q %v", title, ok)
	}
	if _, _, _, ok := KnowledgeHitSource(`{"hits":[]}`, "x"); ok {
		t.Fatal("no hits, yet a source")
	}
}

// A field the tool does not take is named, with the ones it does: a model that guessed a name can
// correct the call.
func TestUnknownArgumentNamesTheFields(t *testing.T) {
	_, err := run(t, newFake(nil), nil, "search_knowledge", `{"query":"日志","repository":"core"}`)
	wantUserError(t, err, `不认识的字段 "repository"；这个工具可用的字段：query、type、source、repo、service、environment、limit、neighbors`)
}

// repo names a repository source in search_knowledge as in the code and history tools; source
// still does, and the two may not disagree.
func TestSearchKnowledgeTakesRepo(t *testing.T) {
	routes := map[string]reply{
		knowledgeFind:                 ok(`{"items":[],"total":0,"semantic":{"used":false,"reason":"not_configured"}}`),
		"GET /api/v1/knowledge/repos": ok(`{"items":[{"id":2,"name":"core","status":"ok"}]}`),
	}
	for _, args := range []string{`{"query":"池","repo":"core"}`, `{"query":"池","source":"core"}`, `{"query":"池","source":"core","repo":"core"}`} {
		f := newFake(routes)
		mustRun(t, f, "search_knowledge", args)
		var searched bool
		for _, call := range f.all() {
			if call.path == "/api/v1/knowledge/search" {
				searched = call.query.Get("source") == "repo:2"
			}
		}
		if !searched {
			t.Fatalf("%s did not search repository 2", args)
		}
	}
	_, err := run(t, newFake(routes), nil, "search_knowledge", `{"query":"池","source":"imported","repo":"core"}`)
	wantUserError(t, err, "source 和 repo 指向不同的来源")
}
