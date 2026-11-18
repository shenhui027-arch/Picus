package knowledge

// Regressions from the review of #163: the batch address failing or answering other vectors, a
// service that is flaky or slow (capacity, not content), spaces kept for their rollback window,
// documents whose original fails to parse again, and the passage shown for a title-only match.

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func (e *vectorEnv) unembedded() int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM knowledge_chunks c WHERE c.embed_key IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings v WHERE v.embed_key = c.embed_key)`)
}

// The batch address (a GPU) is used while it works; when it stops answering mid-run the primary
// takes over instead of the space being paused; when it answers other vectors, what it wrote since
// its last good check is redone on the primary. A vector whose chunk is gone is not written back.
func TestBatchAddressFallsBackAndIsChecked(t *testing.T) {
	e := newVectorEnv(t)
	batch := llmtest.NewFakeEmbeddings(t, 32) // the same model elsewhere: the same vectors
	e.models.mu.Lock()
	e.models.cfg.BatchEmbedder = llm.NewOpenAIEmbedder(batch.BaseURL(), "fake-embed", "", 0)
	e.models.cfg.BatchHost = strings.TrimPrefix(batch.Server.URL, "http://")
	e.models.mu.Unlock()
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	sp := e.space("active")
	before := e.count(`SELECT count(*) FROM knowledge_embeddings WHERE via_batch`)
	if before == 0 || e.unembedded() != 0 {
		t.Fatal("the batch address was not used")
	}
	// It passes its check again (recorded in the database), then writes more.
	e.module.batchFingerprintMu.Lock()
	e.module.batchCheckedUntil = nil
	e.module.batchFingerprintMu.Unlock()
	time.Sleep(10 * time.Millisecond)
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND batch_checked_at > (SELECT max(created_at) FROM knowledge_embeddings)`, sp.ID) != 1 {
		t.Fatal("the passed check was not recorded")
	}
	e.upload("operator", sampleDocs[1:2], nil)
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embeddings WHERE via_batch`) <= before {
		t.Fatal("the batch address wrote nothing after its check")
	}

	// It goes down after passing its check, the health probe included.
	batch.Fail = func(string, []string) (int, string) { return http.StatusServiceUnavailable, "" }
	e.upload("operator", sampleDocs[2:], nil)
	e.indexAll()
	if n := e.unembedded(); n != 0 {
		t.Fatalf("%d chunks left: the primary did not take over", n)
	}
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND (paused_until IS NOT NULL OR last_error <> 'batch_fallback')`, sp.ID) != 0 {
		t.Fatal("the space was paused, or the fallback not shown")
	}

	// It comes back answering other vectors under the same name; its next check finds out.
	batch.Fail, batch.Seed = nil, 99
	e.module.batchUnavailableUntil = batchOutage{}
	e.module.batchFingerprintMu.Lock()
	e.module.batchCheckedUntil = nil // a restart: the process no longer knows when it last passed
	e.module.batchFingerprintMu.Unlock()
	// The primary address was checked since: its time is no boundary for what the batch address wrote.
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET checked_at = now()`); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	// What it wrote before its last passed check stays; what it wrote after is redone on the primary.
	if n := e.count(`SELECT count(*) FROM knowledge_embeddings WHERE via_batch`); n != before || e.unembedded() != 0 {
		t.Fatalf("%d vectors of the batch address kept (want the %d written before its last check), %d chunks left", n, before, e.unembedded())
	}
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND last_error LIKE 'batch_mismatch %'`, sp.ID) != 1 {
		t.Fatal("the inconsistency was not shown")
	}

	// A document deleted while its vectors were computed leaves none behind.
	gone := embeddingInput{key: []byte("deleted meanwhile")}
	if err := e.module.saveEmbeddings(t.Context(), sp.ID, []embeddingInput{gone}, [][]float32{make([]float32, sp.Dimensions)}, 1, false); err != nil {
		t.Fatal(err)
	}
	if e.orphans() != 0 {
		t.Fatal("a vector was written for a chunk that no longer exists")
	}
}

