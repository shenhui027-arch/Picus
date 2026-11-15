package knowledge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeLinkTarget(t *testing.T) {
	const doc = "runbooks/db/mysql.md"
	for _, c := range []struct {
		docPath, target    string
		path, anchor       string
		external, resolved bool
	}{
		{doc, "b.md", "runbooks/db/b.md", "", false, true},
		{doc, "./b.md", "runbooks/db/b.md", "", false, true},
		{doc, "../sop/a.md", "runbooks/sop/a.md", "", false, true},
		{doc, "./x/../b.md", "runbooks/db/b.md", "", false, true},
		{doc, "../../../../x.md", "x.md", "", false, true}, // beyond the root stops at the root
		{doc, "/sop/a.md", "sop/a.md", "", false, true},
		{doc, "/../a.md", "a.md", "", false, true},
		{doc, "%E5%8F%98%E6%9B%B4.md", "runbooks/db/变更.md", "", false, true},
		{doc, "a%20b.md", "runbooks/db/a b.md", "", false, true},
		{doc, "a+b.md", "runbooks/db/a+b.md", "", false, true},
		{doc, "%zz.md", "runbooks/db/%zz.md", "", false, true}, // a broken escape stays as written
		{doc, "c.md?raw=1", "runbooks/db/c.md", "", false, true},
		{doc, "c.md?raw=1#sec", "runbooks/db/c.md", "sec", false, true},
		{doc, "c.md#%E5%9B%9E%E6%BB%9A", "runbooks/db/c.md", "回滚", false, true},
		{doc, "../sop/db-change#回滚", "runbooks/sop/db-change", "回滚", false, true},
		{doc, "../sop/", "runbooks/sop", "", false, true},
		{"index.md", "a.md", "a.md", "", false, true},
		{"index.md", "../a.md", "a.md", "", false, true},
		{doc, "https://example.com/a.md", "", "", true, true},
		{doc, "HTTP://example.com", "", "", true, true},
		{doc, "mailto:ops@example.com", "", "", true, true},
		{doc, "//cdn.example.com/x.md", "", "", true, true},
		{doc, "#处置", "", "", false, false},
		{doc, "?x=1", "", "", false, false},
		{doc, "?x=1#a", "", "", false, false},
		{doc, "/", "", "", false, false},
		{doc, "../../..", "", "", false, false},
	} {
		path, anchor, external, ok := normalizeLinkTarget(c.docPath, c.target)
		if path != c.path || anchor != c.anchor || external != c.external || ok != c.resolved {
			t.Errorf("normalizeLinkTarget(%q, %q) = %q, %q, %v, %v; want %q, %q, %v, %v",
				c.docPath, c.target, path, anchor, external, ok, c.path, c.anchor, c.external, c.resolved)
		}
	}
	for target, want := range map[string]string{"sop/db-change": "sop/db-change.md", "sop/db-change.md": "", "a.v2/readme": "a.v2/readme.md", "a/b.txt": ""} {
		if got := linkFallback(target); got != want {
			t.Errorf("linkFallback(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestMarkdownLinks(t *testing.T) {
	body := "前言 [零](z.md)\n\n# 一\n\n" +
		"[甲](a.md) [再一次](a.md) [锚](#x) ![图](p.png) `[代码](c.md)` [引用][r] [空]()\n\n" +
		"- 列表里 [乙\n  换行](b.md \"标题\")\n\n" +
		"> ### 引用里的标题\n\n" +
		"> [丙](c.md)\n\n" +
		"## 二\n\n[甲](a.md)\n\n" +
		"[r]: r.md\n"
	want := []parsedLink{
		{Label: "零", Target: "z.md", Section: -1},
		{Label: "甲", Target: "a.md", Section: 0},
		{Label: "引用", Target: "r.md", Section: 0},
		{Label: "乙 换行", Target: "b.md", Section: 0},
		{Label: "丙", Target: "c.md", Section: 0}, // a heading inside a quote starts no section
		{Label: "甲", Target: "a.md", Section: 2},
	}
	if got := markdownLinks(body); !reflect.DeepEqual(got, want) {
		t.Fatalf("markdownLinks = %+v\nwant %+v", got, want)
	}

	var many strings.Builder
	for i := range 600 {
		fmt.Fprintf(&many, "[l%d](t%d.md)\n", i, i)
	}
	links := markdownLinks(many.String())
	if len(links) != maxDocumentLinks || links[maxDocumentLinks-1].Target != "t499.md" {
		t.Fatalf("%d links, last %+v", len(links), links[len(links)-1])
	}
	if label := markdownLinks("[" + strings.Repeat("字", 300) + "](a.md)")[0].Label; len([]rune(label)) != maxLinkLabelRunes {
		t.Fatalf("label of %d runes", len([]rune(label)))
	}
}

type linkDetail struct {
	Links     []DocumentLink `json:"links"`
	Backlinks []Backlink     `json:"backlinks"`
}

// linksOf reads a document's links and backlinks, which are arrays even when empty.
func (e *testEnv) linksOf(id int64) linkDetail {
	e.t.Helper()
	rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/documents/"+itoa(id), nil, "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("get %d: %d %s", id, rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	decode(e.t, rec, &raw)
	for _, key := range []string{"links", "backlinks"} {
		if v := string(raw[key]); v == "" || v == "null" {
			e.t.Fatalf("document %d: %s = %q", id, key, v)
		}
	}
	var d linkDetail
	decode(e.t, rec, &d)
	return d
}

// linkLines shows links as "label|target|anchor|external|target document path" ("-" when none).
func linkLines(links []DocumentLink) []string {
	out := []string{}
	for _, l := range links {
		target := "-"
		if l.Document != nil {
			target = l.Document.Path
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%v|%s", l.Label, l.Target, l.Anchor, l.External, target))
	}
	return out
}

func backlinkLines(backlinks []Backlink) []string {
	out := []string{}
	for _, b := range backlinks {
		out = append(out, fmt.Sprintf("%s|%s|%d|%s|%s", b.Document.Path, b.Document.Title, b.Section, b.Heading, b.Label))
	}
	return out
}

type unresolvedPage struct {
	Items []UnresolvedLink `json:"items"`
	Total int              `json:"total"`
}

func (e *testEnv) unresolved(params string) unresolvedPage {
	e.t.Helper()
	rec := e.do("operator", http.MethodGet, "/api/v1/knowledge/links/unresolved?"+params, nil, "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("unresolved %s: %d %s", params, rec.Code, rec.Body.String())
	}
	var page unresolvedPage
	decode(e.t, rec, &page)
	return page
}

func (e *testEnv) unresolvedStat() int {
	e.t.Helper()
	var stats struct {
		UnresolvedLinks *int `json:"unresolved_links"`
	}
	decode(e.t, e.do("viewer", http.MethodGet, "/api/v1/knowledge/stats", nil, ""), &stats)
	if stats.UnresolvedLinks == nil {
		e.t.Fatal("stats without unresolved_links")
	}
	return *stats.UnresolvedLinks
}

const (
	mysqlRunbook = "目录：[索引](index.md)\n\n# MySQL 连接数打满\n\n前言见 [检查单](../sop/db-change.md)。\n\n## 处置\n\n" +
		"按 [变更检查单](../sop/db-change.md#回滚) 回滚，参考 [官方文档](https://dev.mysql.com/doc/)、[本节](#处置)。\n\n" +
		"再看一次 [变更检查单](../sop/db-change.md#回滚)，![架构图](../sop/arch.png)，[引用][chk]。\n\n" +
		"[chk]: /sop/db-change?from=a\n"
	dbChecklist = "---\ntitle: 数据库变更上线检查单\n---\n# 数据库变更上线检查单\n\n## 回滚\n\n回滚前确认 [MySQL 处置](../runbooks/mysql.md#处置)。\n"
)

func TestLinksBacklinksAndUnresolved(t *testing.T) {
	e := newTestEnv(t)
	mysql := importedDoc(t, e.upload("operator", []testFile{{"runbooks/mysql.md", mysqlRunbook}}, nil))

	// The target is not there yet: every link inside the knowledge base is unresolved, the
	// external one is only recorded and the anchor-only one is not a link to store.
	unresolvedBefore := []string{
		"索引|index.md||false|-",
		"检查单|../sop/db-change.md||false|-",
		"变更检查单|../sop/db-change.md#回滚|回滚|false|-",
		"官方文档|https://dev.mysql.com/doc/||true|-",
		"引用|/sop/db-change?from=a||false|-",
	}
	if got := linkLines(e.linksOf(mysql.ID).Links); !reflect.DeepEqual(got, unresolvedBefore) {
		t.Fatalf("links before the target = %v", got)
	}
	if n := e.unresolvedStat(); n != 4 {
		t.Fatalf("unresolved_links = %d, want 4", n)
	}

	// Importing the target resolves the pending links, the extension-less one through ".md".
	checklist := importedDoc(t, e.upload("operator", []testFile{{"sop/db-change.md", dbChecklist}}, nil))
	resolved := []string{
		"索引|index.md||false|-",
		"检查单|../sop/db-change.md||false|sop/db-change.md",
		"变更检查单|../sop/db-change.md#回滚|回滚|false|sop/db-change.md",
		"官方文档|https://dev.mysql.com/doc/||true|-",
		"引用|/sop/db-change?from=a||false|sop/db-change.md",
	}
	mysqlLinks := e.linksOf(mysql.ID)
	if got := linkLines(mysqlLinks.Links); !reflect.DeepEqual(got, resolved) {
		t.Fatalf("links after the target = %v", got)
	}
	if d := mysqlLinks.Links[1].Document; d.ID != checklist.ID || d.Title != "数据库变更上线检查单" {
		t.Fatalf("linked document = %+v", d)
	}
	if got := linkLines(e.linksOf(checklist.ID).Links); !reflect.DeepEqual(got, []string{"MySQL 处置|../runbooks/mysql.md#处置|处置|false|runbooks/mysql.md"}) {
		t.Fatalf("checklist links = %v", got)
	}
	// One backlink per linking document, its first link, with the heading of its section.
	if got := backlinkLines(e.linksOf(checklist.ID).Backlinks); !reflect.DeepEqual(got, []string{"runbooks/mysql.md|MySQL 连接数打满|0|MySQL 连接数打满|检查单"}) {
		t.Fatalf("checklist backlinks = %v", got)
	}
	if got := backlinkLines(mysqlLinks.Backlinks); !reflect.DeepEqual(got, []string{"sop/db-change.md|数据库变更上线检查单|1|回滚|MySQL 处置"}) {
		t.Fatalf("runbook backlinks = %v", got)
	}
	if n := e.unresolvedStat(); n != 1 {
		t.Fatalf("unresolved_links = %d, want 1", n)
	}

	// Deleting the target turns its links back into unresolved ones.
	if rec := e.do("admin", http.MethodDelete, "/api/v1/knowledge/documents/"+itoa(checklist.ID), nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	mysqlLinks = e.linksOf(mysql.ID)
	if got := linkLines(mysqlLinks.Links); !reflect.DeepEqual(got, unresolvedBefore) || len(mysqlLinks.Backlinks) != 0 {
		t.Fatalf("after deleting the target: %v, backlinks %v", got, mysqlLinks.Backlinks)
	}
	if n := e.unresolvedStat(); n != 4 {
		t.Fatalf("unresolved_links = %d, want 4", n)
	}

	// The list of unresolved links: operators and admins only, by document title then order.
	if rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/links/unresolved", nil, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", rec.Code)
	}
	other := importedDoc(t, e.upload("operator", []testFile{{"a/other.md", "# 安装手册\n\n见 [缺失](missing.md)。\n"}}, nil))
	all := e.unresolved("")
	var got []string
	for _, u := range all.Items {
		got = append(got, u.Document.Path+"|"+u.Label+"|"+u.Target+"|"+u.TargetPath)
	}
	want := []string{
		"runbooks/mysql.md|索引|index.md|runbooks/index.md",
		"runbooks/mysql.md|检查单|../sop/db-change.md|sop/db-change.md",
		"runbooks/mysql.md|变更检查单|../sop/db-change.md#回滚|sop/db-change.md",
		"runbooks/mysql.md|引用|/sop/db-change?from=a|sop/db-change",
		"a/other.md|缺失|missing.md|a/missing.md",
	}
	// "MySQL 连接数打满" and "安装手册" sort by the database's collation; check the order within
	// each document and that both are there.
	if all.Total != 5 || len(got) != 5 {
		t.Fatalf("unresolved = %d %v", all.Total, got)
	}
	if got[0] == want[4] {
		got = append(got[1:], got[0])
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unresolved = %v, want %v", got, want)
	}
	for _, u := range all.Items {
		if (u.Document.Path == "a/other.md") != (u.Document.ID == other.ID) || u.Document.Title == "" {
			t.Fatalf("unresolved document = %+v", u.Document)
		}
	}
	first, second := e.unresolved("page_size=2"), e.unresolved("page_size=2&page=3")
	if first.Total != 5 || len(first.Items) != 2 || second.Total != 5 || len(second.Items) != 1 ||
		first.Items[0] != all.Items[0] || second.Items[0] != all.Items[4] {
		t.Fatalf("pages: %+v / %+v", first, second)
	}
	if n := e.unresolvedStat(); n != 5 {
		t.Fatalf("unresolved_links = %d, want 5", n)
	}

	// Re-importing the target resolves them again; re-importing the source replaces all its links.
	checklist = importedDoc(t, e.upload("operator", []testFile{{"sop/db-change.md", dbChecklist}}, nil))
	if got := linkLines(e.linksOf(mysql.ID).Links); !reflect.DeepEqual(got, resolved) {
		t.Fatalf("after re-importing the target = %v", got)
	}
	again := importedDoc(t, e.upload("operator", []testFile{{"runbooks/mysql.md", "# MySQL 连接数打满\n\n只剩 [官方文档](https://dev.mysql.com/)。\n"}}, nil))
	if again.ID != mysql.ID {
		t.Fatalf("re-import made document %d, want %d", again.ID, mysql.ID)
	}
	if got := linkLines(e.linksOf(mysql.ID).Links); !reflect.DeepEqual(got, []string{"官方文档|https://dev.mysql.com/||true|-"}) {
		t.Fatalf("after re-importing the source = %v", got)
	}
	if back := e.linksOf(checklist.ID).Backlinks; len(back) != 0 {
		t.Fatalf("stale backlinks: %v", back)
	}
	if n := e.unresolvedStat(); n != 1 {
		t.Fatalf("unresolved_links = %d, want 1", n)
	}
}

func TestLinksPerDocumentAreCapped(t *testing.T) {
	e := newTestEnv(t)
	var body strings.Builder
	body.WriteString("# 索引\n\n")
	for i := range 600 {
		fmt.Fprintf(&body, "- [页 %d](p%d.md)\n", i, i)
	}
	doc := importedDoc(t, e.upload("operator", []testFile{{"idx/index.md", body.String()}}, nil))
	var n, last int
	var lastTarget string
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*), max(ordinal), (SELECT target FROM knowledge_links WHERE document_id = $1 ORDER BY ordinal DESC LIMIT 1)
		FROM knowledge_links WHERE document_id = $1`, doc.ID).Scan(&n, &last, &lastTarget); err != nil {
		t.Fatal(err)
	}
	if n != maxDocumentLinks || last != maxDocumentLinks-1 || lastTarget != "p499.md" {
		t.Fatalf("%d links, last ordinal %d, last target %q", n, last, lastTarget)
	}
	if links := e.linksOf(doc.ID).Links; len(links) != maxDocumentLinks {
		t.Fatalf("detail shows %d links", len(links))
	}
}

func TestSearchNeighbors(t *testing.T) {
	e := newTestEnv(t)
	files := []testFile{
		{"n/hit-a.md", "# 甲 zebra\n\nzebra 在这里。见 [乙](b.md) 和 [丙](c.md)。\n"},
		{"n/b.md", "# 乙\n\n没有那个词。\n"},
		{"n/c.md", "# 丙\n\n也没有。\n"},
		{"n/d.md", "# 丁\n\n链接到 [甲](hit-a.md)。\n"},
		{"n/hit-e.md", "# 戊\n\n这里也有 zebra。见 [乙](b.md)、[甲](hit-a.md)、[己](f.md)。\n"},
		{"n/f.md", "---\ntype: manual\n---\n# 己\n\n手册。\n"},
		{"n/g.md", "# 庚\n\n不相关，链接到 [乙](b.md)。\n"},
	}
	if response := e.upload("operator", files, nil); response.Imported != len(files) {
		t.Fatalf("import: %+v", response.Items)
	}

	search := func(params string) (searchResponse, map[string]json.RawMessage) {
		t.Helper()
		response, rec := e.search(params)
		var raw map[string]json.RawMessage
		decode(t, rec, &raw)
		return response, raw
	}
	neighbours := func(raw map[string]json.RawMessage) []string {
		t.Helper()
		var list []Neighbor
		if err := json.Unmarshal(raw["neighbors"], &list); err != nil || list == nil {
			t.Fatalf("neighbors = %s (%v)", raw["neighbors"], err)
		}
		out := []string{}
		for _, n := range list {
			out = append(out, n.Document.Path+"<"+n.Direction+">"+n.ViaDocument.Path)
		}
		return out
	}

	plain, raw := search(q("zebra"))
	if _, ok := raw["neighbors"]; ok {
		t.Fatalf("neighbors without being asked: %s", raw["neighbors"])
	}
	if plain.Total != 2 || len(plain.Items) != 2 || plain.Items[0].Document.Path != "n/hit-a.md" {
		t.Fatalf("hits: %+v", plain.Items)
	}

	// The first hit's neighbours by its links' order (b and d each come from link 0, outgoing
	// first), then the second hit's; b only once, and neither hit itself.
	with, raw := search(q("zebra") + "&neighbors=true")
	if got, want := neighbours(raw), []string{"n/b.md<out>n/hit-a.md", "n/d.md<in>n/hit-a.md", "n/c.md<out>n/hit-a.md", "n/f.md<out>n/hit-e.md"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("neighbors = %v, want %v", got, want)
	}
	if with.Total != plain.Total || len(with.Items) != len(plain.Items) {
		t.Fatalf("neighbors changed the results: %+v", with)
	}
	var list []Neighbor
	_ = json.Unmarshal(raw["neighbors"], &list)
	if d := list[0].Document; d.Title != "乙" || d.Type != "sop" || list[0].ViaDocument.Title != "甲 zebra" {
		t.Fatalf("neighbor = %+v", list[0])
	}

	// The search's filters hold for neighbours too.
	if _, raw := search(q("zebra") + "&neighbors=true&type=sop"); !reflect.DeepEqual(neighbours(raw), []string{"n/b.md<out>n/hit-a.md", "n/d.md<in>n/hit-a.md", "n/c.md<out>n/hit-a.md"}) {
		t.Fatalf("type filter: %s", raw["neighbors"])
	}
	if _, raw := search(q("zebra") + "&neighbors=true&service=mysql"); !reflect.DeepEqual(neighbours(raw), []string{}) {
		t.Fatalf("service filter: %s", raw["neighbors"])
	}
	// Only the first page has them.
	if _, raw := search(q("zebra") + "&neighbors=true&page=2&page_size=1"); raw["neighbors"] != nil {
		t.Fatalf("second page: %s", raw["neighbors"])
	}
	// With one hit per page the other hit, which links to the first, is a neighbour like any other.
	if _, raw := search(q("zebra") + "&neighbors=true&page_size=1"); !reflect.DeepEqual(neighbours(raw),
		[]string{"n/b.md<out>n/hit-a.md", "n/d.md<in>n/hit-a.md", "n/c.md<out>n/hit-a.md", "n/hit-e.md<in>n/hit-a.md"}) {
		t.Fatalf("one hit per page: %s", raw["neighbors"])
	}
	if _, raw := search(q("nothing-matches-this") + "&neighbors=true"); !reflect.DeepEqual(neighbours(raw), []string{}) {
		t.Fatalf("no hits: %s", raw["neighbors"])
	}
	if rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+q("zebra")+"&neighbors=maybe", nil, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("neighbors=maybe: %d", rec.Code)
	}
}

// A link whose percent-escapes decode to bytes that are not text (a file name in another encoding,
// a NUL), or whose target is far too long, must not make its document impossible to import: the
// database refuses such values, and the save would roll back every time.
func TestOddLinkTargetsDoNotBreakTheImport(t *testing.T) {
	for target, want := range map[string]string{
		"%CE%C4%B5%B5.md": "a/%CE%C4%B5%B5.md", // GBK bytes: kept as written
		"a%00b.md":        "a/a%00b.md",
		"x.md#%ff":        "a/x.md",
		"%E6%96%87.md":    "a/文.md",
	} {
		got, anchor, _, ok := normalizeLinkTarget("a/doc.md", target)
		if !ok || got != want || !utf8.ValidString(got) || !utf8.ValidString(anchor) || strings.ContainsRune(got+anchor, 0) {
			t.Errorf("%q: path %q anchor %q ok %v, want %q", target, got, anchor, ok, want)
		}
	}
	long := strings.Repeat("d/", 300) + "x.md"
	links := documentLinks("a/doc.md", []parsedLink{
		{Label: "长路径", Target: long},
		{Label: "长地址", Target: "data:text/plain," + strings.Repeat("A", 5000)},
		{Label: "正常", Target: "ok.md"},
	})
	if len(links) != 1 || links[0].targetPath != "a/ok.md" {
		t.Fatalf("over-long targets kept: %+v", links)
	}

	e := newTestEnv(t)
	body := "# 链接\n\n[文档](%CE%C4%B5%B5.md) [空](a%00b.md) [锚](x.md#%ff) [长](" + long + ") [数据](data:text/plain," + strings.Repeat("A", 5000) + ") [好](ok.md)\n"
	doc := importedDoc(t, e.upload("operator", []testFile{{"a/doc.md", body}}, nil))
	var stored int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_links WHERE document_id = $1`, doc.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 4 {
		t.Fatalf("%d links stored, want the four that fit", stored)
	}
}
