package knowledge

// The vector pipeline end to end, against a deterministic stand-in embedding service
// (llmtest.FakeEmbeddings). It proves storage, freshness, deletion, fusion and honest reporting;
// it says nothing about retrieval quality, since the stand-in only knows letters.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/jobs"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

type fakeModels struct {
	mu     sync.Mutex
	cfg    llm.EmbeddingConfig
	err    error
	rerank *llm.RerankConfig
	old    map[int64]llm.EmbeddingConfig // by model id, for spaces of earlier models
}

func (f *fakeModels) Embedding(context.Context) (llm.EmbeddingConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, f.err
}

func (f *fakeModels) EmbeddingHost(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg.Host, nil
}

func (f *fakeModels) EmbeddingModel(_ context.Context, id int64, _ int) (llm.EmbeddingConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if cfg, ok := f.old[id]; ok {
		return cfg, nil
	}
	return llm.EmbeddingConfig{}, llm.ErrNoModel
}

func (f *fakeModels) Rerank(context.Context) (llm.RerankConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rerank == nil {
		return llm.RerankConfig{}, llm.ErrNoModel
	}
	return *f.rerank, nil
}

// use makes model (served by fake) the embedding default, as model id id.
func (f *fakeModels) use(fake *llmtest.FakeEmbeddings, id int64, model string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cfg := llm.EmbeddingConfig{ModelID: id, Model: model, Host: strings.TrimPrefix(fake.Server.URL, "http://"),
		MaxInputTokens: llm.DefaultMaxInputTokens, Embedder: llm.NewOpenAIEmbedder(fake.BaseURL(), model, "", 0)}
	if f.old == nil {
		f.old = map[int64]llm.EmbeddingConfig{}
	}
	f.old[id] = cfg
	f.cfg, f.err = cfg, nil
}

type vectorEnv struct {
	*testEnv
	fake   *llmtest.FakeEmbeddings
	models *fakeModels
}

func newVectorEnv(t *testing.T) *vectorEnv {
	env := newTestEnv(t)
	ctx := t.Context()
	cleanup := func() {
		_, _ = env.pool.Exec(context.Background(), `TRUNCATE knowledge_embedding_spaces, knowledge_repos, jobs CASCADE`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if support := env.module.DetectVector(ctx); !support.Available {
		t.Skipf("pgvector not available: %s", support.Reason)
	}
	e := &vectorEnv{testEnv: env, fake: llmtest.NewFakeEmbeddings(t, 32), models: &fakeModels{}}
	e.models.use(e.fake, 1, "fake-embed")
	env.module.UseEmbeddings(e.models, jobs.New(env.pool, discardLog()), IndexConfig{Batch: 4, Concurrency: 1})
	return e
}

// indexAll runs rounds until nothing is pending, as the job queue would, index builds included.
func (e *vectorEnv) indexAll() {
	e.t.Helper()
	for range 200 {
		more, err := e.module.indexRound(e.t.Context())
		if err != nil {
			e.t.Fatal(err)
		}
		e.buildIndexes()
		if !more {
			return
		}
	}
	e.t.Fatal("indexing did not finish")
}

// buildIndexes runs the queued index builds the way the job queue would (the tests start no queue).
func (e *vectorEnv) buildIndexes() {
	e.t.Helper()
	ctx := e.t.Context()
	for range 10 {
		var id, space int64
		err := e.pool.QueryRow(ctx, `SELECT id, (args ->> 'space_id')::bigint FROM jobs WHERE kind = $1 ORDER BY id LIMIT 1`,
			(vectorIndexArgs{}).Kind()).Scan(&id, &space)
		if err != nil {
			return // none queued
		}
		if err := (vectorIndexWorker{m: e.module}).Work(ctx, &jobs.Job[vectorIndexArgs]{Args: vectorIndexArgs{SpaceID: space}}); err != nil {
			e.t.Fatalf("index build: %v", err)
		}
		if _, err := e.pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, id); err != nil {
			e.t.Fatal(err)
		}
	}
}

// inputBounds is the token upper bound of each chunk's embedding input, smallest first.
func (e *vectorEnv) inputBounds() []int {
	e.t.Helper()
	rows, err := e.pool.Query(e.t.Context(), `SELECT d.title, c.heading_path, c.content FROM knowledge_chunks c
		JOIN knowledge_documents d ON d.id = c.document_id WHERE c.embed_key IS NOT NULL`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var bounds []int
	for rows.Next() {
		var title, heading, content string
		if err := rows.Scan(&title, &heading, &content); err != nil {
			e.t.Fatal(err)
		}
		bounds = append(bounds, tokenUpperBound(embedInput(title, heading, content)))
	}
	slices.Sort(bounds)
	return bounds
}

func (e *vectorEnv) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// orphans counts vectors no chunk refers to; deletion must leave none behind.
func (e *vectorEnv) orphans() int {
	return e.count(`SELECT count(*) FROM knowledge_embeddings v WHERE NOT EXISTS (SELECT 1 FROM knowledge_chunks c WHERE c.embed_key = v.embed_key)`)
}

type hybridResponse struct {
	Items []struct {
		Document   Document `json:"document"`
		Chunk      ChunkRef `json:"chunk"`
		Highlights []span   `json:"highlights"`
		Via        []string `json:"via"`
	} `json:"items"`
	Total    int          `json:"total"`
	Match    string       `json:"match"`
	Terms    []string     `json:"terms"`
	Semantic semanticInfo `json:"semantic"`
}

func (e *vectorEnv) hybrid(params string) hybridResponse {
	e.t.Helper()
	e.module.searchStatus.Store(nil) // the status is cached for 10 s; tests change it between searches
	rec := e.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+params, nil, "")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("search %s: %d %s", params, rec.Code, rec.Body.String())
	}
	var out hybridResponse
	decode(e.t, rec, &out)
	return out
}