// A flaky service (half its answers 503) and a slow one (one input always past the request
// timeout while short probes pass) are the service's trouble: no chunk is given up for them. The
// slow input is counted as slow and kept being retried, and gets its vector once the service keeps up.
func TestServiceTroubleBlamesNoContent(t *testing.T) {
	e := newVectorEnv(t)
	e.module.indexConfig.Batch = 1
	e.module.indexConfig.RequestTimeout = 300 * time.Millisecond
	e.module.indexConfig.RoundTimeout = 8 * time.Second
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	e.upload("operator", sampleDocs[1:], nil)
	retryAll := func() {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_failures SET next_attempt_at = now()`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET paused_until = NULL, unreachable_since = NULL`); err != nil {
			t.Fatal(err)
		}
	}

	coin := rand.New(rand.NewPCG(1, 2))
	e.fake.Fail = func(string, []string) (int, string) {
		if coin.IntN(2) == 0 {
			return http.StatusServiceUnavailable, ""
		}
		return 0, ""
	}
	for range 8 {
		e.indexAll()
		retryAll()
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_failures WHERE gave_up`); n != 0 || e.unembedded() != 0 {
		t.Fatalf("flaky service: %d chunks given up, %d left", n, e.unembedded())
	}

	e.upload("operator", []testFile{{"sop/slow.md", "# 慢的一段\n\n这一段总让服务超时：inode 回收。\n"}}, nil)
	e.fake.Fail = func(_ string, texts []string) (int, string) {
		for _, text := range texts {
			if strings.Contains(text, "inode 回收") {
				time.Sleep(time.Second) // past the request timeout and its doubled retry
			}
		}
		return 0, ""
	}
	for range 6 {
		retryAll()
		e.indexAll()
	}
	if e.count(`SELECT count(*) FROM knowledge_embedding_failures WHERE slow AND NOT gave_up AND attempts >= 5 AND last_error LIKE '%服务过慢%'`) != 1 {
		t.Fatal("the slow input was not kept as slow, or was given up")
	}
	var status struct {
		Spaces []struct {
			Counts indexCounts `json:"counts"`
		} `json:"spaces"`
	}
	retryAll() // due for its next try, it is still counted as slow, not as ordinary pending work
	decode(t, e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""), &status)
	if len(status.Spaces) != 1 || status.Spaces[0].Counts.Slow != 1 || status.Spaces[0].Counts.Pending != 0 || status.Spaces[0].Counts.GaveUp != 0 {
		t.Fatalf("counts: %+v", status.Spaces)
	}
	// A chunk the service is always too slow for does not hold the space back: it becomes usable,
	// and a build is switchable while slow and given-up chunks stay within the tolerance.
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET activated_at = NULL`); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	if e.space("active").ActivatedAt == nil {
		t.Fatal("a slow chunk kept the space from becoming available")
	}
	// The tolerance is 0.5%, and at least one chunk: one chunk the service is always too slow for
	// does not keep a small library from switching.
	if (indexCounts{Indexed: 999, Slow: 1}).switchBlock("") != "" || (indexCounts{Indexed: 49, Slow: 1}).switchBlock("") != "" ||
		(indexCounts{Indexed: 48, Slow: 1, GaveUp: 1}).switchBlock("") != "left_out" || (indexCounts{Indexed: 9, Pending: 1}).switchBlock("") != "pending" {
		t.Fatal("slow chunks are not counted within the switch tolerance")
	}
	// The smallest libraries: an empty one has nothing to lose; a one-chunk library whose chunk was
	// left out would switch to a space with no vector at all; one indexed chunk may switch.
	for counts, want := range map[indexCounts]string{
		{}: "", {GaveUp: 1}: "left_out", {Slow: 1}: "left_out", {Indexed: 1}: "", {Indexed: 1, GaveUp: 1}: "",
	} {
		if got := counts.switchBlock(""); got != want {
			t.Fatalf("%+v: switch block %q, want %q", counts, got, want)
		}
	}
	if (indexCounts{}).switchAllowed() != 1 || (indexCounts{Indexed: 999, Slow: 1}).switchAllowed() != 5 {
		t.Fatal("the switch tolerance is 0.5%, and at least one chunk")
	}
	e.fake.Fail = nil
	retryAll()
	e.indexAll()
	if e.unembedded() != 0 || e.count(`SELECT count(*) FROM knowledge_embedding_failures`) != 0 {
		t.Fatal("the slow input did not get its vector once the service kept up")
	}
}

