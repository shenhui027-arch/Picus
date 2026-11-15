package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	database "picus/internal/store"
)

func TestImportsParseTwoAtATime(t *testing.T) {
	env := newTestEnv(t)
	markers := t.TempDir()
	env.module.parser = testParser(t, "slow", discardLog(), testMarkersEnv+"="+markers)
	var wg sync.WaitGroup
	codes := make([]int, 3)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, contentType := multipartBody(t, []testFile{{fmt.Sprintf("slow-%d.md", i), "# 慢\n\n正文"}}, nil)
			codes[i] = env.do("operator", http.MethodPost, "/api/v1/knowledge/documents", body, contentType).Code
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	peak := 0
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-time.After(20 * time.Millisecond):
			n, _ := filepath.Glob(filepath.Join(markers, "*.run"))
			peak = max(peak, len(n))
		}
	}
	if peak != maxConcurrentImports || codes[0] != http.StatusOK || codes[1] != http.StatusOK || codes[2] != http.StatusOK {
		t.Fatalf("peak %d parses at once, codes %v", peak, codes)
	}
}

func TestCancelledImportStopsAtTheCurrentFile(t *testing.T) {
	env := newTestEnv(t)
	markers := t.TempDir()
	env.module.parser = testParser(t, "slow", discardLog(), testMarkersEnv+"="+markers)
	var files []testFile
	for i := range 4 {
		files = append(files, testFile{fmt.Sprintf("c-%d.md", i), "# 取消\n\n正文"})
	}
	body, contentType := multipartBody(t, files, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/documents", body).WithContext(ctx)
	request.Header.Set("Content-Type", contentType)
	request.AddCookie(env.sessions["operator"])
	started := time.Now()
	env.handler.ServeHTTP(httptest.NewRecorder(), request)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("handler took %v after the cancel", elapsed)
	}
	log, _ := os.ReadFile(filepath.Join(markers, "started.log"))
	var documents int
	_ = env.pool.QueryRow(context.Background(), `SELECT count(*) FROM knowledge_documents`).Scan(&documents)
	if workers := strings.Count(string(log), "\n"); workers != 1 || documents != 0 {
		t.Errorf("%d workers started, %d documents stored", workers, documents)
	}
}

func TestLongTitlesAreCut(t *testing.T) {
	env := newTestEnv(t)
	long := strings.Repeat("长", 300)
	response := env.upload("operator", []testFile{
		{"front.md", "---\ntitle: " + long + "\n---\n## " + strings.Repeat("节", 300) + "\n\n正文"},
		{"h1.md", "# " + long + "\n\n正文"},
		{strings.Repeat("名", 250) + ".txt", "正文"},
	}, nil)
	for _, item := range response.Items {
		if !item.OK || utf8.RuneCountInString(item.Document.Title) != maxTitleRunes {
			t.Errorf("%.10s: %+v", item.File, item)
		}
	}
	recorder := env.do("viewer", http.MethodGet, fmt.Sprintf("/api/v1/knowledge/documents/%d", response.Items[0].Document.ID), nil, "")
	var detail struct {
		Sections []Section `json:"sections"`
	}
	decode(t, recorder, &detail)
	if utf8.RuneCountInString(detail.Sections[0].Heading) != maxTitleRunes {
		t.Errorf("heading of %d runes", utf8.RuneCountInString(detail.Sections[0].Heading))
	}
}

func TestWordsAcrossChunkBoundariesAreFound(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", []testFile{
		// A section longer than a chunk, cut inside a word and inside a path.
		{"long-section.md", "# 长节\n\n" + strings.Repeat("填", 1499) + "重启数据库。\n\n" + strings.Repeat("充", 1497) + "/var/log 结束。"},
		// Plain text cut inside a word.
		{"long.txt", strings.Repeat("填", 799) + "回滚服务。"},
	}, nil)
	pages := []string{"第一页最后需要扩", "容集群，配置在 /etc", "/nginx 下。"}
	if _, _, err := env.module.store.save(t.Context(), newDocument{
		title: "分页", docType: "manual", format: "pdf", source: "导入", path: "pages.pdf", body: strings.Join(pages, "\n\n"),
		sha256: "x", importedBy: "operator", original: []byte("%PDF"), updatedAt: time.Now(), chunks: pageChunks(pages),
	}); err != nil {
		t.Fatal(err)
	}
	for query, path := range map[string]string{
		"重启": "long-section.md", "/var/log": "long-section.md", "回滚": "long.txt", "扩容": "pages.pdf", "/etc/nginx": "pages.pdf",
	} {
		if response, _ := env.search(q(query)); response.Total != 1 || response.Items[0].Document.Path != path {
			t.Errorf("%q: %+v", query, response)
		}
	}
	// The look-ahead does not join what the text keeps apart: a blank line between paragraphs.
	env.upload("operator", []testFile{{"apart.txt", strings.Repeat("段", 790) + "末尾是磁\n\n盘开头的另一段。"}}, nil)
	if response, _ := env.search(q("磁盘")); response.Total != 0 {
		t.Errorf("joined across a blank line: %+v", response)
	}
}

func TestIgnoredKeywordsAreCounted(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", sampleDocs[:1], nil)
	for query, want := range map[string]float64{"a b c d e f g h i": 1, "MySQL": 0} {
		recorder := env.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+q(query), nil, "")
		var body map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &body)
		if body["ignored_keywords"] != want {
			t.Errorf("%q: ignored_keywords %v", query, body["ignored_keywords"])
		}
	}
}

func TestImportAndReplaceAreAudited(t *testing.T) {
	env := newTestEnv(t)
	first, second := "# 一\n\n第一版", "# 一\n\n第二版"
	env.upload("operator", []testFile{{"audit.md", first}}, nil)
	env.upload("admin", []testFile{{"audit.md", second}}, nil)
	rows, err := env.pool.Query(context.Background(), `SELECT actor, action, target FROM audit_log WHERE action LIKE 'knowledge.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var actor, action, target string
		_ = rows.Scan(&actor, &action, &target)
		got = append(got, actor+" "+action+" "+target)
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	want := []string{
		"operator knowledge.document.import audit.md sha256=" + sum(first),
		"admin knowledge.document.replace audit.md sha256=" + sum(second),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMigrationsNeedNoVectorExtension(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	const name = "picus_knowledge_novector"
	_, _ = env.pool.Exec(ctx, `DROP DATABASE IF EXISTS `+name)
	if _, err := env.pool.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	defer env.pool.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	u, _ := url.Parse(os.Getenv("PICUS_TEST_DATABASE_URL"))
	u.Path = "/" + name
	pool, err := database.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var extensions, tables int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM pg_extension WHERE extname = 'vector'`).Scan(&extensions)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name LIKE 'knowledge_%'`).Scan(&tables)
	// documents, chunks, links, repositories, the two symbol tables, the three vector tables, the
	// installation's export origin and the import jobs, all without the extension
	if extensions != 0 || tables != 11 {
		t.Errorf("vector extension installed %d times, %d knowledge tables", extensions, tables)
	}
}