func (r hybridResponse) via(path string) string {
	for _, item := range r.Items {
		if item.Document.Path == path {
			return strings.Join(item.Via, "+")
		}
	}
	return ""
}

func (e *vectorEnv) action(name, body string) int {
	e.t.Helper()
	rec := e.do("admin", http.MethodPost, "/api/v1/knowledge/index/"+name, strings.NewReader(body), "application/json")
	return rec.Code
}

func (e *vectorEnv) space(state string) embeddingSpace {
	e.t.Helper()
	spaces, err := e.module.loadSpaces(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, sp := range spaces {
		if sp.State == state {
			return sp
		}
	}
	e.t.Fatalf("no %s space in %+v", state, spaces)
	return embeddingSpace{}
}

// Every way content changes is found from the content itself: new, changed, retitled, deleted,
// a case saved again, and chunks cut again by newer rules. Only what changed is sent, and what was
// deleted leaves no vector behind.
func TestVectorsFollowTheContent(t *testing.T) {
	e := newVectorEnv(t)
	ctx := t.Context()
	e.upload("operator", sampleDocs, nil)
	e.indexAll()
	keys := e.count(`SELECT count(DISTINCT embed_key) FROM knowledge_chunks WHERE embed_key IS NOT NULL`)
	if got := e.count(`SELECT count(*) FROM knowledge_embeddings`); keys == 0 || got != keys {
		t.Fatalf("%d vectors for %d keys", got, keys)
	}

	e.fake.Reset()
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	if e.fake.Requests() != 0 {
		t.Fatalf("re-importing an unchanged document sent %d requests", e.fake.Requests())
	}

	// One section changes: only its text is sent, and its old vector goes with the old text.
	changed := testFile{sampleDocs[0].path, strings.Replace(sampleDocs[0].data, "先 KILL 掉长事务", "先 KILL 掉空闲连接", 1)}
	e.upload("operator", []testFile{changed}, nil)
	e.indexAll()
	if inputs := e.fake.Inputs(); len(inputs) != 1 || !strings.Contains(inputs[0], "空闲连接") {
		t.Fatalf("changing one section sent %q", inputs)
	}
	if n := e.orphans(); n != 0 {
		t.Fatalf("%d vectors of replaced text left", n)
	}

	// The title is in every input of the document, so a new title re-embeds all its chunks.
	e.fake.Reset()
	retitled := testFile{changed.path, strings.Replace(changed.data, "title: MySQL 连接数打满的排查与处置", "title: MySQL 连接耗尽处置", 1)}
	e.upload("operator", []testFile{retitled}, nil)
	e.indexAll()
	if want := e.count(`SELECT count(*) FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id WHERE d.path = $1 AND c.embed_key IS NOT NULL`, changed.path); len(e.fake.Inputs()) != want {
		t.Fatalf("retitling sent %d inputs, want %d", len(e.fake.Inputs()), want)
	}

	// Deleting removes its vectors in the same transaction, and search cannot reach it.
	var id int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM knowledge_documents WHERE path = $1`, "sop/linux-disk-full.md").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if rec := e.do("admin", http.MethodDelete, "/api/v1/knowledge/documents/"+itoa(id), nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if n := e.orphans(); n != 0 {
		t.Fatalf("%d vectors of the deleted document left", n)
	}
	if r := e.hybrid(q("磁盘写满 清理大文件")); r.via("sop/linux-disk-full.md") != "" {
		t.Fatalf("deleted document found: %+v", r.Items)
	}

	// A case saved again after the postmortem changed: only the changed paragraph is sent.
	admin := auth.User{Username: "admin"}
	caseV1 := "# 支付超时复盘\n\n## 经过\n\n支付网关连接池耗尽，请求排队。\n\n## 改进\n\n扩大连接池并加超时告警。\n"
	if _, err := e.module.SaveCase(ctx, admin, CaseInput{IncidentID: 7, Version: 1, Title: "支付超时复盘", Markdown: caseV1}); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	e.fake.Reset()
	if _, err := e.module.SaveCase(ctx, admin, CaseInput{IncidentID: 7, Version: 2, Title: "支付超时复盘",
		Markdown: strings.Replace(caseV1, "扩大连接池并加超时告警。", "扩大连接池，并给网关加熔断。", 1)}); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	if inputs := e.fake.Inputs(); len(inputs) != 1 || !strings.Contains(inputs[0], "熔断") {
		t.Fatalf("saving the case again sent %q", inputs)
	}

	// Newer chunking rules: documents cut by older rules are cut again in the background; text
	// that comes out the same keeps its vector.
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_documents SET chunker_version = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_chunks SET embed_key = NULL, heading_path = ''`); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := e.module.rechunkDocument(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	e.fake.Reset()
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_documents WHERE chunker_version <> $1`, chunkerVersion) != 0 || e.fake.Requests() != 0 {
		t.Fatalf("re-cutting: %d requests", e.fake.Requests())
	}
}

// A repository's chunks join the vectors only while its switch is on; deleting the source takes
// its vectors with it.
func TestRepositoryVectorSwitch(t *testing.T) {
	e := newVectorEnv(t)
	ctx := t.Context()
	// Created as the API would (its defaults filled in), without reaching the Git service.
	in, err := repoRequest{Name: "orders", URL: "https://git.example.com/orders.git", Branch: "main"}.input()
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.module.store.createRepo(ctx, in, nil, "admin")
	if err != nil {
		t.Fatal(err)
	}
	text := "package pool\n\nfunc releaseConnections(pool *Pool) {\n\t// 归还连接池里的空闲连接\n\tpool.Drain()\n}\n"
	// Cut by lines first, as a file is when its index predates syntax-tree cutting.
	byLines, _ := lineChunks(text)
	if err := e.module.store.saveRepoFile(ctx, repo, "c1", "pool/release.go", "b1", text, repoSplit{chunks: byLines, chunkedBy: chunkedByLines}); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	for _, input := range e.fake.Inputs() {
		if strings.Contains(input, "releaseConnections") {
			t.Fatal("code was sent while the repository's switch is off")
		}
	}

	body := `{"name":"orders","url":"https://git.example.com/orders.git","branch":"main","vector_enabled":true}`
	if rec := e.do("admin", http.MethodPut, "/api/v1/knowledge/repos/"+itoa(repo.ID), strings.NewReader(body), "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("switch on: %d %s", rec.Code, rec.Body.String())
	}
	// Only the switch changed: nothing is fetched again, the chunks already there get their vectors.
	if e.count(`SELECT count(*) FROM knowledge_repos WHERE status = 'syncing'`) != 0 {
		t.Fatal("turning the switch on started a sync")
	}
	e.indexAll()
	sent := false
	for _, input := range e.fake.Inputs() {
		sent = sent || strings.Contains(input, "pool/release.go") && strings.Contains(input, "releaseConnections")
	}
	if !sent {
		t.Fatalf("code not sent after the switch was turned on: %q", e.fake.Inputs())
	}
	if r := e.hybrid(q("归还空闲连接") + "&source=repo:" + itoa(repo.ID)); !strings.Contains(r.via(repoPathPrefix+itoa(repo.ID)+"/pool/release.go"), "vector") {
		t.Fatalf("repository chunk not found by vector: %+v", r)
	}

	// Cut again at its declarations (the cutting rules changed): the chunks are new, so are their
	// vectors, led by the symbol path; the vectors of the line chunks go with them.
	split := splitText("pool/release.go", text)
	if split.chunkedBy != chunkedBySyntax {
		t.Fatalf("release.go cut by %s", split.chunkedBy)
	}
	before := len(e.fake.Inputs())
	if err := e.module.store.saveRepoFile(ctx, repo, "c2", "pool/release.go", "b1", text, split); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	recut := e.fake.Inputs()[before:]
	if len(recut) == 0 || !strings.HasPrefix(recut[0], "pool/release.go › releaseConnections\n") {
		t.Fatalf("re-cut file sent %q, want it led by its symbol path", recut)
	}
	if n := e.orphans(); n != 0 {
		t.Fatalf("%d vectors of the line chunks left", n)
	}

	// A blank line above moves the function down a line; its text and path are the same, so is its vector.
	before = len(e.fake.Inputs())
	moved := "\n" + text
	if err := e.module.store.saveRepoFile(ctx, repo, "c3", "pool/release.go", "b2", moved, splitText("pool/release.go", moved)); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	if sent := e.fake.Inputs()[before:]; len(sent) != 0 {
		t.Fatalf("moving the function down a line sent %q", sent)
	}

	// A change that does not mention the switch leaves it on. Switched off, the vectors are kept for
	// the rollback window, so switching back within it costs nothing; after it they are collected.
	put := func(body string) {
		t.Helper()
		if rec := e.do("admin", http.MethodPut, "/api/v1/knowledge/repos/"+itoa(repo.ID), strings.NewReader(body), "application/json"); rec.Code != http.StatusOK {
			t.Fatalf("update repository: %d %s", rec.Code, rec.Body.String())
		}
	}
	// (Any change but the switch alone re-checks the Git service, which this test does not reach,
	// so the update without the field goes through the same input and store path directly.)
	omitted, err := repoRequest{Name: "orders", URL: "https://git.example.com/orders.git", Branch: "main"}.input()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.store.updateRepo(ctx, repo.ID, omitted, nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM knowledge_repos WHERE id = $1 AND vector_enabled`, repo.ID) != 1 {
		t.Fatal("an update without vector_enabled switched vectors off")
	}
	repoVectors := func() int {
		return e.count(`SELECT count(*) FROM knowledge_embeddings v WHERE EXISTS (SELECT 1 FROM knowledge_chunks c
			JOIN knowledge_documents d ON d.id = c.document_id WHERE c.embed_key = v.embed_key AND d.repo_id = $1)`, repo.ID)
	}
	kept := repoVectors()
	put(`{"name":"orders","url":"https://git.example.com/orders.git","branch":"main","vector_enabled":false}`)
	if code := e.action("check", "{}"); code != http.StatusOK {
		t.Fatalf("check: %d", code)
	}
	if kept == 0 || repoVectors() != kept {
		t.Fatalf("switched off: %d of %d vectors kept within the window", repoVectors(), kept)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_repos SET vector_disabled_at = now() - interval '8 days'`); err != nil {
		t.Fatal(err)
	}
	if code := e.action("check", "{}"); code != http.StatusOK || repoVectors() != 0 {
		t.Fatalf("after the window: check %d, %d vectors left", code, repoVectors())
	}

	if rec := e.do("admin", http.MethodDelete, "/api/v1/knowledge/repos/"+itoa(repo.ID), nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete repository: %d", rec.Code)
	}
	if n := e.orphans(); n != 0 {
		t.Fatalf("%d vectors of the deleted repository left", n)
	}
}

// A new model builds beside the current one; search stays on the current one until the admin
// switches, and can switch back.
func TestModelChangeBuildsBesideAndSwitchesBack(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs, nil)
	e.indexAll()
	first := e.space("active")

	e.models.use(e.fake, 2, "fake-embed-b")
	e.module.indexConfig.Batch = 1                              // a round embeds four chunks: the build takes several
	if _, err := e.module.indexRound(t.Context()); err != nil { // makes the building space, embeds a first batch
		t.Fatal(err)
	}
	building := e.space("building")
	if r := e.hybrid(q("连接数打满")); !r.Semantic.Used || r.Semantic.Model != "fake-embed" {
		t.Fatalf("search during the build: %+v", r.Semantic)
	}
	if code := e.action("switch", fmt.Sprintf(`{"space_id":%d}`, building.ID)); code != http.StatusConflict {
		t.Fatalf("switch before the build finished: %d", code)
	}
	e.indexAll()
	if code := e.action("switch", fmt.Sprintf(`{"space_id":%d}`, building.ID)); code != http.StatusOK {
		t.Fatalf("switch: %d", code)
	}
	if e.space("active").ID != building.ID || e.space("retired").ID != first.ID {
		t.Fatal("switch did not swap the spaces")
	}
	if r := e.hybrid(q("连接数打满")); r.Semantic.Model != "fake-embed-b" || !r.Semantic.Used {
		t.Fatalf("search after the switch: %+v", r.Semantic)
	}
	// Only a space still being filled is counted (and polled); a viewer sees no hosts or errors.
	for _, user := range []string{"admin", "viewer"} {
		var status struct {
			Spaces []struct {
				ID       int64       `json:"id"`
				Host     string      `json:"host"`
				Fillable bool        `json:"fillable"`
				Counts   indexCounts `json:"counts"`
			} `json:"spaces"`
			Errors []any `json:"errors"`
		}
		decode(t, e.do(user, http.MethodGet, "/api/v1/knowledge/index", nil, ""), &status)
		for _, sp := range status.Spaces {
			if sp.ID == first.ID && (sp.Fillable || sp.Counts.Pending != 0) {
				t.Fatalf("the retired space is counted as filled: %+v", sp)
			}
			if (user == "viewer") != (sp.Host == "") {
				t.Fatalf("%s sees host %q", user, sp.Host)
			}
		}
		if user == "viewer" && len(status.Errors) != 0 {
			t.Fatalf("a viewer sees the service errors: %v", status.Errors)
		}
	}
	if code := e.action("rollback", fmt.Sprintf(`{"space_id":%d}`, first.ID)); code != http.StatusOK {
		t.Fatalf("rollback: %d", code)
	}
	if e.space("active").ID != first.ID {
		t.Fatal("rollback did not restore the first space")
	}
	// Rolling back rebuilds nothing: both spaces are complete.
	sent := len(e.fake.Inputs())
	e.indexAll()
	if n := len(e.fake.Inputs()) - sent; n != 0 {
		t.Fatalf("%d inputs sent after the rollback", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action IN ('knowledge.index.switch', 'knowledge.index.rollback')`); n != 2 {
		t.Fatalf("%d audit rows for switch and rollback", n)
	}

	// The retired space goes after its seven days.
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET retired_at = now() - interval '8 days' WHERE state = 'retired'`); err != nil {
		t.Fatal(err)
	}
	e.models.use(e.fake, 1, "fake-embed")
	if _, err := e.module.indexRound(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1`, building.ID) != 0 {
		t.Fatal("retired space kept past its window")
	}
}