// Spaces are kept for the rollback window: a new build leaves the retired space, and a build the
// admin moved away from (A → B → A) stays until its window ends, then goes.
func TestSpacesKeptForTheirWindow(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	first := e.space("active")
	e.models.use(e.fake, 2, "fake-embed-b")
	e.indexAll()
	if code := e.action("switch", fmt.Sprintf(`{"space_id":%d}`, e.space("building").ID)); code != http.StatusOK {
		t.Fatalf("switch: %d", code)
	}
	e.models.use(e.fake, 3, "fake-embed-c")
	e.indexAll()
	third := e.space("building")
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND state = 'retired'`, first.ID) != 1 {
		t.Fatal("a new build took the retired space with it")
	}
	e.models.use(e.fake, 2, "fake-embed-b") // back to the active model
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1`, third.ID) != 1 {
		t.Fatal("the build moved away from went within its window")
	}
	// Begun long ago but left just now: the window runs from when it was left.
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET created_at = now() - interval '8 days' WHERE id = $1`, third.ID); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1 AND abandoned_at IS NOT NULL`, third.ID) != 1 {
		t.Fatal("the build moved away from went before its window from being left")
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET abandoned_at = now() - interval '8 days' WHERE id = $1`, third.ID); err != nil {
		t.Fatal(err)
	}
	e.indexAll()
	if e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE id = $1`, third.ID) != 0 {
		t.Fatal("the abandoned build was kept past its window")
	}
}

