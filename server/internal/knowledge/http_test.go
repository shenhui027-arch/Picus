package knowledge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/text/encoding/simplifiedchinese"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/testdb"
)

var testDatabase = testdb.New("knowledge")

// testEnv is the real router over a real database, with a signed-in session per role.
type testEnv struct {
	t        *testing.T
	pool     *pgxpool.Pool
	handler  http.Handler
	module   *Module
	sessions map[string]*http.Cookie
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	pool := testDatabase.Pool(t)
	if _, err := pool.Exec(ctx, `TRUNCATE knowledge_chunks, knowledge_documents, sessions, audit_log, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	password := hex.EncodeToString(buf)
	authService := auth.NewService(pool)
	if err := authService.Bootstrap(ctx, password); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"operator", "viewer"} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, $2, $1)`, role, string(hash)); err != nil {
			t.Fatal(err)
		}
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Server: config.Server{SiteName: "测试站点", Timezone: "Asia/Shanghai"}, DataDir: t.TempDir()}
	env := &testEnv{t: t, pool: pool, sessions: map[string]*http.Cookie{}}
	env.module = New(pool, authService, cfg, log)
	env.module.parser = testParser(t, "parse", log)
	env.handler = httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, pool.Ping, env.module)
	for _, user := range []string{"admin", "operator", "viewer"} {
		body, _ := json.Marshal(map[string]string{"username": user, "password": password})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		env.handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("login %s: %d %s", user, recorder.Code, recorder.Body.String())
		}
		env.sessions[user] = recorder.Result().Cookies()[0]
	}
	return env
}