// The service's trouble pauses the space; one input's trouble is isolated and given up after
// five attempts; the admin can retry what was given up.
func TestEmbeddingFailuresAreClassified(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll() // the space exists; everything is embedded
	e.upload("operator", sampleDocs[1:], nil)

	var mode string
	e.fake.Fail = func(_ string, texts []string) (int, string) {
		switch mode {
		case "down":
			return -1, ""
		case "busy":
			return http.StatusTooManyRequests, "120"
		case "overloaded": // every request, the health probe included: the service, not the content
			return http.StatusServiceUnavailable, ""
		case "poison": // a 500 for one input while the service answers others
			for _, text := range texts {
				if strings.Contains(text, "inode") {
					return http.StatusInternalServerError, ""
				}
			}
		}
		return 0, ""
	}
	sp := e.space("active")
	paused := func() bool {
		return e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND paused_until > now()`, sp.ID) == 1
	}
	unpause := func() {
		if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET paused_until = NULL, unreachable_since = NULL`); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []string{"down", "busy", "overloaded"} {
		mode = m
		if _, err := e.module.indexRound(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !paused() || e.count(`SELECT count(*) FROM knowledge_embedding_failures`) != 0 {
			t.Fatalf("%s: paused %v, failures %d", m, paused(), e.count(`SELECT count(*) FROM knowledge_embedding_failures`))
		}
		unpause()
	}

	mode = "poison"
	for range 6 {
		e.indexAll()
		if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_failures SET next_attempt_at = now()`); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_failures WHERE gave_up AND attempts = 5`); n != 1 {
		t.Fatalf("%d inputs given up, want only the one the service rejects", n)
	}
	if e.count(`SELECT count(*) FROM knowledge_chunks c WHERE c.embed_key IS NOT NULL AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings v WHERE v.embed_key = c.embed_key)`) != 1 {
		t.Fatal("the rejected input held back others")
	}
	mode = ""
	if code := e.action("retry", "{}"); code != http.StatusOK {
		t.Fatalf("retry: %d", code)
	}
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_failures`) != 0 {
		t.Fatal("retry did not clear what was given up")
	}
	// The service answers again: its old trouble is no longer shown on the space.
	mode = "down"
	if _, err := e.module.indexRound(t.Context()); err != nil {
		t.Fatal(err)
	}
	mode = ""
	unpause()
	e.upload("operator", []testFile{{"sop/after.md", "# 恢复之后\n\n服务恢复后导入的一段。\n"}}, nil)
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE last_error LIKE 'embedding %'`) != 0 {
		var shown string
		_ = e.pool.QueryRow(t.Context(), `SELECT last_error FROM knowledge_embedding_spaces WHERE last_error LIKE 'embedding %' LIMIT 1`).Scan(&shown)
		t.Fatalf("the space still shows the service's old trouble after it recovered: %q", shown)
	}
}