// An original that fails to parse when the chunker changes keeps its chunks and is tried again
// later (not on every pass); after three failures it is shown to the admin instead.
func TestRechunkFailureIsRetriedThenShown(t *testing.T) {
	e := newVectorEnv(t)
	ctx := t.Context()
	e.upload("operator", sampleDocs[1:2], nil)
	chunks := e.count(`SELECT count(*) FROM knowledge_chunks`)
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_documents SET chunker_version = 0, format = 'pdf', original = 'not a pdf'::bytea`); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if more, err := e.module.rechunkDocument(ctx); err != nil || !more {
			t.Fatalf("attempt %d: more %v, %v", attempt, more, err)
		}
		if more, err := e.module.rechunkDocument(ctx); err != nil || more {
			t.Fatalf("attempt %d: retried at once (more %v, %v)", attempt, more, err)
		}
		e.module.rechunkMu.Lock()
		clear(e.module.rechunkRetryAt) // a day later, or a restart
		e.module.rechunkMu.Unlock()
		if e.count(`SELECT count(*) FROM knowledge_chunks`) != chunks {
			t.Fatal("a failed parse lost the document's chunks")
		}
		marked := e.count(`SELECT count(*) FROM knowledge_documents WHERE chunker_version = $1`, pdfChunkerVersion)
		if (attempt < 3) != (marked == 0) {
			t.Fatalf("attempt %d: marked current %d", attempt, marked)
		}
	}
	var status struct {
		Errors []struct {
			Error string `json:"error"`
		} `json:"errors"`
	}
	decode(t, e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""), &status)
	if len(status.Errors) == 0 || !strings.Contains(status.Errors[len(status.Errors)-1].Error, "重切") {
		t.Fatalf("the failure is not shown: %+v", status.Errors)
	}
}

// A document whose re-cut the database refuses is counted and skipped like one that fails to
// parse: the documents after it are still re-cut, and it keeps the chunks it had.
func TestRechunkWriteFailureDoesNotHoldUpTheQueue(t *testing.T) {
	e := newVectorEnv(t)
	ctx := t.Context()
	e.upload("operator", []testFile{
		{"a/first.md", "# 第一篇\n\n参见[第二篇](second.md)。\n"},
		{"a/second.md", "# 第二篇\n\n正文。\n"},
	}, nil)
	chunks := e.count(`SELECT count(*) FROM knowledge_chunks`)
	rechunkAll := func() {
		t.Helper()
		for {
			more, err := e.module.rechunkDocument(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !more {
				break
			}
		}
	}
	// A document imported before links were kept gets them from the re-cut.
	if _, err := e.pool.Exec(ctx, `DELETE FROM knowledge_links`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_documents SET chunker_version = $1`, chunkerVersion-1); err != nil {
		t.Fatal(err)
	}
	rechunkAll()
	if e.count(`SELECT count(*) FROM knowledge_links WHERE target_id IS NOT NULL`) != 1 {
		t.Fatal("the re-cut did not store the older document's link")
	}

	if _, err := e.pool.Exec(ctx, `
		CREATE FUNCTION refuse_links() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
		CREATE TRIGGER refuse_links BEFORE INSERT ON knowledge_links FOR EACH ROW EXECUTE FUNCTION refuse_links();
		UPDATE knowledge_documents SET chunker_version = 0`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS refuse_links ON knowledge_links; DROP FUNCTION IF EXISTS refuse_links()`)
	})
	rechunkAll()
	// The first document (it has a link) failed once and waits; the second went through.
	if e.count(`SELECT count(*) FROM knowledge_documents WHERE path = 'a/second.md' AND chunker_version = $1`, chunkerVersion) != 1 ||
		e.count(`SELECT count(*) FROM knowledge_documents WHERE path = 'a/first.md' AND chunker_version = 0 AND rechunk_failures = 1`) != 1 {
		t.Fatal("the refused document held up the one after it, or was not counted")
	}
	if e.count(`SELECT count(*) FROM knowledge_chunks`) != chunks || e.count(`SELECT count(*) FROM knowledge_links`) != 1 {
		t.Fatal("a refused re-cut lost the document's chunks or links")
	}
}

// A match on the title alone shows (and reranks) a passage with text, not the empty heading chunk
// at the top of the document.
func TestTitleMatchShowsAPassage(t *testing.T) {
	env := newTestEnv(t)
	env.upload("operator", sampleDocs[3:], nil)
	var out hybridResponse
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+q("Kubernetes"), nil, ""), &out)
	if len(out.Items) != 1 || !strings.Contains(out.Items[0].Chunk.Heading, "NotReady") {
		t.Fatalf("shown: %+v", out.Items)
	}
}

// A batch that lands after the service rate-limited the space (sent before the 429) leaves the
// pause and its message in force; a batch after the service was unreachable ends that pause.
func TestSavedBatchKeepsARateLimitInForce(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	sp := e.space("active")
	var key []byte
	if err := e.pool.QueryRow(t.Context(), `SELECT embed_key FROM knowledge_chunks WHERE embed_key IS NOT NULL LIMIT 1`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	save := func() {
		t.Helper()
		if err := e.module.saveEmbeddings(t.Context(), sp.ID, []embeddingInput{{key: key}}, [][]float32{make([]float32, sp.Dimensions)}, 1, false); err != nil {
			t.Fatal(err)
		}
	}
	state := func() (paused bool, lastError string) {
		t.Helper()
		if err := e.pool.QueryRow(t.Context(), `SELECT paused_until IS NOT NULL AND paused_until > now(), last_error
			FROM knowledge_embedding_spaces WHERE id = $1`, sp.ID).Scan(&paused, &lastError); err != nil {
			t.Fatal(err)
		}
		return paused, lastError
	}
	limited := &llm.EmbedError{Kind: llm.EmbedRateLimited, Status: http.StatusTooManyRequests, RetryAfter: time.Hour}
	if err := e.module.recordSpaceFailure(t.Context(), sp.ID, limited, false); err != nil {
		t.Fatal(err)
	}
	save()
	if paused, msg := state(); !paused || msg != limited.Error() {
		t.Fatalf("after a late batch: paused %v, last error %q", paused, msg)
	}
	// Once the wait is over, the next batch clears the message.
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET paused_until = now() - interval '1 second' WHERE id = $1`, sp.ID); err != nil {
		t.Fatal(err)
	}
	save()
	if _, msg := state(); msg != "" {
		t.Fatalf("an expired rate limit still shown: %q", msg)
	}
	// An unreachable service that answers again: its pause ends with the batch.
	if err := e.module.recordSpaceFailure(t.Context(), sp.ID, &llm.EmbedError{Kind: llm.EmbedUnreachable}, false); err != nil {
		t.Fatal(err)
	}
	save()
	if paused, msg := state(); paused || msg != "" {
		t.Fatalf("after the service answered: paused %v, last error %q", paused, msg)
	}
}

