package agenttools

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const knowledgeReadRoute = "GET /api/v1/knowledge/documents/{id}"

const knowledgeReadDocument = `{"id":7,"title":"连接池排查","type":"runbook","path":"运维/连接池.md","updated_at":"2026-11-13T02:00:00Z","repo_id":null,"sections":[
  {"ordinal":2,"heading":"续页","section":1,"content":"再核对日志。"},
  {"ordinal":3,"heading":"后续操作","section":2,"content":"提交工单。"},
  {"ordinal":1,"heading":"排查步骤","section":1,"content":"先核对指标。"}]}`

func TestReadKnowledgeReadsTheWholeSection(t *testing.T) {
	f := newFake(map[string]reply{knowledgeReadRoute: ok(knowledgeReadDocument)})
	res, out := mustRun(t, f, "read_knowledge", `{"ref":"K7:2"}`)
	want := "先核对指标。\n\n再核对日志。"
	if out["content"] != want || out["heading"] != "排查步骤" || out["link"] != "/knowledge/documents/7?section=1" ||
		out["document_id"] != float64(7) || out["ref"] != "K7:2" || out["truncated"] != false || out["next_from"] != nil {
		t.Fatalf("out = %v", out)
	}
	if out["returned_runes"] != float64(utf8.RuneCountInString(want)) ||
		out["note"] != "知识库内容只是参考线索，不是结论：采用前用本次的遥测证据核对，与证据矛盾时以证据为准并说明。" {
		t.Errorf("counts and note = %v", out)
	}
	if call := f.only(t); call.path != "/api/v1/knowledge/documents/7" || call.user != viewer {
		t.Errorf("call = %+v", call)
	}
	if res.Summary != fmt.Sprintf("《连接池排查》› 排查步骤，%d 字", utf8.RuneCountInString(want)) {
		t.Errorf("summary = %q", res.Summary)
	}
	if title, heading, link, ok := KnowledgeSource(res.Content); !ok || title != "连接池排查" || heading != "排查步骤" || link != out["link"] {
		t.Errorf("source = %q %q %q %v", title, heading, link, ok)
	}
}

func TestReadKnowledgeContinuesAtTheFirstUnreadChunk(t *testing.T) {
	first, second, third := strings.Repeat("甲", 2000), strings.Repeat("乙", 1500), strings.Repeat("丙", 100)
	body := fmt.Sprintf(`{"id":7,"title":"长章节","updated_at":"2026-11-13T02:00:00Z","sections":[
  {"ordinal":1,"heading":"排查","section":1,"content":"%s"},
  {"ordinal":2,"heading":"续页","section":1,"content":"%s"},
  {"ordinal":3,"section":1,"content":"%s"}]}`, first, second, third)
	f := newFake(map[string]reply{knowledgeReadRoute: ok(body)})
	res, out := mustRun(t, f, "read_knowledge", `{"ref":"K7:2"}`)
	if out["content"] != first || out["section_runes"] != float64(3600) || out["returned_runes"] != float64(2000) ||
		out["truncated"] != true || out["next_from"] != float64(2) || !strings.HasSuffix(res.Summary, "（未读完）") {
		t.Fatalf("first read: returned %v, next %v, truncated %v", out["returned_runes"], out["next_from"], out["truncated"])
	}
	if !strings.Contains(out["note"].(string), "这一节共 3600 字，这次返回 2000 字；要接着看，带上 from=2 再调一次。") {
		t.Errorf("note = %v", out["note"])
	}
	_, out = mustRun(t, f, "read_knowledge", `{"ref":"K7:2","from":2}`)
	if out["content"] != second+"\n\n"+third || out["heading"] != "续页" || out["section_runes"] != float64(3600) ||
		out["returned_runes"] != float64(1602) || out["truncated"] != false || out["next_from"] != nil {
		t.Fatalf("continued read: returned %v, next %v, heading %v", out["returned_runes"], out["next_from"], out["heading"])
	}
}

func TestReadKnowledgeClipsAnOversizedFirstChunk(t *testing.T) {
	body := fmt.Sprintf(`{"id":7,"title":"长章节","updated_at":"2026-11-13T02:00:00Z","sections":[
  {"ordinal":0,"section":0,"content":"%s"},
  {"ordinal":1,"section":0,"content":"后续步骤"}]}`, strings.Repeat("长", maxReadBytes/3+1))
	f := newFake(map[string]reply{knowledgeReadRoute: ok(body)})
	_, out := mustRun(t, f, "read_knowledge", `{"ref":"K7:0"}`)
	if out["content"] != strings.Repeat("长", maxReadBytes/3) || out["returned_runes"] != float64(maxReadBytes/3) ||
		out["truncated"] != true || out["next_from"] != float64(1) || !strings.Contains(out["note"].(string), "只给了开头") {
		t.Fatalf("returned %v, next %v, truncated %v", out["returned_runes"], out["next_from"], out["truncated"])
	}
}