// Results say which path found them and how much of the knowledge base the vectors cover; nothing
// falls back to keywords silently.
func TestHybridSearchIsHonest(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs, nil)

	if r := e.hybrid(q("连接数")); r.Semantic.State != "building" || r.Semantic.Used {
		// nothing is embedded yet: the first build is running
		t.Fatalf("before indexing: %+v", r.Semantic)
	}
	e.indexAll()
	r := e.hybrid(q("连接数打满 处置"))
	if r.Semantic.State != "ready" || !r.Semantic.Used || r.via("runbooks/mysql-connections-exhausted.md") != "keyword+vector" {
		t.Fatalf("both paths: %+v %+v", r.Semantic, r.Items)
	}
	// A wording no document has: found by the vector path alone, without highlights.
	r = e.hybrid(q("数据库会话被占满"))
	found := false
	for _, item := range r.Items {
		if strings.Join(item.Via, "+") == "vector" {
			found = true
			if len(item.Highlights) != 0 {
				t.Fatalf("vector-only hit has highlights: %+v", item)
			}
		}
	}
	if !found || len(r.Terms) != 1 {
		t.Fatalf("vector-only: %+v", r)
	}

	// New content not yet embedded lowers the coverage, and the response says so.
	e.upload("operator", []testFile{{"new.md", "# 新手册\n\n消息队列积压时先扩容消费者。\n"}}, nil)
	if r := e.hybrid(q("消费者")); r.Semantic.State != "partial" || r.Semantic.Coverage == nil || *r.Semantic.Coverage >= 1 || r.Semantic.Pending == 0 {
		t.Fatalf("partial coverage: %+v", r.Semantic)
	}
	if r := e.hybrid(q("连接数") + "&semantic=false"); r.Semantic.Used || r.Semantic.Reason != "disabled_by_request" {
		t.Fatalf("turned off: %+v", r.Semantic)
	}
	e.fake.Fail = func(string, []string) (int, string) { return http.StatusInternalServerError, "" }
	if r := e.hybrid(q("另一个查询")); r.Semantic.Used || r.Semantic.Reason == "" {
		t.Fatalf("service failing: %+v", r.Semantic)
	}
	e.fake.Fail = nil
	e.models.mu.Lock()
	e.models.err = llm.ErrNoModel
	e.models.mu.Unlock()
	if r := e.hybrid(q("连接数")); r.Semantic.State != "off" || r.Semantic.Used || r.Semantic.Reason != "not_configured" || r.Total == 0 {
		t.Fatalf("not configured: %+v", r.Semantic)
	}
}