// A refused switch says why in its code and values (the reason, how many are left out, how many
// may be), and the panel gets the same two numbers from the server instead of computing them.
func TestRefusedSwitchSaysWhy(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs, nil)
	e.indexAll()
	e.models.use(e.fake, 2, "fake-embed-b")
	e.indexAll()
	building := e.space("building")
	// Two chunks of the new build given up: more than the one a library this size may leave out.
	if _, err := e.pool.Exec(t.Context(), `WITH gone AS (
			DELETE FROM knowledge_embeddings WHERE space_id = $1
			 AND embed_key IN (SELECT embed_key FROM knowledge_embeddings WHERE space_id = $1 ORDER BY embed_key LIMIT 2)
			RETURNING embed_key)
		INSERT INTO knowledge_embedding_failures (space_id, embed_key, attempts, content_attempts, last_error, next_attempt_at, gave_up, slow)
		SELECT $1, embed_key, 5, 5, 'embedding rejected (400)', now(), true, false FROM gone`, building.ID); err != nil {
		t.Fatal(err)
	}
	rec := e.do("admin", http.MethodPost, "/api/v1/knowledge/index/switch", strings.NewReader(fmt.Sprintf(`{"space_id":%d}`, building.ID)), "application/json")
	var refused struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &refused)
	if rec.Code != http.StatusConflict || refused.Code != "knowledge.index_switch_left_out" ||
		refused.Params["reason"] != "left_out" || refused.Params["left_out"] != float64(2) || refused.Params["allowed"] != float64(1) {
		t.Fatalf("refused switch: %d %s", rec.Code, rec.Body.String())
	}
	var index indexStatus
	if rec := e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""); json.Unmarshal(rec.Body.Bytes(), &index) != nil {
		t.Fatalf("index: %s", rec.Body.String())
	}
	for _, sp := range index.Spaces {
		if sp.ID == building.ID && (sp.SwitchBlock != "left_out" || sp.SwitchLeftOut != 2 || sp.SwitchAllowed != 1) {
			t.Fatalf("panel numbers: %+v", sp)
		}
	}
}