// do sends a request as the given user ("" for no session).
func (e *testEnv) do(user, method, target string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	e.t.Helper()
	request := httptest.NewRequest(method, target, body)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if user != "" {
		request.AddCookie(e.sessions[user])
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	return recorder
}

type testFile struct {
	path string
	data string
}

func TestDocumentSectionPages(t *testing.T) {
	env := newTestEnv(t)
	first, long, last := "开头😀", strings.Repeat("正文甲😀", 4000), "结尾"
	doc, _, err := env.module.store.save(t.Context(), newDocument{
		title: "分页", docType: "runbook", format: "markdown", path: "pages.md", body: first + long + last,
		sha256: strings.Repeat("a", 64), original: []byte(first + long + last), updatedAt: time.Now(), importedBy: "operator",
		chunks: []chunk{
			{section: 1, heading: "开头", content: first},
			{section: 2, content: "别的节"},
			{section: 1, heading: "正文", content: long},
			{section: 1, heading: "结尾", content: last},
			{section: -1, content: "独立页"},
			{section: -1, content: "下一页"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "aaaaaaaaaaaa." + strconv.Itoa(chunkerVersion); doc.Version != want {
		t.Fatalf("version = %q, want %q", doc.Version, want)
	}
	route := "/api/v1/knowledge/documents/" + itoa(doc.ID) + "/section?"
	get := func(q url.Values) documentSection {
		t.Helper()
		rec := env.do("viewer", http.MethodGet, route+q.Encode(), nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("section %v: %d %s", q, rec.Code, rec.Body.String())
		}
		var out documentSection
		decode(t, rec, &out)
		return out
	}
	q := url.Values{"ordinal": {"2"}, "version": {doc.Version}, "max_bytes": {"65536"}}
	out := get(q)
	want := first + sectionSeparator + long + sectionSeparator + last
	if out.Content != want || out.Heading != "开头" || out.Section != 1 || out.SectionRunes != utf8.RuneCountInString(want) ||
		out.ReturnedBytes != len(want) || out.Truncated || out.NextFrom != nil || out.NextOffset != nil || out.Document.Version != doc.Version {
		t.Fatalf("whole section: heading=%q, runes=%d, bytes=%d, next=%v", out.Heading, out.SectionRunes, out.ReturnedBytes, out.NextFrom)
	}
	q.Set("max_bytes", strconv.Itoa(len(first)))
	out = get(q)
	if out.Content != first || !out.Truncated || out.NextFrom == nil || *out.NextFrom != 2 || out.NextOffset == nil || *out.NextOffset != 0 {
		t.Fatalf("chunk boundary: %+v", out)
	}
	q.Set("from", "2")
	q.Set("max_bytes", "4096")
	out = get(q)
	if out.Heading != "正文" || out.NextFrom == nil || *out.NextFrom != 2 || out.NextOffset == nil || *out.NextOffset == 0 || !utf8.ValidString(out.Content) {
		t.Fatal("long chunk did not return an offset")
	}
	var joined strings.Builder
	joined.WriteString(first)
	for pages := 0; ; pages++ {
		if pages > 100 || out.Content == "" || out.ReturnedBytes != len(out.Content) || out.ReturnedBytes > 4096 || !utf8.ValidString(out.Content) {
			t.Fatal("section paging made no progress or split a rune")
		}
		joined.WriteString(out.Content)
		if !out.Truncated {
			if out.NextFrom != nil || out.NextOffset != nil {
				t.Fatal("finished page retained its continuation")
			}
			break
		}
		q.Set("from", strconv.Itoa(*out.NextFrom))
		q.Set("offset", strconv.Itoa(*out.NextOffset))
		out = get(q)
	}
	if joined.String() != want {
		t.Fatal("paging lost or repeated content")
	}
	for _, c := range []struct {
		query, code string
		status      int
	}{
		{"ordinal=2&max_bytes=4096&version=bbbbbbbbbbbb.3", "knowledge.document_changed", http.StatusConflict},
		{"ordinal=99&max_bytes=4096", "knowledge.chunk_not_found", http.StatusNotFound},
		{"ordinal=2&from=1&max_bytes=4096", "knowledge.invalid_from", http.StatusBadRequest},
		{"ordinal=2&from=2147483648&max_bytes=4096", "knowledge.invalid_from", http.StatusBadRequest},
		{"ordinal=2&from=0&offset=7&max_bytes=4096", "knowledge.invalid_from", http.StatusBadRequest},
		{"ordinal=2&offset=99999&max_bytes=4096", "knowledge.invalid_from", http.StatusBadRequest},
		{"ordinal=2&max_bytes=0", "knowledge.invalid_max_bytes", http.StatusBadRequest},
		{"ordinal=2&max_bytes=7", "knowledge.invalid_max_bytes", http.StatusBadRequest},
		{"ordinal=2", "knowledge.invalid_max_bytes", http.StatusBadRequest},
	} {
		rec := env.do("viewer", http.MethodGet, route+c.query, nil, "")
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: %d %s", c.query, rec.Code, rec.Body.String())
		}
	}
	out = get(url.Values{"ordinal": {"4"}, "max_bytes": {"4096"}})
	if out.Content != "独立页" || out.SectionRunes != 3 || out.Truncated {
		t.Fatalf("unsectioned chunk: %+v", out)
	}
}

func multipartBody(t *testing.T, files []testFile, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	for _, f := range files {
		part, err := writer.CreateFormFile("files", f.path[strings.LastIndex(f.path, "/")+1:])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte(f.data))
		_ = writer.WriteField("paths", f.path)
	}
	_ = writer.Close()
	return &buf, writer.FormDataContentType()
}

type importResponse struct {
	Items []struct {
		File     string    `json:"file"`
		OK       bool      `json:"ok"`
		Replaced *bool     `json:"replaced"`
		Document *Document `json:"document"`
		Error    string    `json:"error"`
	} `json:"items"`
	Imported int `json:"imported"`
	Failed   int `json:"failed"`
}

func (e *testEnv) upload(user string, files []testFile, fields map[string]string) importResponse {
	e.t.Helper()
	body, contentType := multipartBody(e.t, files, fields)
	recorder := e.do(user, http.MethodPost, "/api/v1/knowledge/documents", body, contentType)
	if recorder.Code != http.StatusOK {
		e.t.Fatalf("import: %d %s", recorder.Code, recorder.Body.String())
	}
	var response importResponse
	decode(e.t, recorder, &response)
	return response
}

func decode(t *testing.T, recorder *httptest.ResponseRecorder, into any) {
	t.Helper()
	if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
		t.Fatalf("decode %q: %v", recorder.Body.String(), err)
	}
}

type searchResponse struct {
	Items []struct {
		Document          Document     `json:"document"`
		Chunk             ChunkRef     `json:"chunk"`
		Snippet           string       `json:"snippet"`
		Section           *SectionBody `json:"section_body"`
		Highlights        []span       `json:"highlights"`
		TitleHighlights   []span       `json:"title_highlights"`
		HeadingHighlights []span       `json:"heading_highlights"`
		MoreHits          int          `json:"more_hits"`
		Score             float32      `json:"score"`
	} `json:"items"`
	Total    int            `json:"total"`
	Facets   map[string]int `json:"facets"`
	Match    string         `json:"match"`
	Terms    []string       `json:"terms"`
	TookMS   int            `json:"took_ms"`
	Semantic semanticInfo   `json:"semantic"`
}

func (e *testEnv) search(params string) (searchResponse, *httptest.ResponseRecorder) {
	e.t.Helper()
	recorder := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+params, nil, "")
	if recorder.Code != http.StatusOK {
		e.t.Fatalf("search %s: %d %s", params, recorder.Code, recorder.Body.String())
	}
	var response searchResponse
	decode(e.t, recorder, &response)
	return response, recorder
}

func q(query string) string { return "q=" + url.QueryEscape(query) }

var sampleDocs = []testFile{
	{"runbooks/mysql-connections-exhausted.md", `---
title: MySQL 连接数打满的排查与处置
type: runbook
owner: 数据库组
updated: 2026-10-20
---
# MySQL 连接数打满

## 1. 现象

应用日志大量出现 Too many connections，监控上的连接数打满，接近 max_connections 上限。

## 2. 先判断是谁占住了连接

` + "```sql\nSHOW FULL PROCESSLIST;\n```" + `

如果是慢查询占住了连接，先 KILL 掉长事务，再排查业务。

## 3. 参数

| 参数 | 建议值 |
|---|---|
| max_connections | 2000 |
| wait_timeout | 600 |
`},
	{"sop/linux-disk-full.md", `---
type: SOP
owner: 平台组
---
# Linux 磁盘写满处置

磁盘使用率超过 90% 时按本流程排查。

## 定位大文件

` + "```bash\ndf -h\ndu -sh /var/log/* | sort -h\n```" + `

日志目录 /var/log 往往是元凶；inode 耗尽时 df -i 能看出来。旧版独有词只在第一版里。
`},
	{"cases/2026-08-redis-memory.md", `---
updated: 2025-01-01
---
# Redis 内存告警复盘

## 经过

凌晨 Redis内存使用率持续升高，先看实例内存redis-cli info memory 的输出，排查到大 key。

## 改进

设置 maxmemory 和淘汰策略。
`},
	{"k8s-handbook.md", `# Kubernetes 运维手册

## 节点 NotReady

节点状态 NotReady 时排查 kubelet 日志，确认节点 10.0.0.1 与 API Server 的网络。
`},
}

func TestSearchFindsChineseAndIdentifiers(t *testing.T) {
	env := newTestEnv(t)
	imported := env.upload("operator", sampleDocs, nil)
	if imported.Imported != 4 || imported.Failed != 0 {
		t.Fatalf("import: %+v", imported)
	}
	types := map[string]string{}
	for _, item := range imported.Items {
		types[item.File] = item.Document.Type
	}
	if types["runbooks/mysql-connections-exhausted.md"] != "runbook" || types["sop/linux-disk-full.md"] != "sop" ||
		types["cases/2026-08-redis-memory.md"] != "case" || types["k8s-handbook.md"] != "manual" {
		t.Fatalf("types %v", types)
	}

	cases := []struct {
		query, wantPath string
		wantCut         string // what the first snippet highlight cuts out
	}{
		{"连接数", "runbooks/mysql-connections-exhausted.md", "连接数"},
		{"磁盘", "sop/linux-disk-full.md", "磁盘"},
		{"max_connections", "runbooks/mysql-connections-exhausted.md", "max_connections"},
		{"max_conn", "runbooks/mysql-connections-exhausted.md", "max_conn"},
		{"KILL", "runbooks/mysql-connections-exhausted.md", "KILL"},
		{"notready", "k8s-handbook.md", "NotReady"},
		{"10.0.0.1", "k8s-handbook.md", "10.0.0.1"},
		{"/var/log", "sop/linux-disk-full.md", "var"},
		{"Redis内存", "cases/2026-08-redis-memory.md", "Redis内存"},
		{"内存redis", "cases/2026-08-redis-memory.md", "内存redis"},
		{"ＭＡＸＭＥＭＯＲＹ", "cases/2026-08-redis-memory.md", "maxmemory"},
	}
	for _, c := range cases {
		response, _ := env.search(q(c.query))
		if len(response.Items) == 0 || response.Items[0].Document.Path != c.wantPath {
			t.Errorf("%q: want %s first, got %+v", c.query, c.wantPath, response.Items)
			continue
		}
		hit := response.Items[0]
		cuts := cut(hit.Snippet, hit.Highlights)
		if !containsFold(cuts, c.wantCut) {
			t.Errorf("%q: highlights %v in %q", c.query, cuts, hit.Snippet)
		}
	}

	// A single character finds every document holding it.
	if response, _ := env.search(q("磁")); response.Total != 1 || response.Items[0].Document.Path != "sop/linux-disk-full.md" {
		t.Errorf("single character: %+v", response)
	}

	// The combined query: all keywords, highlights in title and snippet, section of the chunk.
	response, _ := env.search(q("MySQL 连接数 打满"))
	if response.Match != "all" || response.Total != 1 || strings.Join(response.Terms, ",") != "mysql,连接数,打满" {
		t.Fatalf("combined: %+v", response)
	}
	hit := response.Items[0]
	if got := cut(hit.Document.Title, hit.TitleHighlights); strings.Join(got, ",") != "MySQL,连接数打满" {
		t.Errorf("title highlights %v", got)
	}
	if hit.Document.Owner != "数据库组" || hit.Document.Title != "MySQL 连接数打满的排查与处置" || hit.Document.UpdatedAt.Format("2006-01-02T15:04:05Z07:00") != "2026-10-20T00:00:00+08:00" {
		t.Errorf("document %+v", hit.Document)
	}

	response, _ = env.search(q("SHOW FULL PROCESSLIST"))
	if c := response.Items[0].Chunk; c.Heading != "2. 先判断是谁占住了连接" || c.Section != 2 {
		t.Errorf("chunk %+v", c)
	}
	if response.Items[0].MoreHits != 0 {
		t.Errorf("more_hits %d, want 0", response.Items[0].MoreHits)
	}
	// max_connections is in two sections of the runbook.
	response, _ = env.search(q("max_connections"))
	if response.Items[0].MoreHits != 1 {
		t.Errorf("more_hits %d, want 1", response.Items[0].MoreHits)
	}
	response, _ = env.search(q("先判断"))
	if got := cut(response.Items[0].Chunk.Heading, response.Items[0].HeadingHighlights); strings.Join(got, ",") != "先判断" {
		t.Errorf("heading highlights %v", got)
	}

	// Every document mentions 排查: facets, type filter and paging.
	response, _ = env.search(q("排查") + "&type=case")
	if response.Total != 1 || len(response.Items) != 1 || response.Items[0].Document.Type != "case" {
		t.Errorf("type filter: %+v", response)
	}
	if want := map[string]int{"sop": 1, "runbook": 1, "case": 1, "manual": 1}; !equalCounts(response.Facets, want) {
		t.Errorf("facets %v", response.Facets)
	}
	seen := map[string]bool{}
	for page := 1; page <= 3; page++ {
		response, _ = env.search(q("排查") + "&page_size=2&page=" + string(rune('0'+page)))
		if response.Total != 4 || (page < 3 && len(response.Items) != 2) || (page == 3 && len(response.Items) != 0) {
			t.Fatalf("page %d: total %d, %d items", page, response.Total, len(response.Items))
		}
		for _, item := range response.Items {
			seen[item.Document.Path] = true
		}
	}
	if len(seen) != 4 {
		t.Errorf("paging returned %d distinct documents", len(seen))
	}

	// No document has both keywords: fall back to any.
	response, _ = env.search(q("磁盘 Redis"))
	if response.Match != "any" || response.Total != 2 {
		t.Errorf("any: %+v", response)
	}
	response, recorder := env.search(q("完全不存在的说法"))
	if response.Total != 0 || !strings.Contains(recorder.Body.String(), `"items":[]`) || response.Match != "all" {
		t.Errorf("no hit: %s", recorder.Body.String())
	}

	// No embedding model: keyword search says so on every response.
	response, _ = env.search(q("磁盘"))
	if response.Semantic.State != "off" || response.Semantic.Used || response.Semantic.Reason != "not_configured" {
		t.Errorf("no embedding model: %+v", response.Semantic)
	}

	for _, bad := range []string{"q=", q("，。！"), q("磁盘") + "&type=wiki", q("磁盘") + "&page=0"} {
		if recorder := env.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+bad, nil, ""); recorder.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, recorder.Code)
		}
	}
}