// Reranking is optional: off, the order is the fusion's; on, it reorders; failing, it keeps the
// fusion's order and says why.
func TestRerankIsOptionalAndHonest(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs, nil)
	e.indexAll()
	order := func(r hybridResponse) string {
		var paths []string
		for _, item := range r.Items {
			paths = append(paths, item.Document.Path)
		}
		return strings.Join(paths, ",")
	}
	plain := e.hybrid(q("排查"))
	if plain.Semantic.Reranked || plain.Semantic.RerankReason != "not_configured" {
		t.Fatalf("not configured: %+v", plain.Semantic)
	}
	e.models.mu.Lock()
	e.models.rerank = &llm.RerankConfig{ModelID: 9, Model: "fake-rerank", Host: "x", Reranker: llm.NewJinaReranker(e.fake.BaseURL(), "fake-rerank", "")}
	e.models.mu.Unlock()
	if r := e.hybrid(q("排查")); !r.Semantic.Reranked || e.fake.Reranks() == 0 || r.Total != plain.Total {
		t.Fatalf("reranked: %+v", r.Semantic)
	}
	e.fake.Fail = func(model string, _ []string) (int, string) {
		if model == "fake-rerank" {
			return http.StatusInternalServerError, ""
		}
		return 0, ""
	}
	if r := e.hybrid(q("排查")); r.Semantic.Reranked || r.Semantic.RerankReason != "failed" || order(r) != order(plain) {
		t.Fatalf("rerank failing: %+v, order %s, want %s", r.Semantic, order(r), order(plain))
	}
}