// The background re-cut after an upgrade: an imported document keeps its line numbers, a format
// without lines stores none, and a repository's files are left as their sync wrote them.
func TestRecutKeepsLinesAndLeavesRepositoryFiles(t *testing.T) {
	e := newVectorEnv(t)
	ctx := t.Context()
	e.upload("operator", []testFile{
		{"sop/lines.md", "# 巡检\n\n## 磁盘\n\n先看使用率。\n\n## 内存\n\n再看内存。\n"},
		{"notes/plain.txt", "一段没有行号的纯文本。\n"},
	}, nil)
	in, err := repoRequest{Name: "docs", URL: "https://git.example.com/docs.git", Branch: "main"}.input()
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.module.store.createRepo(ctx, in, nil, "admin")
	if err != nil {
		t.Fatal(err)
	}
	guide := "# 手册\n\n## 部署\n\n### 数据库\n\n先建库。\n"
	if err := e.module.store.saveRepoFile(ctx, repo, "c1", "docs/guide.md", "b1", guide, splitText("docs/guide.md", guide)); err != nil {
		t.Fatal(err)
	}
	repoChunks := func() (rows []string) {
		t.Helper()
		got, err := e.pool.Query(ctx, `SELECT c.heading_path || ' ' || encode(c.embed_key, 'hex') FROM knowledge_chunks c
			JOIN knowledge_documents d ON d.id = c.document_id WHERE d.repo_id IS NOT NULL ORDER BY c.ordinal`)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		for got.Next() {
			var row string
			_ = got.Scan(&row)
			rows = append(rows, row)
		}
		return rows
	}
	before := repoChunks()
	if len(before) == 0 || !strings.Contains(before[len(before)-1], "部署 › 数据库") {
		t.Fatalf("repository chunks: %v", before)
	}

	if _, err := e.pool.Exec(ctx, `UPDATE knowledge_documents SET chunker_version = 0`); err != nil {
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
	if n := e.count(`SELECT count(*) FROM knowledge_documents WHERE chunker_version <> $1`, chunkerVersion); n != 0 {
		t.Fatalf("%d documents left at an old version", n)
	}
	if n := e.count(`SELECT count(*) FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		WHERE d.path = 'sop/lines.md' AND (c.start_line IS NULL OR c.start_line < 1 OR c.end_line < c.start_line)`); n != 0 {
		t.Fatalf("%d re-cut Markdown chunks without their lines", n)
	}
	if n := e.count(`SELECT count(*) FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		WHERE d.path = 'notes/plain.txt' AND (c.start_line IS NOT NULL OR c.end_line IS NOT NULL)`); n != 0 {
		t.Fatalf("%d plain-text chunks with a line 0", n)
	}
	if after := repoChunks(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("the re-cut changed a repository's chunks:\n%v\n%v", before, after)
	}
}

// Rebuilding twice with the same configuration continues the one build: a second space would be
// filled as well and never cleared.
func TestRebuildTwiceKeepsOneBuild(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	for range 2 {
		if code := e.action("rebuild", "{}"); code != http.StatusOK {
			t.Fatalf("rebuild: %d", code)
		}
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE state = 'building'`); n != 1 {
		t.Fatalf("%d building spaces after two rebuilds", n)
	}
	// The service now answers with other vectors under the same name and no periodic check has
	// found out yet: the rebuild asks before it continues the build, and replaces it.
	old := e.space("building").ID
	e.fake.Seed = 99
	if code := e.action("rebuild", "{}"); code != http.StatusOK {
		t.Fatalf("rebuild: %d", code)
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE state = 'building'`); n != 1 || e.space("building").ID == old {
		t.Fatalf("%d building spaces, the one of the replaced model kept: %v", n, e.space("building").ID == old)
	}
	// A build whose vectors no longer match the service is replaced, not kept beside a new one.
	old = e.space("building").ID
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET fingerprint_mismatch_at = now() WHERE id = $1`, old); err != nil {
		t.Fatal(err)
	}
	if code := e.action("rebuild", "{}"); code != http.StatusOK {
		t.Fatalf("rebuild: %d", code)
	}
	if n := e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE state = 'building'`); n != 1 || e.space("building").ID == old {
		t.Fatalf("%d building spaces, the mismatched one kept: %v", n, e.space("building").ID == old)
	}
	// So is a build of another host under the same model name, and one the configuration moved
	// away from: the indexer fills neither, and "continuing" it would rebuild nothing for ever.
	for _, stale := range []string{"provider_host = 'elsewhere:11434'", "abandoned_at = now()"} {
		old = e.space("building").ID
		if _, err := e.pool.Exec(t.Context(), "UPDATE knowledge_embedding_spaces SET "+stale+" WHERE id = $1", old); err != nil {
			t.Fatal(err)
		}
		if code := e.action("rebuild", "{}"); code != http.StatusOK {
			t.Fatalf("rebuild: %d", code)
		}
		if n := e.count(`SELECT count(*) FROM knowledge_embedding_spaces WHERE state = 'building'`); n != 1 || e.space("building").ID == old {
			t.Fatalf("%s: %d building spaces, the stale one kept: %v", stale, n, e.space("building").ID == old)
		}
	}
}