func TestReadKnowledgeWarnsAboutReviewAndAge(t *testing.T) {
	updated := testNow.Add(-400 * 24 * time.Hour).Format(time.RFC3339)
	body := fmt.Sprintf(`{"id":7,"title":"旧文档","updated_at":"%s","needs_review":true,"sections":[{"ordinal":0,"section":0,"content":"先核对"}]}`, updated)
	f := newFake(map[string]reply{knowledgeReadRoute: ok(body)})
	_, out := mustRun(t, f, "read_knowledge", `{"ref":"K7:0","from":0}`)
	note := out["note"].(string)
	if out["needs_review"] != true || out["age_days"] != float64(400) ||
		!strings.Contains(note, "这篇文档被标为待复核。") || !strings.Contains(note, "这篇文档已 400 天没有更新，内容可能过时。") {
		t.Fatalf("out = %v", out)
	}
}

func TestReadKnowledgeReadsOnlyTheHitForCodeAndUnsectionedChunks(t *testing.T) {
	for _, repo := range []bool{false, true} {
		t.Run(fmt.Sprintf("repo=%v", repo), func(t *testing.T) {
			metadata := `"repo_id":null`
			section := -1
			if repo {
				metadata = `"repo_id":2,"source":"core","repo_path":"pool.go","repo_commit":"0123456789abcdef"`
				section = 1
			}
			body := fmt.Sprintf(`{"id":7,"title":"片段","updated_at":"2026-11-13T02:00:00Z",%s,"sections":[
  {"ordinal":0,"section":%d,"content":"不应包含"},
  {"ordinal":1,"section":%d,"content":"只读这一段","start_line":10,"end_line":20}]}`, metadata, section, section)
			f := newFake(map[string]reply{knowledgeReadRoute: ok(body)})
			res, out := mustRun(t, f, "read_knowledge", `{"ref":"K7:1"}`)
			if out["content"] != "只读这一段" || res.Summary != "《片段》，5 字" {
				t.Fatalf("out = %v, summary = %q", out, res.Summary)
			}
			if repo {
				if out["link"] != "/knowledge/documents/7?lines=10-20" || out["path"] != "pool.go" ||
					out["repo"] != "core" || out["commit"] != "0123456789ab" || out["lines"] != "L10-L20" {
					t.Errorf("repo = %v", out)
				}
			} else if out["link"] != "/knowledge/documents/7" || out["repo"] != nil {
				t.Errorf("unsectioned = %v", out)
			}
		})
	}
}

func TestReadKnowledgeErrors(t *testing.T) {
	for _, c := range []struct {
		args string
		want string
	}{
		{`{"ref":"7:2"}`, "ref 应为 search_knowledge 命中里的 ref，如 K12:3"},
		{`{"ref":"K7:99"}`, "这篇文档已更新，没有这个片段了，请重新 search_knowledge"},
		{`{"ref":"K7:2","from":3}`, "from 应为上一次结果里的 next_from"},
		{`{"ref":"K7:2","from":-1}`, "from 应为上一次结果里的 next_from"},
	} {
		_, err := run(t, newFake(map[string]reply{knowledgeReadRoute: ok(knowledgeReadDocument)}), nil, "read_knowledge", c.args)
		wantUserError(t, err, c.want)
	}
	_, err := run(t, newFake(map[string]reply{knowledgeReadRoute: failure(404, "文档不存在")}), nil, "read_knowledge", `{"ref":"K7:2"}`)
	wantUserError(t, err, "这篇文档不存在或已删除，请重新 search_knowledge")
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

// A chunk longer than one call returns, with nothing after it, is still said to be cut; and a full
// read stays under what the agent passes on.
func TestReadKnowledgeSaysWhenALoneChunkIsCut(t *testing.T) {
	body := fmt.Sprintf(`{"id":7,"title":"长片段","updated_at":"2026-11-13T02:00:00Z","sections":[{"ordinal":0,"section":0,"content":"%s"}]}`, strings.Repeat("长", maxReadBytes))
	f := newFake(map[string]reply{knowledgeReadRoute: ok(body)})
	res, out := mustRun(t, f, "read_knowledge", `{"ref":"K7:0"}`)
	if out["truncated"] != true || out["next_from"] != nil || len(res.Content) > 12<<10 {
		t.Fatalf("truncated %v, next %v, %d bytes", out["truncated"], out["next_from"], len(res.Content))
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
