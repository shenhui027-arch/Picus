package knowledge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/auth"
)

// attrsNow is the clock of the attribute tests, so "today" and "180 days ago" are fixed.
var attrsNow = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

type documentDetail struct {
	Document
	Body     string    `json:"body"`
	Sections []Section `json:"sections"`
}

func (e *testEnv) patchDocument(user string, id int64, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(user, http.MethodPatch, "/api/v1/knowledge/documents/"+itoa(id), strings.NewReader(body), "application/json")
}

func (e *testEnv) detail(id int64) documentDetail {
	e.t.Helper()
	rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/documents/"+itoa(id), nil, "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("get %d: %d %s", id, rec.Code, rec.Body.String())
	}
	var d documentDetail
	decode(e.t, rec, &d)
	return d
}

func (e *testEnv) listPaths(params string) []string {
	e.t.Helper()
	rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/documents?"+params, nil, "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("list %s: %d %s", params, rec.Code, rec.Body.String())
	}
	var out struct {
		Items []Document `json:"items"`
		Total int        `json:"total"`
	}
	decode(e.t, rec, &out)
	if out.Total != len(out.Items) {
		e.t.Fatalf("list %s: total %d for %d items", params, out.Total, len(out.Items))
	}
	return sortedPaths(out.Items)
}

func sortedPaths(docs []Document) []string {
	paths := []string{}
	for _, d := range docs {
		paths = append(paths, d.Path)
	}
	slices.Sort(paths)
	return paths
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder) (string, map[string]any) {
	t.Helper()
	var body struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	decode(t, rec, &body)
	return body.Code, body.Params
}

func (e *testEnv) attrsEdited(id int64) []string {
	e.t.Helper()
	var edited []string
	if err := e.pool.QueryRow(e.t.Context(), `SELECT ARRAY(SELECT a FROM unnest(attrs_edited) AS a ORDER BY a) FROM knowledge_documents WHERE id = $1`, id).Scan(&edited); err != nil {
		e.t.Fatal(err)
	}
	return edited
}

func importedDoc(t *testing.T, response importResponse) Document {
	t.Helper()
	if len(response.Items) != 1 || !response.Items[0].OK || response.Items[0].Document == nil {
		t.Fatalf("import: %+v", response.Items)
	}
	return *response.Items[0].Document
}