// The status offers a switch only when the switch would be accepted: while an inconsistent batch
// address's vectors are still being removed it says so, as the switch does.
func TestStatusAndSwitchAgreeWhileCleaning(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	if code := e.action("rebuild", "{}"); code != http.StatusOK {
		t.Fatalf("rebuild: %d", code)
	}
	e.indexAll()
	building := e.space("building")
	offered := func() (bool, string) {
		var status struct {
			Spaces []struct {
				ID          int64  `json:"id"`
				CanSwitch   bool   `json:"can_switch"`
				SwitchBlock string `json:"switch_block"`
			} `json:"spaces"`
		}
		decode(t, e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""), &status)
		for _, sp := range status.Spaces {
			if sp.ID == building.ID {
				return sp.CanSwitch, sp.SwitchBlock
			}
		}
		t.Fatal("the building space is not in the status")
		return false, ""
	}
	if can, block := offered(); !can || block != "" {
		t.Fatalf("a finished build is not offered: %v %q", can, block)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET last_error = $2 WHERE id = $1`, building.ID, batchCleanupPendingMessage); err != nil {
		t.Fatal(err)
	}
	if can, block := offered(); can || block != "pending" {
		t.Fatalf("offered while cleaning: %v %q", can, block)
	}
}

// The check a switch makes can remove the vectors the batch address wrote since it last answered
// like the primary. The switch is then refused: what it counted before the check no longer holds.
func TestSwitchRefusedWhenItsCheckRemovesVectors(t *testing.T) {
	e := newVectorEnv(t)
	batch := llmtest.NewFakeEmbeddings(t, 32)
	e.models.mu.Lock()
	e.models.cfg.BatchEmbedder = llm.NewOpenAIEmbedder(batch.BaseURL(), "fake-embed", "", 0)
	e.models.cfg.BatchHost = strings.TrimPrefix(batch.Server.URL, "http://")
	e.models.mu.Unlock()
	e.upload("operator", sampleDocs, nil)
	e.indexAll()
	if code := e.action("rebuild", "{}"); code != http.StatusOK {
		t.Fatalf("rebuild: %d", code)
	}
	e.indexAll()
	building := e.space("building")
	if e.count(`SELECT count(*) FROM knowledge_embeddings WHERE space_id = $1 AND via_batch`, building.ID) == 0 {
		t.Fatal("the batch address did not fill the build")
	}
	// The batch address now answers other vectors under the same name.
	batch.Seed = 99
	e.module.batchFingerprintMu.Lock()
	e.module.batchCheckedUntil = nil
	e.module.batchFingerprintMu.Unlock()
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET batch_checked_at = now() - interval '1 hour', checked_at = NULL`); err != nil {
		t.Fatal(err)
	}
	rec := e.do("admin", http.MethodPost, "/api/v1/knowledge/index/switch", strings.NewReader(fmt.Sprintf(`{"space_id":%d}`, building.ID)), "application/json")
	removed := e.count(`SELECT count(*) FROM knowledge_embeddings WHERE space_id = $1`, building.ID) < e.count(`SELECT count(*) FROM knowledge_chunks WHERE embed_key IS NOT NULL`)
	if !removed {
		t.Skip("the check removed nothing in this setup: nothing to refuse")
	}
	if rec.Code != http.StatusConflict || e.space("building").ID != building.ID {
		t.Fatalf("switched to a space its own check had just emptied: %d %s", rec.Code, rec.Body.String())
	}
}

// A space's notice reads back as a code and its values, whatever wrote it; text in no known form
// has no code and is shown as it is.
func TestSpaceNoticesAreCodes(t *testing.T) {
	for text, want := range map[string]string{
		spaceErrBatchFallback:      "batch_fallback",
		batchCleanupPendingMessage: "batch_cleanup_pending",
		"fingerprint_mismatch":     "fingerprint_mismatch",
		spaceError(spaceErrBatchMismatch, map[string]any{"removed": 12, "min_cosine": 0.93}):    "batch_mismatch",
		spaceError(spaceErrInputTooLong, map[string]any{"limit": 2045}):                         "input_too_long",
		(&llm.EmbedError{Kind: llm.EmbedRateLimited, Status: 429, Detail: "slow down"}).Error(): "embedding_rate_limited",
		(&llm.EmbedError{Kind: llm.EmbedUnreachable}).Error():                                   "embedding_unreachable",
		"批量地址不可用，已改用主地址":                                                                        "",
		"connection reset by peer":                                                              "",
	} {
		if code, _ := parseSpaceError(text); code != want {
			t.Errorf("%q: code %q, want %q", text, code, want)
		}
	}
	if _, params := parseSpaceError(spaceError(spaceErrInputTooLong, map[string]any{"limit": 2045})); params["limit"] != float64(2045) {
		t.Fatalf("values lost: %v", params)
	}
	if _, params := parseSpaceError((&llm.EmbedError{Kind: llm.EmbedRateLimited, Status: 429, Detail: "slow down"}).Error()); params["status"] != 429 || params["detail"] != "slow down" {
		t.Fatalf("service answer lost: %v", params)
	}
}