func TestSearchReturnsTheSectionAroundTheBestChunk(t *testing.T) {
	env := newTestEnv(t)
	parts := []string{
		"首段😀" + strings.Repeat("甲", 440) + "。",
		strings.Repeat("乙", 220) + "专用检索标记" + strings.Repeat("乙", 220) + "。",
		"末段" + strings.Repeat("丙", 440) + "。",
	}
	imported := env.upload("operator", []testFile{{"runbooks/whole-section.md", "# 排查步骤\n\n" + strings.Join(parts, "\n\n")}}, nil)
	if imported.Imported != 1 || imported.Failed != 0 {
		t.Fatalf("import: %+v", imported)
	}
	id := imported.Items[0].Document.ID
	recorder := env.do("viewer", http.MethodGet, "/api/v1/knowledge/documents/"+strconv.FormatInt(id, 10), nil, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("document: %d %s", recorder.Code, recorder.Body.String())
	}
	var detail struct {
		Sections []Section `json:"sections"`
	}
	decode(t, recorder, &detail)
	if len(detail.Sections) != 3 {
		t.Fatalf("want three chunks of one section, got %+v", detail.Sections)
	}
	for i, c := range detail.Sections {
		if c.Section != 0 || c.Content != parts[i] {
			t.Fatalf("chunk %d: %+v", i, c)
		}
	}
	response, _ := env.search(q("专用检索标记") + "&page_size=1")
	if response.Total != 1 || len(response.Items) != 1 {
		t.Fatalf("one document must remain one result: %+v", response)
	}
	hit := response.Items[0]
	if hit.Document.ID != id || hit.Chunk.Ordinal != detail.Sections[1].Ordinal || !strings.Contains(hit.Snippet, "专用检索标记") {
		t.Fatalf("best chunk: %+v", hit)
	}
	body := hit.Section
	if body == nil || body.Content != strings.Join(parts, "\n\n") || body.Truncated || body.Chunks != 3 ||
		body.FirstOrdinal != detail.Sections[0].Ordinal || body.LastOrdinal != detail.Sections[2].Ordinal {
		t.Fatalf("whole section: %+v", body)
	}
	runes := []rune(body.Content)
	if body.HitStart < 0 || body.HitEnd < body.HitStart || body.HitEnd > len(runes) {
		t.Fatalf("hit offsets: %+v", body)
	}
	if got := string(runes[body.HitStart:body.HitEnd]); got != detail.Sections[1].Content {
		t.Fatalf("hit range = %q, want the whole second chunk", got)
	}
	if next, _ := env.search(q("专用检索标记") + "&page_size=1&page=2"); next.Total != 1 || len(next.Items) != 0 {
		t.Fatalf("second page: %+v", next)
	}
}