func TestFrontMatterAttributesAndEdits(t *testing.T) {
	e := newTestEnv(t)
	e.module.now = func() time.Time { return attrsNow }

	doc := importedDoc(t, e.upload("operator", []testFile{{"ops/mysql.md",
		"---\ntitle: MySQL 主从切换\ntype: runbook\nowner: 数据库组\nservice: mysql\nenvironment: 生产\nverified: 2026-01-02\n---\n# 切换\n\n先确认从库延迟。\n"}}, nil))
	if doc.Service != "mysql" || doc.Environment != "生产" || doc.VerifiedAt == nil || *doc.VerifiedAt != "2026-01-02" || !doc.NeedsVerification {
		t.Fatalf("front matter attributes: %+v", doc)
	}
	// A file's attributes pass the rules an edit passes; one that does not is taken as not written
	// and the document is still imported.
	for name, front := range map[string]string{
		"date":   "verified: 2026-13-40",
		"future": "verified: 2099-01-01",
		"long":   "service: " + strings.Repeat("长", 101) + "\nenvironment: " + strings.Repeat("e", 101) + "\nowner: " + strings.Repeat("o", 101),
	} {
		bad := importedDoc(t, e.upload("operator", []testFile{{"ops/bad-" + name + ".md", "---\n" + front + "\n---\n# 属性不合法\n\n正文。\n"}}, nil))
		if bad.VerifiedAt != nil || bad.NeedsVerification || bad.Service != "" || bad.Environment != "" || utf8.RuneCountInString(bad.Owner) > 100 {
			t.Fatalf("%s: an invalid attribute was stored: %+v", name, bad)
		}
	}

	// Who may edit, and what is checked.
	if rec := e.patchDocument("viewer", doc.ID, `{"service":"redis"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer edit: %d", rec.Code)
	}
	if rec := e.patchDocument("operator", doc.ID, `{"type":"code"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("type code: %d", rec.Code)
	} else if code, _ := errorOf(t, rec); code != "knowledge.invalid_type" {
		t.Fatalf("type code: %s", code)
	}
	rec := e.patchDocument("operator", doc.ID, `{"service":"`+strings.Repeat("长", 101)+`"}`)
	if code, params := errorOf(t, rec); rec.Code != http.StatusBadRequest || code != "knowledge.attr_too_long" || params["field"] != "service" {
		t.Fatalf("too long: %d %s %v", rec.Code, code, params)
	}
	for _, value := range []string{`"2026-02-30"`, `"2026-11-21"`, `"20261101"`} {
		rec := e.patchDocument("operator", doc.ID, `{"verified_at":`+value+`}`)
		if code, _ := errorOf(t, rec); rec.Code != http.StatusBadRequest || code != "knowledge.invalid_verified" {
			t.Fatalf("verified_at %s: %d %s", value, rec.Code, code)
		}
	}
	if rec := e.patchDocument("operator", doc.ID+1000, `{"service":"redis"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing document: %d", rec.Code)
	}

	rec = e.patchDocument("operator", doc.ID, `{"service":"  redis  ","owner":"缓存组","type":"manual","verified_at":"2026-11-20"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}
	var edited documentDetail
	decode(t, rec, &edited)
	if edited.Service != "redis" || edited.Owner != "缓存组" || edited.Type != "manual" || edited.Environment != "生产" ||
		edited.VerifiedAt == nil || *edited.VerifiedAt != "2026-11-20" || edited.NeedsVerification || len(edited.Sections) == 0 || edited.Chunks != doc.Chunks {
		t.Fatalf("edited: %+v", edited)
	}
	if got := e.attrsEdited(doc.ID); !reflect.DeepEqual(got, []string{"owner", "service", "type", "verified_at"}) {
		t.Fatalf("attrs_edited = %v", got)
	}
	var audits int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'knowledge.document.attrs' AND actor = 'operator'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows = %d, err %v", audits, err)
	}
	if rec := e.patchDocument("operator", doc.ID, `{"verified_at":null,"environment":""}`); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body.String())
	}
	if d := e.detail(doc.ID); d.VerifiedAt != nil || d.Environment != "" || d.Service != "redis" {
		t.Fatalf("cleared: %+v", d.Document)
	}

	// Repository files and incident cases take their attributes from their source.
	saved, err := e.module.SaveCase(t.Context(), auth.User{Username: "operator"}, CaseInput{IncidentID: 4, Version: 1, Title: "缓存雪崩", Markdown: "# 缓存雪崩\n\n## 根因\n\n过期时间相同。\n"})
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.patchDocument("operator", saved.ID, `{"service":"redis"}`); rec.Code != http.StatusConflict {
		t.Fatalf("case edit: %d", rec.Code)
	} else if code, _ := errorOf(t, rec); code != "knowledge.attrs_not_editable" {
		t.Fatalf("case edit: %s", code)
	}
	var repoID int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO knowledge_repos (name, url, branch, created_by) VALUES ('attrs-repo', 'https://example.invalid/r.git', 'main', 'admin') RETURNING id`).Scan(&repoID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM knowledge_repos WHERE id = $1`, repoID) })
	repoDoc := importedDoc(t, e.upload("operator", []testFile{{"code/main.go.txt", "package main\n"}}, nil))
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_documents SET repo_id = $2 WHERE id = $1`, repoDoc.ID, repoID); err != nil {
		t.Fatal(err)
	}
	if rec := e.patchDocument("operator", repoDoc.ID, `{"environment":"生产"}`); rec.Code != http.StatusConflict {
		t.Fatalf("repository file edit: %d", rec.Code)
	}
}

// A re-import takes what the file sets, keeps what was edited and the file leaves out, and clears
// the rest.
func TestReimportKeepsEditedAttributes(t *testing.T) {
	e := newTestEnv(t)
	e.module.now = func() time.Time { return attrsNow }
	const path = "ops/redis.md"
	form := map[string]string{"owner": "表单组"}
	v1 := "---\ntype: runbook\nservice: redis\nenvironment: 生产\n---\n# 扩容\n\n先加从节点。\n"
	doc := importedDoc(t, e.upload("operator", []testFile{{path, v1}}, form))
	if doc.Owner != "表单组" || doc.Type != "runbook" || doc.Service != "redis" {
		t.Fatalf("first import: %+v", doc)
	}
	if rec := e.patchDocument("operator", doc.ID, `{"environment":"测试","owner":"手改组","type":"manual","verified_at":"2026-11-01"}`); rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}

	v2 := "---\nenvironment: 预发\n---\n# 扩容\n\n先加从节点，再迁槽。\n"
	again := importedDoc(t, e.upload("operator", []testFile{{path, v2}}, form))
	if again.ID != doc.ID {
		t.Fatalf("re-import made document %d, want %d", again.ID, doc.ID)
	}
	if again.Environment != "预发" || again.Owner != "手改组" || again.Type != "manual" || again.Service != "" ||
		again.VerifiedAt == nil || *again.VerifiedAt != "2026-11-01" {
		t.Fatalf("after re-import: %+v", again)
	}
	if got := e.attrsEdited(doc.ID); !reflect.DeepEqual(got, []string{"owner", "type", "verified_at"}) {
		t.Fatalf("attrs_edited = %v", got)
	}

	// Once the file sets an edited attribute, the file owns it again.
	v3 := "---\ntype: sop\nowner: 文件组\nverified: 2026-10-01\n---\n# 扩容\n\n先加从节点，再迁槽。\n"
	third := importedDoc(t, e.upload("operator", []testFile{{path, v3}}, form))
	if third.Type != "sop" || third.Owner != "文件组" || third.VerifiedAt == nil || *third.VerifiedAt != "2026-10-01" || third.Environment != "" {
		t.Fatalf("file sets them: %+v", third)
	}
	if got := e.attrsEdited(doc.ID); len(got) != 0 {
		t.Fatalf("attrs_edited = %v", got)
	}
}

var attrDocs = []testFile{
	{"f/mysql-prod.md", "---\nservice: mysql\nenvironment: 生产\nowner: 数据库组\nverified: 2026-10-01\n---\n# MySQL\n\nRestart the gateway when the pool is exhausted.\n"},
	{"f/mysql-test.md", "---\nservice: mysql\nenvironment: 测试\nowner: 数据库组\nverified: 2026-03-01\n---\n# MySQL 测试\n\nRestart the gateway when the pool is exhausted.\n"},
	{"f/redis-prod.md", "---\nservice: redis\nenvironment: 生产\nowner: 缓存组\n---\n# Redis\n\nRestart the gateway when the pool is exhausted.\n"},
	{"f/kafka.md", "---\nservice: kafka\n---\n# Kafka\n\nRestart the gateway when the pool is exhausted.\n"},
}

func TestAttributeFiltersAndFacets(t *testing.T) {
	e := newTestEnv(t)
	e.module.now = func() time.Time { return attrsNow }
	if response := e.upload("operator", attrDocs, nil); response.Imported != len(attrDocs) {
		t.Fatalf("import: %+v", response.Items)
	}

	for _, c := range []struct {
		filter url.Values
		want   []string
	}{
		{url.Values{"service": {"mysql"}}, []string{"f/mysql-prod.md", "f/mysql-test.md"}},
		{url.Values{"service": {"mysql"}, "environment": {"生产"}}, []string{"f/mysql-prod.md"}},
		{url.Values{"owner": {"缓存组"}}, []string{"f/redis-prod.md"}},
		{url.Values{"verified_after": {"2026-06-01"}}, []string{"f/mysql-prod.md"}},
		{url.Values{"service": {"MySQL"}}, []string{}},
		{url.Values{"service": {"mysql"}, "verified_after": {"2026-03-01"}}, []string{"f/mysql-prod.md", "f/mysql-test.md"}},
	} {
		params, want := c.filter.Encode(), c.want
		if got := e.listPaths(params); !reflect.DeepEqual(got, want) {
			t.Errorf("list %s = %v, want %v", params, got, want)
		}
		search, _ := e.search(q("gateway") + "&" + params)
		if got := sortedPaths(searchDocs(search)); !reflect.DeepEqual(got, want) || search.Total != len(want) {
			t.Errorf("search %s = %v (total %d), want %v", params, got, search.Total, want)
		}
	}
	for _, target := range []string{"/api/v1/knowledge/documents?verified_after=2026-1-1", "/api/v1/knowledge/search?q=gateway&verified_after=yesterday"} {
		rec := e.do("viewer", http.MethodGet, target, nil, "")
		if code, _ := errorOf(t, rec); rec.Code != http.StatusBadRequest || code != "knowledge.invalid_verified" {
			t.Fatalf("%s: %d %s", target, rec.Code, code)
		}
	}

	rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/facets", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("facets: %d %s", rec.Code, rec.Body.String())
	}
	var facets map[string][]facetValue
	decode(t, rec, &facets)
	want := map[string][]facetValue{
		"service":     {{"mysql", 2}, {"kafka", 1}, {"redis", 1}},
		"environment": {{"生产", 2}, {"测试", 1}},
		"owner":       {{"数据库组", 2}, {"缓存组", 1}},
	}
	if !reflect.DeepEqual(facets, want) {
		t.Fatalf("facets = %v, want %v", facets, want)
	}
}

func searchDocs(r searchResponse) []Document {
	docs := make([]Document, len(r.Items))
	for i, item := range r.Items {
		docs[i] = item.Document
	}
	return docs
}

// Both routes of hybrid search apply the filters while picking candidates: a filtered search
// returns only matching documents, the vector route included.
func TestHybridSearchFiltersBothRoutes(t *testing.T) {
	e := newVectorEnv(t)
	e.module.vectorOnlyMinSimilarity = 0
	response := e.upload("operator", sampleDocs, nil)
	var mysqlID int64
	for _, item := range response.Items {
		if item.Document != nil && item.Document.Path == "runbooks/mysql-connections-exhausted.md" {
			mysqlID = item.Document.ID
		}
	}
	if mysqlID == 0 {
		t.Fatalf("import: %+v", response.Items)
	}
	if rec := e.patchDocument("operator", mysqlID, `{"service":"mysql","environment":"生产"}`); rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}
	e.indexAll()

	const query = "数据库会话被占满"
	all := e.hybrid(q(query))
	others := 0
	for _, item := range all.Items {
		if item.Document.Service != "mysql" {
			others++
		}
	}
	if !all.Semantic.Used || others == 0 {
		t.Fatalf("unfiltered: %+v %+v", all.Semantic, all.Items)
	}

	filtered := e.hybrid(q(query) + "&service=mysql")
	if !filtered.Semantic.Used || len(filtered.Items) == 0 || filtered.Total != len(filtered.Items) {
		t.Fatalf("filtered: %+v %+v", filtered.Semantic, filtered.Items)
	}
	for _, item := range filtered.Items {
		if item.Document.Service != "mysql" {
			t.Fatalf("filtered search returned %s (service %q)", item.Document.Path, item.Document.Service)
		}
	}
	if via := filtered.via("runbooks/mysql-connections-exhausted.md"); !strings.Contains(via, "vector") {
		t.Fatalf("the vector route did not find the matching document: %q", via)
	}

	if none := e.hybrid(q(query) + "&service=mysql&environment=" + url.QueryEscape("测试")); none.Total != 0 || len(none.Items) != 0 {
		t.Fatalf("no document matches: %+v", none.Items)
	}
}