// An empty library with a model configured is ready, not "building" at 100% for ever; a library
// whose every chunk was left out is not.
func TestEmptyLibraryIsReady(t *testing.T) {
	if !(indexCounts{}).settled() || (indexCounts{GaveUp: 1}).settled() || (indexCounts{Slow: 2}).settled() || !(indexCounts{Indexed: 1, Slow: 1}).settled() {
		t.Fatal("settled")
	}
	e := newVectorEnv(t)
	e.indexAll()
	var status indexStatus
	if rec := e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""); json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.State != "ready" {
		t.Fatalf("empty library: %s", rec.Body.String())
	}
	// The first documents then go through the usual states.
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	if rec := e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""); json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.State != "ready" || e.unembedded() != 0 {
		t.Fatalf("after the first import: %s", rec.Body.String())
	}
}

// One batch address down does not take another out of use.
func TestBatchOutageIsPerHost(t *testing.T) {
	var outage batchOutage
	outage.Store("gpu-a:11434", 100)
	if outage.Load("gpu-a:11434") != 100 || outage.Load("gpu-b:11434") != 0 {
		t.Fatal("an outage of one host was read for another")
	}
	outage.Store("gpu-a:11434", 0)
	if outage.Load("gpu-a:11434") != 0 {
		t.Fatal("not cleared")
	}
}

// A build the configuration moved away from says so in the status, with the day it is deleted:
// the console must not keep showing it as being built.
func TestStatusShowsAnAbandonedBuild(t *testing.T) {
	e := newVectorEnv(t)
	e.upload("operator", sampleDocs[:1], nil)
	e.indexAll()
	if code := e.action("rebuild", "{}"); code != http.StatusOK {
		t.Fatalf("rebuild: %d", code)
	}
	building := e.space("building")
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET abandoned_at = now() - interval '1 day' WHERE id = $1`, building.ID); err != nil {
		t.Fatal(err)
	}
	type space struct {
		ID          int64      `json:"id"`
		State       string     `json:"state"`
		AbandonedAt *time.Time `json:"abandoned_at"`
		PurgeAt     *time.Time `json:"purge_at"`
	}
	abandoned := func() space {
		t.Helper()
		var status struct {
			Spaces []space `json:"spaces"`
		}
		decode(t, e.do("admin", http.MethodGet, "/api/v1/knowledge/index", nil, ""), &status)
		var found space
		for _, sp := range status.Spaces {
			switch {
			case sp.ID == building.ID:
				found = sp
			case sp.AbandonedAt != nil || sp.PurgeAt != nil:
				t.Fatalf("%s space marked abandoned: %+v", sp.State, sp)
			}
		}
		return found
	}
	// A rebuild of the active space's own model is kept with it: no date to be deleted on, as
	// reconcileSpaces would not delete it.
	if sp := abandoned(); sp.AbandonedAt == nil || sp.PurgeAt != nil {
		t.Fatalf("abandoned rebuild of the active model: %+v", sp)
	}
	// A build of another model goes after the rollback window.
	if _, err := e.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET model = 'another-model' WHERE id = $1`, building.ID); err != nil {
		t.Fatal(err)
	}
	if sp := abandoned(); sp.AbandonedAt == nil || sp.PurgeAt == nil || sp.PurgeAt.Sub(*sp.AbandonedAt) != rollbackWindow {
		t.Fatalf("abandoned build of another model: %+v", sp)
	}
}