func TestSearchReturnsOnlyTheHitForAnUnsectionedDocument(t *testing.T) {
	env := newTestEnv(t)
	parts := []string{
		strings.Repeat("甲", 700) + "。",
		strings.Repeat("乙", 350) + "专用检索标记" + strings.Repeat("乙", 350) + "。",
	}
	imported := env.upload("operator", []testFile{{"unsectioned.txt", strings.Join(parts, "\n\n")}}, nil)
	if imported.Imported != 1 || imported.Failed != 0 {
		t.Fatalf("import: %+v", imported)
	}
	response, _ := env.search(q("专用检索标记"))
	if response.Total != 1 || len(response.Items) != 1 {
		t.Fatalf("one document must remain one result: %+v", response)
	}
	hit := response.Items[0]
	body := hit.Section
	if hit.Chunk.Section >= 0 || hit.Chunk.Ordinal != 1 || body == nil || body.Content != parts[1] || body.Chunks != 1 || body.Truncated ||
		body.HitStart != 0 || body.HitEnd != len([]rune(parts[1])) || body.FirstOrdinal != 1 || body.LastOrdinal != 1 {
		t.Fatalf("unsectioned hit = %+v, body = %+v", hit, body)
	}
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}

func equalCounts(got, want map[string]int) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestReimportReplacesDocument(t *testing.T) {
	env := newTestEnv(t)
	first := env.upload("operator", sampleDocs[1:2], nil)
	if !first.Items[0].OK || first.Items[0].Replaced == nil || *first.Items[0].Replaced {
		t.Fatalf("first import: %+v", first.Items[0])
	}
	changed := testFile{sampleDocs[1].path, strings.ReplaceAll(sampleDocs[1].data, "旧版独有词只在第一版里。", "第二版新增了清理脚本。")}
	second := env.upload("operator", []testFile{changed}, nil)
	if !second.Items[0].OK || second.Items[0].Replaced == nil || !*second.Items[0].Replaced || second.Items[0].Document.ID != first.Items[0].Document.ID {
		t.Fatalf("second import: %+v", second.Items[0])
	}
	if response, _ := env.search(q("旧版独有词")); response.Total != 0 {
		t.Errorf("old chunks still found: %+v", response)
	}
	if response, _ := env.search(q("清理脚本")); response.Total != 1 {
		t.Errorf("new chunks not found: %+v", response)
	}
	var documents, chunks int
	_ = env.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM knowledge_documents), (SELECT count(*) FROM knowledge_chunks)`).Scan(&documents, &chunks)
	if documents != 1 || chunks != second.Items[0].Document.Chunks {
		t.Errorf("%d documents, %d chunks", documents, chunks)
	}
}

func TestBadFilesDoNotStopTheBatch(t *testing.T) {
	env := newTestEnv(t)
	response := env.upload("operator", []testFile{
		{"good.txt", "纯文本也能导入。\n\n第二段。"},
		{"report.xls", "whatever"},
		{"empty.md", ""},
		{"utf16.txt", "\xFF\xFEa\x00b\x00"},
		{"bad-type.md", "---\ntype: wiki\n---\n正文"},
		{"blank.md", "---\ntitle: 只有标题\n---\n\n<!-- 注释 -->\n"},
	}, map[string]string{"owner": "值班组", "source": "Wiki 导出"})
	if response.Imported != 1 || response.Failed != 5 {
		t.Fatalf("%+v", response)
	}
	if doc := response.Items[0].Document; doc.Format != "text" || doc.Owner != "值班组" || doc.Source != "Wiki 导出" || doc.Title != "good" || doc.Type != "sop" {
		t.Errorf("good file: %+v", doc)
	}
	wantErrors := []string{"不支持的文件类型 .xls", "文件是空的", "编码无法识别", "文档类型「wiki」无法识别", "没有可检索的文字"}
	for i, want := range wantErrors {
		item := response.Items[i+1]
		if item.OK || !strings.Contains(item.Error, want) || item.Document != nil || item.Replaced != nil {
			t.Errorf("%s: %+v, want error containing %q", item.File, item, want)
		}
	}

	// A form type that is not a type is refused before any file is read.
	body, contentType := multipartBody(t, []testFile{{"x.md", "# x"}}, map[string]string{"type": "wiki"})
	if recorder := env.do("operator", http.MethodPost, "/api/v1/knowledge/documents", body, contentType); recorder.Code != http.StatusBadRequest {
		t.Errorf("bad form type: %d", recorder.Code)
	}
	body, contentType = multipartBody(t, nil, nil)
	if recorder := env.do("operator", http.MethodPost, "/api/v1/knowledge/documents", body, contentType); recorder.Code != http.StatusBadRequest {
		t.Errorf("no files: %d", recorder.Code)
	}
}

func TestPermissionsAuditAndDocumentRoutes(t *testing.T) {
	env := newTestEnv(t)
	body, contentType := multipartBody(t, sampleDocs[:1], nil)
	if recorder := env.do("viewer", http.MethodPost, "/api/v1/knowledge/documents", body, contentType); recorder.Code != http.StatusForbidden {
		t.Fatalf("viewer import: %d", recorder.Code)
	}
	if recorder := env.do("", http.MethodGet, "/api/v1/knowledge/search?q=x", nil, ""); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous search: %d", recorder.Code)
	}
	// A form posted from another site is refused even with a valid session.
	body, contentType = multipartBody(t, sampleDocs[:1], nil)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/documents", body)
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	request.AddCookie(env.sessions["admin"])
	recorder := httptest.NewRecorder()
	env.handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("cross-site import: %d", recorder.Code)
	}

	imported := env.upload("operator", sampleDocs, nil)
	doc := imported.Items[0].Document
	id := "/api/v1/knowledge/documents/" + itoa(doc.ID)

	// Detail: body without front matter, one section per chunk. The top heading has only sub-headings
	// under it, so it is in their paths rather than a chunk of its own: the third chunk is section 3.
	recorder = env.do("viewer", http.MethodGet, id, nil, "")
	var detail struct {
		Document
		Body     string    `json:"body"`
		Sections []Section `json:"sections"`
	}
	decode(t, recorder, &detail)
	if detail.Title != doc.Title || !strings.HasPrefix(detail.Body, "# MySQL 连接数打满") || len(detail.Sections) != doc.Chunks || detail.Sections[2].Section != 3 {
		t.Errorf("detail: %+v", detail)
	}
	// The original file comes back byte for byte.
	recorder = env.do("viewer", http.MethodGet, id+"/file", nil, "")
	if recorder.Body.String() != sampleDocs[0].data || recorder.Header().Get("X-Content-Type-Options") != "nosniff" ||
		recorder.Header().Get("Content-Disposition") != "attachment; filename*=UTF-8''mysql-connections-exhausted.md" ||
		!strings.HasPrefix(recorder.Header().Get("Content-Type"), "text/markdown") {
		t.Errorf("download: %v %q", recorder.Header(), recorder.Body.String())
	}
	if recorder := env.do("viewer", http.MethodGet, "/api/v1/knowledge/documents/999999", nil, ""); recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "文档不存在") {
		t.Errorf("missing document: %d %s", recorder.Code, recorder.Body.String())
	}

	// List: filter, substring match on owner, newest update first.
	var list struct {
		Items []Document `json:"items"`
		Total int        `json:"total"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/documents?q="+url.QueryEscape("数据库"), nil, ""), &list)
	if list.Total != 1 || list.Items[0].ID != doc.ID {
		t.Errorf("list by owner: %+v", list)
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/documents?type=manual", nil, ""), &list)
	if list.Total != 1 || list.Items[0].Path != "k8s-handbook.md" {
		t.Errorf("list by type: %+v", list)
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/documents?page_size=2", nil, ""), &list)
	if list.Total != 4 || len(list.Items) != 2 || list.Items[0].UpdatedAt.Before(list.Items[1].UpdatedAt) {
		t.Errorf("list page: %+v", list)
	}

	// Stats.
	var stats struct {
		Documents      int            `json:"documents"`
		ByType         map[string]int `json:"by_type"`
		BySource       sourceCounts   `json:"by_source"`
		AddedThisWeek  int            `json:"added_this_week"`
		Chunks         int            `json:"chunks"`
		NeedsReview    int            `json:"needs_review"`
		LastImportedAt *string        `json:"last_imported_at"`
		Days           int            `json:"days"`
		Baseline       statsCounts    `json:"baseline"`
		Daily          []dailyPoint   `json:"daily"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/stats?days=14", nil, ""), &stats)
	totalChunks := 0
	for _, item := range imported.Items {
		totalChunks += item.Document.Chunks
	}
	dailyDocs := stats.Baseline.Documents
	for _, pt := range stats.Daily {
		dailyDocs += pt.Documents
	}
	if stats.Documents != 4 || !equalCounts(stats.ByType, map[string]int{"sop": 1, "runbook": 1, "case": 1, "manual": 1}) ||
		stats.AddedThisWeek != 4 || stats.Chunks != totalChunks || stats.NeedsReview != 1 || stats.LastImportedAt == nil ||
		stats.Days != 14 || len(stats.Daily) != 14 || dailyDocs != stats.Documents ||
		stats.BySource.Manual+stats.BySource.Case+stats.BySource.Repo != stats.Documents {
		t.Errorf("stats: %+v", stats)
	}

	// Delete: admin only, audited, gone from search.
	if recorder := env.do("operator", http.MethodDelete, id, nil, ""); recorder.Code != http.StatusForbidden {
		t.Fatalf("operator delete: %d", recorder.Code)
	}
	if recorder := env.do("admin", http.MethodDelete, id, nil, ""); recorder.Code != http.StatusNoContent {
		t.Fatalf("admin delete: %d %s", recorder.Code, recorder.Body.String())
	}
	if response, _ := env.search(q("max_connections")); response.Total != 0 {
		t.Errorf("deleted document still found: %+v", response)
	}
	if recorder := env.do("admin", http.MethodDelete, id, nil, ""); recorder.Code != http.StatusNotFound {
		t.Errorf("second delete: %d", recorder.Code)
	}
	var imports, deletes int
	var deletedTarget, importer string
	ctx := context.Background()
	_ = env.pool.QueryRow(ctx, `SELECT count(*), min(actor) FROM audit_log WHERE action = 'knowledge.document.import'`).Scan(&imports, &importer)
	_ = env.pool.QueryRow(ctx, `SELECT count(*), min(target) FROM audit_log WHERE action = 'knowledge.document.delete' AND actor = 'admin'`).Scan(&deletes, &deletedTarget)
	if imports != 4 || importer != "operator" || deletes != 1 || deletedTarget != doc.Path {
		t.Errorf("audit: %d imports by %s, %d deletes of %s", imports, importer, deletes, deletedTarget)
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/stats", nil, ""), &stats)
	if stats.Documents != 3 {
		t.Errorf("stats after delete: %+v", stats)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestIdentifierSuffixesAndWrappedLines(t *testing.T) {
	env := newTestEnv(t)
	response := env.upload("operator", []testFile{
		{"mysql-params.md", "# 参数\n\n调大 innodb_buffer_pool_size，并检查 max.poll.interval.ms。\n"},
		{"wrapped.txt", "数据库变更前先做全量备份并核对校验和，变更后需要重\n启数据库服务。\n\n第一段末尾是磁\n\n盘这一段不该连成词。"},
	}, nil)
	if response.Failed != 0 {
		t.Fatalf("%+v", response)
	}
	// A PDF's pages go through the same chunking; store one directly, as the importer would.
	pages := []string{"第一页：服务出现大面积异常并且无法自动恢复时要重\n启应用并记录现场。", ""}
	if _, _, err := env.module.store.save(t.Context(), newDocument{
		title: "应急手册", docType: "manual", format: "pdf", source: "导入", path: "emergency.pdf", body: strings.Join(pages, "\n\n"),
		sha256: "x", importedBy: "operator", original: []byte("%PDF"), updatedAt: time.Now(), chunks: pageChunks(pages),
	}); err != nil {
		t.Fatal(err)
	}

	for query, want := range map[string]string{
		"buffer_pool_size": "buffer_pool_size", "buffer_pool": "buffer_pool", "pool_si": "pool_si",
		"poll.interval": "poll.interval", "interval.ms": "interval.ms",
	} {
		response, _ := env.search(q(query))
		if response.Total != 1 || !containsFold(cut(response.Items[0].Snippet, response.Items[0].Highlights), want) {
			t.Errorf("%q: %+v", query, response)
		}
	}
	// Only suffixes that start at a separator are indexed.
	if response, _ := env.search(q("uffer_pool")); response.Total != 0 {
		t.Errorf("uffer_pool should not match: %+v", response)
	}

	response2, _ := env.search(q("重启"))
	if response2.Total != 2 {
		t.Fatalf("wrapped word: %+v", response2)
	}
	for _, item := range response2.Items {
		if got := cut(item.Snippet, item.Highlights); !reflect.DeepEqual(got, []string{"重启"}) {
			t.Errorf("%s: highlights %v in %q", item.Document.Path, got, item.Snippet)
		}
		if item.Document.Path == "emergency.pdf" && item.Chunk.Heading != "第 1 页" {
			t.Errorf("pdf chunk %+v", item.Chunk)
		}
	}
	// Paragraphs separated by a blank line are not joined into one word.
	if response, _ := env.search(q("磁盘")); response.Total != 0 {
		t.Errorf("blank line joined a word: %+v", response)
	}
}

func TestBestChunkAndOtherHitsIgnoreTheTitle(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", []testFile{{"mysql-manual.md", "# MySQL 参数手册\n\n## 连接\n\nmax_connections 默认是 151。\n\n## 缓存\n\n缓冲池按内存的七成设置。\n"}}, nil)

	// One keyword in the body, the other only in the title: the AND rank of every chunk is 0
	// without the title, and the OR rank must still pick the section with the body hit.
	response, _ := env.search(q("MySQL max_connections"))
	if response.Total != 1 {
		t.Fatalf("%+v", response)
	}
	hit := response.Items[0]
	// The top heading (the title, with only sub-headings under it) is no chunk of its own, so no
	// other chunk holds a keyword.
	if hit.Chunk.Heading != "连接" || !containsFold(cut(hit.Snippet, hit.Highlights), "max_connections") || hit.MoreHits != 0 {
		t.Errorf("best chunk: %+v", hit)
	}
	// A word only in the title matches every chunk, but none of them counts as another hit.
	response, _ = env.search(q("参数手册"))
	if response.Total != 1 || response.Items[0].MoreHits != 0 {
		t.Errorf("title only: %+v", response.Items)
	}
	// The heading of the first section counts.
	response, _ = env.search(q("缓"))
	if response.Items[0].Chunk.Heading != "缓存" || response.Items[0].MoreHits != 0 {
		t.Errorf("heading and body in one chunk: %+v", response.Items)
	}
}

func TestBestChunkCoversTheMostKeywords(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", []testFile{{"mysql.md", "# 连接数打满处置\n\n## 统计\n\n按来源统计连接数，连接数按用户、连接数按主机、连接数按状态分别聚合。\n\n## 确认\n\n先确认连接数是否已经打满。\n"}}, nil)
	response, _ := env.search(q("连接数 打满"))
	if response.Total != 1 {
		t.Fatalf("%+v", response)
	}
	hit := response.Items[0]
	if got := cut(hit.Snippet, hit.Highlights); hit.Chunk.Heading != "确认" || !reflect.DeepEqual(got, []string{"连接数", "打满"}) {
		t.Errorf("best chunk %q, highlights %v in %q", hit.Chunk.Heading, got, hit.Snippet)
	}
}

func TestMarkdownBlocksDoNotJoinIntoWords(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", []testFile{{"rollback.md", "# 回滚\n\n| 指标 | 回滚阈值 |\n|---|---|\n| 连接数 | 2000 |\n\n- 第一项是备份\n- 第二项是校验\n\n变更窗口里如果核心指标持续恶化超过五分钟，就需要重\n启数据库并通知值班。\n"}}, nil)
	for _, word := range []string{"值连", "份第"} {
		if response, _ := env.search(q(word)); response.Total != 0 {
			t.Errorf("%q spans two blocks but matched: %+v", word, response.Items)
		}
	}
	response, _ := env.search(q("重启"))
	if response.Total != 1 || !containsFold(cut(response.Items[0].Snippet, response.Items[0].Highlights), "重启") {
		t.Errorf("wrapped word in a paragraph: %+v", response)
	}
}

func TestUploadNamesAndFieldsAreCheckedForEncoding(t *testing.T) {
	env := newTestEnv(t)
	gbk := func(s string) string {
		encoded, err := simplifiedchinese.GBK.NewEncoder().String(s)
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	response := env.upload("operator", []testFile{
		{gbk("运维/值班手册.md"), "# 值班\n\n交接要写清楚。"},
		{"bad-\xff\xfe.md", "# x\n\n正文"},
	}, nil)
	if response.Imported != 1 || response.Items[0].Document.Path != "运维/值班手册.md" {
		t.Fatalf("GBK name: %+v", response.Items[0])
	}
	if !strings.Contains(response.Items[1].Error, "文件名的编码无法识别") {
		t.Errorf("bad name: %+v", response.Items[1])
	}

	// A control character can only arrive in a paths value (the part header refuses one).
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, _ := writer.CreateFormFile("files", "x.md")
	_, _ = part.Write([]byte("# x\n\n正文"))
	_ = writer.WriteField("paths", "ctl\x01.md")
	_ = writer.Close()
	recorder := env.do("operator", http.MethodPost, "/api/v1/knowledge/documents", &buf, writer.FormDataContentType())
	var ctl importResponse
	decode(t, recorder, &ctl)
	if ctl.Failed != 1 || !strings.Contains(ctl.Items[0].Error, "控制字符") {
		t.Errorf("control character: %s", recorder.Body.String())
	}
	for _, fields := range []map[string]string{{"owner": gbk("运维部")}, {"source": "a\tb"}, {"owner": strings.Repeat("长", 101)}} {
		body, contentType := multipartBody(t, []testFile{{"x.md", "# x"}}, fields)
		if recorder := env.do("operator", http.MethodPost, "/api/v1/knowledge/documents", body, contentType); recorder.Code != http.StatusBadRequest {
			t.Errorf("%q: %d %s", fields, recorder.Code, recorder.Body.String())
		}
	}
}

func TestAllKeywordsMayBeInDifferentChunks(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", []testFile{
		{"apart.md", "# 消息队列手册\n\n## 1. 现象\n\n消费积压持续上涨。\n\n## 2. 背景\n\n集群有三个节点。\n\n## 3. 原因\n\n频繁 rebalance 导致暂停消费。\n"},
		{"together.md", "# 排障记录\n\n## 经过\n\n消费积压是 rebalance 反复触发造成的。\n"},
		{"one.md", "# 其它\n\n## 说明\n\n只提到消费积压。\n"},
	}, nil)
	pages := []string{"第一页说明消费积压的监控指标。", "第二页是部署拓扑。", "第三页讲 rebalance 的参数。"}
	if _, _, err := env.module.store.save(t.Context(), newDocument{
		title: "kafka-consumer-lag-手册", docType: "manual", format: "pdf", source: "导入", path: "kafka-consumer-lag-手册.pdf",
		body: strings.Join(pages, "\n\n"), sha256: "x", importedBy: "operator", original: []byte("%PDF"), updatedAt: time.Now(), chunks: pageChunks(pages),
	}); err != nil {
		t.Fatal(err)
	}

	response, _ := env.search(q("消费积压 rebalance"))
	paths := []string{}
	for _, item := range response.Items {
		paths = append(paths, item.Document.Path)
	}
	if response.Match != "all" || response.Total != 3 || paths[0] != "together.md" || !containsFold(paths, "apart.md") || !containsFold(paths, "kafka-consumer-lag-手册.pdf") {
		t.Fatalf("match %s, total %d, order %v", response.Match, response.Total, paths)
	}
	for _, item := range response.Items {
		if item.Document.Path == "kafka-consumer-lag-手册.pdf" && (item.Chunk.Heading != "第 1 页" || item.MoreHits != 1) {
			t.Errorf("pdf best chunk %+v, more_hits %d", item.Chunk, item.MoreHits)
		}
	}

	// No document holds all three: any, documents with two keywords before those with one.
	response, _ = env.search(q("消费积压 rebalance 火星"))
	if response.Match != "any" || response.Total != 4 || response.Items[3].Document.Path != "one.md" {
		t.Fatalf("any: match %s, total %d, %+v", response.Match, response.Total, response.Items)
	}

	// Every keyword is somewhere, none holds all three: only documents holding two of them stay.
	response, _ = env.search(q("rebalance 部署拓扑 集群"))
	paths = []string{}
	for _, item := range response.Items {
		paths = append(paths, item.Document.Path)
	}
	if response.Match != "any" || response.Total != 2 || !containsFold(paths, "apart.md") || !containsFold(paths, "kafka-consumer-lag-手册.pdf") {
		t.Fatalf("floor: match %s, %v", response.Match, paths)
	}
}

func TestLongChineseKeywordFallsBackToPairs(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", sampleDocs, nil)

	response, _ := env.search(q("磁盘写满了"))
	if response.Match != "fuzzy" || response.Total != 1 || response.Items[0].Document.Path != "sop/linux-disk-full.md" || len(response.Items[0].TitleHighlights) == 0 {
		t.Fatalf("fuzzy: %+v", response)
	}
	// Three characters are meant as written.
	if response, _ = env.search(q("磁盘满")); response.Total != 0 {
		t.Fatalf("short keyword: %+v", response)
	}
}

// A document with every keyword in one section comes before one that holds them in separate short
// sections, although each short section scores higher on its own.
func TestSearchPrefersKeywordsTogether(t *testing.T) {
	env := newTestEnv(t)
	filler := strings.Repeat("unrelated words fill this paragraph so it runs long. ", 40)
	imported := env.upload("operator", []testFile{
		{"scattered.md", "# Notes\n\n## Pool\n\nconnection pool\n\n## Exhausted\n\nexhausted\n"},
		{"together.md", "# Incident\n\n## What happened\n\n" + filler + "The connection pool was exhausted. " + filler + "\n"},
	}, map[string]string{"type": "runbook"})
	if imported.Imported != 2 {
		t.Fatalf("import: %+v", imported)
	}
	response, _ := env.search(q("connection pool exhausted") + "&semantic=false")
	if len(response.Items) != 2 || response.Items[0].Document.Path != "together.md" {
		t.Fatalf("want together.md first, got %+v", response.Items)
	}
}

// Pages read one after another, whatever their size, put end to end are the section byte for byte:
// the blank line between chunks is on exactly one page, never split from the chunk it precedes and
// never written twice.
func TestDocumentSectionPagesJoinAtAnySize(t *testing.T) {
	env := newTestEnv(t)
	parts := []string{"开头😀", "😀第二片甲乙", "c", "😀😀尾"}
	doc, _, err := env.module.store.save(t.Context(), newDocument{
		title: "拼接", docType: "runbook", format: "markdown", path: "join.md", body: strings.Join(parts, sectionSeparator),
		sha256: strings.Repeat("b", 64), original: []byte("x"), updatedAt: time.Now(), importedBy: "operator",
		chunks: []chunk{{section: 0, content: parts[0]}, {section: 0, content: parts[1]}, {section: 0, content: parts[2]}, {section: 0, content: parts[3]}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join(parts, sectionSeparator)
	for size := 8; size <= len(want)+2; size++ {
		q := url.Values{"ordinal": {"1"}, "version": {doc.Version}, "max_bytes": {strconv.Itoa(size)}}
		var joined strings.Builder
		for pages := 0; ; pages++ {
			rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/documents/"+itoa(doc.ID)+"/section?"+q.Encode(), nil, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("size %d: %d %s", size, rec.Code, rec.Body.String())
			}
			var out documentSection
			decode(t, rec, &out)
			if pages > 50 || out.ReturnedBytes > size || !utf8.ValidString(out.Content) || out.Content == "" && out.Truncated {
				t.Fatalf("size %d: page %d made no progress or ran over: %q", size, pages, out.Content)
			}
			joined.WriteString(out.Content)
			if !out.Truncated {
				break
			}
			q.Set("from", strconv.Itoa(*out.NextFrom))
			q.Set("offset", strconv.Itoa(*out.NextOffset))
		}
		if joined.String() != want {
			t.Fatalf("size %d: pages join to %q, want %q", size, joined.String(), want)
		}
	}
}

func TestBuildDayBucketsAndParseStatsDays(t *testing.T) {
	cases := []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 30, true},
		{"14", 14, true},
		{"90", 90, true},
		{"365", 365, true},
		{"0", 0, false},
		{"-7", 0, false},
		{"366", 0, false},
		{"abc", 0, false},
	}
	for _, tc := range cases {
		days, ok := parseStatsDays(tc.raw)
		if days != tc.days || ok != tc.ok {
			t.Errorf("parseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, days, ok, tc.days, tc.ok)
		}
	}

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	idx, starts, ends, labels := buildDayBuckets(now, loc, 14)
	if len(idx) != 14 || len(starts) != 14 || len(ends) != 14 || len(labels) != 14 {
		t.Fatalf("unexpected bucket lengths: %d %d %d %d", len(idx), len(starts), len(ends), len(labels))
	}
	if labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("labels bounds = %s..%s, want 2026-12-06..2026-12-19", labels[0], labels[13])
	}
	for i := range idx {
		if int(idx[i]) != i {
			t.Errorf("idx[%d] = %d", i, idx[i])
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d end %v and bucket %d start %v", i-1, ends[i-1], i, starts[i])
		}
	}
}