// The daily check puts back what is broken: vectors of the wrong size go back to pending, a
// missing index is built again, vectors nothing refers to are collected.
func TestMaintenanceRepairs(t *testing.T) {
	e := newVectorEnv(t)
	ctx := t.Context()
	e.upload("operator", sampleDocs, nil)
	e.indexAll()
	sp := e.space("active")
	// Without its index (dropped, or a concurrent build that failed) nothing refuses a vector of
	// the wrong size.
	if _, err := e.pool.Exec(ctx, fmt.Sprintf(`DROP INDEX knowledge_embeddings_space_%d`, sp.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_embeddings SET embedding = embedding[1:3] WHERE ctid = (SELECT ctid FROM knowledge_embeddings LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO knowledge_embeddings (space_id, embed_key, embedding) VALUES ($1, '\xdeadbeef', $2)`, sp.ID, make([]float32, sp.Dimensions)); err != nil {
		t.Fatal(err)
	}
	// A chunk whose text no longer gives its key (edited behind the indexer's back) is counted by
	// the spot check, and only counted: its vector stays until the content is saved again.
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_chunks SET content = content || '。'
		WHERE id = (SELECT min(c.id) FROM knowledge_chunks c JOIN knowledge_embeddings v ON v.embed_key = c.embed_key
		 WHERE cardinality(v.embedding) = $1)`, sp.Dimensions); err != nil {
		t.Fatal(err)
	}
	vectors := e.count(`SELECT count(*) FROM knowledge_embeddings`)
	check, err := e.module.maintainWithActor(ctx, "admin")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if check.KeyMismatches != 1 || !check.IndexQueued {
		t.Fatalf("check: %+v", check)
	}
	e.buildIndexes() // the check queues the build; its own job runs it
	if e.orphans() != 0 || e.count(`SELECT count(*) FROM pg_indexes WHERE indexname = $1`, fmt.Sprintf("knowledge_embeddings_space_%d", sp.ID)) != 1 {
		t.Fatal("check did not collect the orphan or rebuild the index")
	}
	if e.count(`SELECT count(*) FROM knowledge_embeddings WHERE array_length(embedding, 1) <> $1`, sp.Dimensions) != 0 {
		t.Fatal("vectors of the wrong size left")
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embeddings`); n != vectors-2 { // the orphan and the wrong size
		t.Fatalf("%d vectors after the check, want %d", n, vectors-2)
	}
}

// Pending work is found from the content, so a restart (a new module on the same database) carries
// on where the last round stopped and sends nothing twice.
func TestIndexingResumesAfterRestart(t *testing.T) {
	e := newVectorEnv(t)
	e.module.indexConfig.Batch = 2
	e.upload("operator", sampleDocs, nil)
	if more, err := e.module.indexRound(t.Context()); err != nil || !more {
		t.Fatalf("first round: more %v, %v", more, err)
	}
	restarted := New(e.pool, nil, config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}, discardLog())
	restarted.parser = e.module.parser
	restarted.DetectVector(t.Context())
	restarted.UseEmbeddings(e.models, jobs.New(e.pool, discardLog()), IndexConfig{Batch: 2, Concurrency: 1})
	e.module = restarted
	e.indexAll()
	keys := e.count(`SELECT count(DISTINCT embed_key) FROM knowledge_chunks WHERE embed_key IS NOT NULL`)
	sent := map[string]bool{}
	for _, input := range e.fake.Inputs() {
		if sent[input] {
			t.Fatalf("sent twice: %q", input)
		}
		sent[input] = true
	}
	if e.count(`SELECT count(*) FROM knowledge_embeddings`) != keys {
		t.Fatal("not every chunk got its vector after the restart")
	}
}

// The same model at another address (a GPU, a moved service) keeps the space and its vectors. A
// service whose vectors drift is flagged for the admin, not deleted, and stays searched; accepting
// it clears the flag.
func TestFingerprintDriftKeepsTheSpace(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	first := e.space("active")

	moved := llmtest.NewFakeEmbeddings(t, 32)
	e.models.use(moved, 7, "fake-embed")
	e.indexAll()
	if sp := e.space("active"); sp.ID != first.ID || e.count(`SELECT count(*) FROM knowledge_embedding_spaces`) != 1 {
		t.Fatal("the same model at another address built another space")
	}

	moved.Seed = 99 // the service now answers with other vectors under the same name
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET checked_at = NULL`); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	sp := e.space("active")
	if sp.ID != first.ID || sp.FingerprintMismatchAt == nil || sp.FingerprintMinCosine == nil || *sp.FingerprintMinCosine >= llm.SameModelMinCosine {
		t.Fatalf("drift not flagged on the kept space: %+v", sp)
	}
	if r := e.hybrid(q("连接数打满")); !r.Semantic.Used || !r.Semantic.Unreliable || r.Semantic.Reason != "fingerprint_mismatch" {
		t.Fatalf("the flagged space must still be searched, and said to be unreliable: %+v", r.Semantic)
	}
	// Nothing new goes into a flagged space (its vectors and the service's no longer agree)...
	vectors := e.count(`SELECT count(*) FROM knowledge_embeddings`)
	e.upload("operator", sampleDocs[1:2], nil)
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embeddings`) != vectors {
		t.Fatal("vectors were written into a flagged space")
	}
	if code := e.action("accept", fmt.Sprintf(`{"space_id":%d}`, sp.ID)); code != http.StatusOK {
		t.Fatalf("accept: %d", code)
	}
	// ...until the admin accepts the service as it is now.
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embeddings`) == vectors {
		t.Fatal("writing did not resume after accepting")
	}
	if sp := e.space("active"); sp.FingerprintMismatchAt != nil || e.count(`SELECT count(*) FROM audit_log WHERE action = 'knowledge.index.accept'`) != 1 {
		t.Fatalf("accept left the flag or no audit: %+v", sp)
	}
}

// A batch the service is too slow for is split (and the batch size halved) once the service is
// seen to answer: a slow service slows indexing down but neither stops it nor blames a chunk.
func TestSlowBatchesShrink(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	e.upload("operator", sampleDocs[1:], nil)
	e.module.indexConfig.RequestTimeout = 500 * time.Millisecond
	e.module.indexConfig.RoundTimeout = 8 * time.Second
	slow := 0
	e.fake.Fail = func(_ string, texts []string) (int, string) {
		if len(texts) > 2 {
			slow++
			time.Sleep(1500 * time.Millisecond) // longer than a request may take
		}
		return 0, ""
	}
	e.indexAll()
	if slow == 0 {
		t.Fatal("no batch was ever too slow: the test proves nothing")
	}
	if n := e.count(`SELECT count(*) FROM knowledge_chunks c WHERE c.embed_key IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings v WHERE v.embed_key = c.embed_key)`); n != 0 {
		t.Fatalf("%d chunks left: a slow service stopped indexing", n)
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_failures`); n != 0 {
		t.Fatalf("%d chunks blamed for the service being slow", n)
	}
}

// An input longer than the model takes is not cut (its vector would miss the end of what search
// shows): it is given up with the reason, and tried again when the model takes more.
func TestTooLongInputsAreRefused(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	bounds := e.inputBounds()
	if len(bounds) < 2 || bounds[0] == bounds[len(bounds)-1] {
		t.Fatalf("the sample needs sections of different sizes: %v", bounds)
	}
	limit := (bounds[0] + bounds[len(bounds)-1]) / 2 // the larger sections are over it
	e.models.mu.Lock()
	e.models.cfg.MaxInputTokens = limit
	e.models.mu.Unlock()
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_failures WHERE too_long AND gave_up`) == 0 || e.count(`SELECT count(*) FROM knowledge_embeddings`) == 0 {
		t.Fatal("expected some chunks refused as too long and the rest embedded")
	}
	probes := map[string]bool{}
	for _, p := range llm.ProbeTexts {
		probes[p] = true
	}
	for _, input := range e.fake.Inputs() {
		if !probes[input] && tokenUpperBound(input) > limit { // the fingerprint probes are not chunks
			t.Fatalf("an input over the limit was sent: up to %d tokens", tokenUpperBound(input))
		}
	}
	// Dense text costs more tokens than its estimate: base64 (measured 0.82 token per character)
	// and emoji are judged by a safe bound. The largest ordinary chunks, 1500 Chinese characters or
	// a 2000-character code line under a heading, still fit what a service must take at save.
	if tokenUpperBound(strings.Repeat("QmFzZTY0", 190)) < 1520*82/100 || tokenUpperBound(strings.Repeat("😀", 750)) < 1500 {
		t.Fatal("the token bound is below what base64 or emoji cost")
	}
	if han, line := tokenUpperBound(embedInput("部署手册", "第三章 › 扩容", strings.Repeat("集群扩容步骤", 250))),
		tokenUpperBound(embedInput("server/cmd/main.go", "Server › Start", strings.Repeat("x := y + 1; ", 167)[:2000])); han > llm.MinEmbeddingInputTokens || line > llm.MinEmbeddingInputTokens {
		t.Fatalf("ordinary chunks over the save minimum %d: Chinese %d, code line %d", llm.MinEmbeddingInputTokens, han, line)
	}
	// What was given up does not keep the space from being used, and is shown as one kind of error
	// with the documents it concerns.
	if sp := e.space("active"); sp.ActivatedAt == nil {
		t.Fatal("chunks given up kept the space from becoming available")
	}
	var status struct {
		Errors []struct {
			Error     string `json:"error"`
			Documents []struct {
				ID    int64  `json:"id"`
				Title string `json:"title"`
			} `json:"documents"`
		} `json:"errors"`
	}
	decode(t, e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""), &status)
	// Each refused chunk says how long it is against the limit; the panel groups them under the limit.
	if e.count(`SELECT count(*) FROM knowledge_embedding_failures WHERE too_long AND last_error ~ '约 [0-9]+ token，超过服务的输入上限 [0-9]+ token'`) == 0 {
		t.Fatal("a refused chunk does not say its length and the limit")
	}
	tooLong := 0
	for _, group := range status.Errors {
		if strings.Contains(group.Error, "输入上限") {
			tooLong++
			if len(group.Documents) == 0 {
				t.Fatalf("the too-long error names no document: %+v", group)
			}
		}
	}
	if tooLong != 1 {
		t.Fatalf("too-long refusals in %d error groups, want 1: %+v", tooLong, status.Errors)
	}
	e.models.mu.Lock()
	e.models.cfg.MaxInputTokens = llm.DefaultMaxInputTokens
	e.models.mu.Unlock()
	e.indexAll()
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_failures`); n != 0 {
		t.Fatalf("%d refusals left after the limit grew", n)
	}
}

// halfvec needs pgvector 0.7 and filtered HNSW scans 0.8; an older extension is reported, not used.
func TestVectorVersion(t *testing.T) {
	for version, ok := range map[string]bool{"0.7.4": false, "0.8.0": true, "0.8.1": true, "0.10.0": true, "1.0": true, "0.8": true, "0.5.1": false} {
		if vectorVersionAtLeast(version, "0.8.0") != ok {
			t.Errorf("%s at least 0.8.0: want %v", version, ok)
		}
	}
}

// A service that takes the connection and never answers, or answers 503 round after round, pauses
// the space: no chunk is blamed for it, and indexing goes on once the service answers again.
func TestStalledServiceBlamesNoChunk(t *testing.T) {
	e := newVectorEnv(t)
	e.module.indexConfig.RequestTimeout = 300 * time.Millisecond
	e.module.indexConfig.RoundTimeout = 8 * time.Second // must exceed a request and its margin
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	e.upload("operator", sampleDocs[1:], nil)
	var mode string
	e.fake.Fail = func(string, []string) (int, string) {
		switch mode {
		case "hang": // every request, the health probe included
			time.Sleep(time.Second)
		case "unavailable":
			return http.StatusServiceUnavailable, ""
		}
		return 0, ""
	}
	sp := e.space("active")
	for _, m := range []string{"hang", "unavailable"} {
		mode = m
		for range 3 {
			if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET paused_until = NULL`); err != nil {
				t.Fatal(err)
			}
			if _, err := e.module.indexRound(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if n := e.count(`SELECT count(*) FROM knowledge_embedding_failures`); n != 0 {
			t.Fatalf("%s: %d chunks blamed for the service", m, n)
		}
		if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND paused_until > now()`, sp.ID) != 1 {
			t.Fatalf("%s: the space was not paused", m)
		}
	}
	mode = ""
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET paused_until = NULL, unreachable_since = NULL`); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	if pending := e.count(`SELECT count(*) FROM knowledge_chunks c WHERE c.embed_key IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings v WHERE v.embed_key = c.embed_key)`); pending != 0 {
		t.Fatalf("%d chunks left after the service came back", pending)
	}
}
