package knowledge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/secrets"
)

func newPackTestEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	// Other tests leave per-space vector indexes behind (knowledge_embeddings_space_<id>, typed by
	// their dimensions); the spaces here restart at id 1 and would meet them.
	if _, err := e.pool.Exec(t.Context(), `DO $$ DECLARE i text; BEGIN
		FOR i IN SELECT indexname FROM pg_indexes WHERE indexname LIKE 'knowledge_embeddings_space_%' LOOP EXECUTE 'DROP INDEX ' || quote_ident(i); END LOOP; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `TRUNCATE knowledge_origin, knowledge_import_jobs, knowledge_repos, knowledge_embedding_spaces RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.module.Stop(context.Background()) })
	return e
}

func packFixtureDocuments(e *testEnv) {
	e.t.Helper()
	result := e.upload("admin", []testFile{
		{"runbooks/mysql.md", "---\ntitle: 连接池排查\ntype: runbook\nowner: 数据库组\nservice: orders\nenvironment: prod\nverified: 2026-01-01\nupdated: 2026-01-03\n---\n# 连接池排查\n\n## 数据库\n\n### 操作\n\n连接数满时查看 [手册](../manuals/pool.md#limits) 和 [官网](https://example.org/pool)。\n"},
		{"manuals/pool.md", "---\ntitle: 连接池手册\ntype: manual\nupdated: 2026-01-02\n---\n# 连接池手册\n\n连接数与连接池参数。\n"},
		{"sop/restart.md", "---\ntype: sop\nupdated: 2026-01-01\n---\n# 重启流程\n\n先确认连接已经释放。\n"},
	}, nil)
	if result.Imported != 3 {
		e.t.Fatalf("fixture import: %+v", result)
	}
}

func packFakeSpace(t *testing.T, e *testEnv, fingerprint []float32, state string) embeddingSpace {
	t.Helper()
	var id int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO knowledge_embedding_spaces
		(provider_host, model, dimensions, request_dimensions, max_input_tokens, query_prefix, document_prefix, input_version, fingerprint, state)
		VALUES ('pack-fixture', 'fake-embed', 2, 0, 8192, '', '', $1, $2, $3) RETURNING id`, inputVersion, fingerprint, state).Scan(&id); err != nil {
		t.Fatal(err)
	}
	sp, err := scanSpace(e.pool.QueryRow(t.Context(), `SELECT `+spaceColumns+` FROM knowledge_embedding_spaces WHERE id = $1`, id))
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

func packFillVectors(t *testing.T, e *testEnv, space int64) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO knowledge_embeddings (space_id, embed_key, embedding)
		SELECT DISTINCT $1::bigint, embed_key, ARRAY[1,0]::real[] FROM knowledge_chunks WHERE embed_key IS NOT NULL
		ON CONFLICT DO NOTHING`, space); err != nil {
		t.Fatal(err)
	}
}

func packExportBytes(e *testEnv, input packExportRequest) []byte {
	e.t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := e.do("admin", http.MethodPost, "/api/v1/knowledge/export", bytes.NewReader(body), "application/json")
	if rec.Code != http.StatusOK {
		e.t.Fatalf("export: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "picus-knowledge-") {
		e.t.Fatal("export has no download name")
	}
	return slices.Clone(rec.Body.Bytes())
}

func packUploadResponse(e *testEnv, data []byte, passphrase string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/import", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/gzip")
	if passphrase != "" {
		req.Header.Set("X-Picus-Passphrase", passphrase)
	}
	req.AddCookie(e.sessions["admin"])
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func packUpload(e *testEnv, data []byte, passphrase string) packImportJob {
	e.t.Helper()
	rec := packUploadResponse(e, data, passphrase)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("upload pack: %d %s", rec.Code, rec.Body.String())
	}
	var job packImportJob
	decode(e.t, rec, &job)
	return job
}

func packStart(e *testEnv, id int64, mirror bool) {
	e.t.Helper()
	rec := e.do("admin", http.MethodPost, fmt.Sprintf("/api/v1/knowledge/import/%d/start", id),
		strings.NewReader(fmt.Sprintf(`{"mirror":%t}`, mirror)), "application/json")
	if rec.Code != http.StatusAccepted {
		e.t.Fatalf("start pack: %d %s", rec.Code, rec.Body.String())
	}
}

func packWait(e *testEnv, id int64) packImportJob {
	e.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		rec := e.do("admin", http.MethodGet, fmt.Sprintf("/api/v1/knowledge/import/%d", id), nil, "")
		if rec.Code != http.StatusOK {
			e.t.Fatalf("get pack job: %d %s", rec.Code, rec.Body.String())
		}
		var job packImportJob
		decode(e.t, rec, &job)
		if job.State != "running" {
			// A terminal database row precedes file removal and worker teardown by a few instructions.
			e.module.packMu.Lock()
			run := e.module.packRuns[id]
			e.module.packMu.Unlock()
			if run != nil {
				<-run.done
			}
			return job
		}
	}
	e.t.Fatal("pack import did not finish")
	return packImportJob{}
}

func packComplete(e *testEnv, job packImportJob, mirror bool) packImportJob {
	e.t.Helper()
	packStart(e, job.ID, mirror)
	job = packWait(e, job.ID)
	if job.State != "done" || job.Result == nil {
		e.t.Fatalf("import outcome: %+v", job)
	}
	if _, err := os.Stat(e.module.packFilename(job.ID)); !os.IsNotExist(err) {
		e.t.Fatalf("completed pack retained: %v", err)
	}
	return job
}

func packSearchPaths(e *testEnv) []string {
	e.t.Helper()
	response, _ := e.search("q=" + "%E8%BF%9E%E6%8E%A5")
	paths := []string{}
	for _, hit := range response.Items {
		paths = append(paths, hit.Document.Path)
	}
	return paths
}

func packContent(t *testing.T, data []byte, passphrase string) ([]packDocument, []packLink) {
	t.Helper()
	docs := []packDocument{}
	if _, err := readPack(bytes.NewReader(data), packTrust{passphrase: passphrase}, packVisitor{document: func(d packDocument) error {
		docs = append(docs, d)
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	_, files := packRawFiles(t, data)
	links := []packLink{}
	if _, err := packLines(bytes.NewReader(files["links.jsonl"]), func(line []byte) error {
		var link packLink
		if err := json.Unmarshal(line, &link); err != nil {
			return err
		}
		links = append(links, link)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return docs, links
}

func TestKnowledgePackRoundTrip(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	space := packFakeSpace(t, a, []float32{1, 0, 0, 1}, "active")
	packFillVectors(t, a, space.ID)
	paths := packSearchPaths(a)
	data := packExportBytes(a, packExportRequest{Vectors: true, Passphrase: "离线口令"})
	docsA, linksA := packContent(t, data, "离线口令")
	var exported int
	if err := a.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'knowledge.export'
		AND detail ->> 'vectors' = 'true' AND detail ->> 'signature' = 'true'`).Scan(&exported); err != nil || exported != 1 {
		t.Fatalf("export audit: %d %v", exported, err)
	}
	b := newPackTestEnv(t)
	space = packFakeSpace(t, b, []float32{1, 0, 0, 1}, "active")
	job := packUpload(b, data, "离线口令")
	if job.Plan.Documents.New != 3 || job.Plan.Vectors.Decision != "adopt" || job.Plan.Vectors.AdoptableRatio != 1 {
		t.Fatalf("plan: %+v", job.Plan)
	}
	job = packComplete(b, job, false)
	if job.Result.New != 3 || job.Result.VectorsInserted == 0 || !slices.Equal(paths, packSearchPaths(b)) {
		t.Fatalf("result: %+v paths=%v want=%v", job.Result, packSearchPaths(b), paths)
	}
	docsB, linksB := packContent(t, packExportBytes(b, packExportRequest{}), "")
	if !reflect.DeepEqual(docsA, docsB) || !reflect.DeepEqual(linksA, linksB) {
		t.Fatalf("round trip changed documents or links:\n%+v\n%+v\n%+v\n%+v", docsA, docsB, linksA, linksB)
	}
	var pending, audits int
	if err := b.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_chunks c WHERE c.embed_key IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings e WHERE e.space_id = $1 AND e.embed_key = c.embed_key)`, space.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("chunks need embedding: %d %v", pending, err)
	}
	if err := b.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'knowledge.import'
		AND detail ->> 'state' = 'done' AND detail ->> 'origin' = $1`, job.Origin).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("import audit: %d %v", audits, err)
	}
	for _, role := range []string{"viewer", "operator"} {
		if rec := b.do(role, http.MethodGet, "/api/v1/knowledge/import", nil, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("%s accessed latest import job: %d", role, rec.Code)
		}
		if rec := b.do(role, http.MethodGet, fmt.Sprintf("/api/v1/knowledge/import/%d", job.ID), nil, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("%s accessed import job: %d", role, rec.Code)
		}
		for _, route := range []string{"/api/v1/knowledge/export", "/api/v1/knowledge/import", fmt.Sprintf("/api/v1/knowledge/import/%d/start", job.ID), fmt.Sprintf("/api/v1/knowledge/import/%d/cancel", job.ID)} {
			if rec := b.do(role, http.MethodPost, route, strings.NewReader("{}"), "application/json"); rec.Code != http.StatusForbidden {
				t.Fatalf("%s accessed %s: %d", role, route, rec.Code)
			}
		}
	}
}

func TestKnowledgePackVectorDecisions(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	space := packFakeSpace(t, a, []float32{1, 0, 0, 1}, "active")
	packFillVectors(t, a, space.ID)
	data := packExportBytes(a, packExportRequest{Vectors: true})
	for _, test := range []struct{ name, reason, decision string }{
		{"fingerprint", "fingerprint", "discard"}, {"model", "model_mismatch", "discard"},
		{"no space", "no_model", "discard"}, {"chunker", "chunker_changed", "adopt"}, {"building", "", "adopt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newPackTestEnv(t)
			if test.name != "no space" {
				fingerprint, state := []float32{1, 0, 0, 1}, "active"
				if test.name == "fingerprint" {
					fingerprint = []float32{0, 1, 1, 0}
				}
				if test.name == "building" {
					state = "building"
				}
				sp := packFakeSpace(t, b, fingerprint, state)
				if test.name == "model" {
					if _, err := b.pool.Exec(t.Context(), `UPDATE knowledge_embedding_spaces SET model = 'other-model' WHERE id = $1`, sp.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			input := data
			if test.name == "chunker" {
				mf, files := packRawFiles(t, data)
				mf.ChunkerVersion++
				input = packAssemble(t, mf, files, "")
			}
			job := packUpload(b, input, "")
			if v := job.Plan.Vectors; v.Decision != test.decision || v.Reason != test.reason || test.name == "fingerprint" && v.MinCosine >= .99 || test.name == "chunker" && v.AdoptableRatio != 0 {
				t.Fatalf("vector decision: %+v", v)
			}
			job = packComplete(b, job, false)
			if job.Result.New != 3 || (job.Result.VectorsInserted > 0) != (test.decision == "adopt") {
				t.Fatalf("result: %+v", job.Result)
			}
		})
	}
}

func TestKnowledgePackConflict(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	data := packExportBytes(a, packExportRequest{})
	b := newPackTestEnv(t)
	b.upload("admin", []testFile{{"runbooks/mysql.md", "# 本地连接说明\n\n保留本地正文。"}}, nil)
	job := packUpload(b, data, "")
	if job.Plan.Documents.Conflict != 1 || !slices.Equal(job.Plan.Documents.ConflictPaths, []string{"runbooks/mysql.md"}) {
		t.Fatalf("conflicts: %+v", job.Plan.Documents)
	}
	job = packComplete(b, job, false)
	var body, origin string
	if err := b.pool.QueryRow(t.Context(), `SELECT body, imported_from FROM knowledge_documents WHERE path = 'runbooks/mysql.md'`).Scan(&body, &origin); err != nil || !strings.Contains(body, "保留本地正文") || origin != "" || job.Result.Conflicts != 1 {
		t.Fatalf("local document overwritten: %s %s %+v %v", body, origin, job.Result, err)
	}
}

func TestKnowledgePackInterrupted(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	data := packExportBytes(a, packExportRequest{})
	docs, _ := packContent(t, data, "")
	b := newPackTestEnv(t)
	job := packUpload(b, data, "")
	// Reproduce a crash after the first document committed but before the next document began.
	d := docs[0]
	prepared, err := b.module.prepare(t.Context(), d.Path, d.Original, importDefaults{}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	prepared.importedFrom, prepared.updatedAt = job.Origin, d.UpdatedAt
	if _, _, err := b.module.store.save(t.Context(), prepared); err != nil {
		t.Fatal(err)
	}
	if _, err := b.pool.Exec(t.Context(), `UPDATE knowledge_import_jobs SET state = 'running', started_at = now() WHERE id = $1`, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.module.recoverPackJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	old, err := b.module.store.packJob(t.Context(), job.ID)
	if err != nil || old.State != "interrupted" {
		t.Fatalf("restart state: %+v %v", old, err)
	}
	if _, err := os.Stat(b.module.packFilename(job.ID)); !os.IsNotExist(err) {
		t.Fatalf("interrupted file retained: %v", err)
	}
	job = packUpload(b, data, "")
	if job.Plan.Documents.Same != 1 || job.Plan.Documents.New != 2 {
		t.Fatalf("resume plan: %+v", job.Plan.Documents)
	}
	job = packComplete(b, job, false)
	if job.Result.New != 2 || job.Result.Skipped != 1 {
		t.Fatalf("resume: %+v", job.Result)
	}
}

func packRawFiles(t *testing.T, data []byte) (packManifest, map[string][]byte) {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	var mf packManifest
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "manifest.json" {
			if err := json.Unmarshal(body, &mf); err != nil {
				t.Fatal(err)
			}
		} else {
			files[h.Name] = body
		}
	}
	return mf, files
}

func packAssemble(t *testing.T, manifest packManifest, files map[string][]byte, extra string) []byte {
	t.Helper()
	var output bytes.Buffer
	gz := gzip.NewWriter(&output)
	tr := tar.NewWriter(gz)
	write := func(name string, body []byte) {
		t.Helper()
		if err := tr.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0600, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	write("manifest.json", raw)
	for _, f := range manifest.Files {
		write(f.Name, files[f.Name])
	}
	if extra != "" {
		write(extra, []byte("bad"))
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func packReplaceFile(t *testing.T, manifest *packManifest, files map[string][]byte, name string, data []byte, count int64) {
	t.Helper()
	sum := sha256.Sum256(data)
	for i := range manifest.Files {
		if manifest.Files[i].Name == name {
			manifest.Files[i].SHA256 = hex.EncodeToString(sum[:])
			manifest.Files[i].Bytes, manifest.Files[i].Count = int64(len(data)), count
			files[name] = data
			return
		}
	}
	t.Fatalf("missing pack entry %q", name)
}

func TestKnowledgePackDocumentSizeLimit(t *testing.T) {
	// Avoid base64 and tar copies of a 20 MiB original.
	original := make([]byte, maxFileBytes+1)
	d := packDocument{Path: "large.txt", Type: "manual", Format: "text", UpdatedAt: time.Now(), Original: original[:maxFileBytes]}
	sum := sha256.Sum256(d.Original)
	d.SHA256 = hex.EncodeToString(sum[:])
	m := &Module{}
	if err := m.validatePackDocument(d); err != nil {
		t.Fatalf("file at limit refused: %v", err)
	}
	d.Original = original
	sum = sha256.Sum256(d.Original)
	d.SHA256 = hex.EncodeToString(sum[:])
	var ue *userError
	if err := m.validatePackDocument(d); !errors.As(err, &ue) || ue.code != "knowledge.pack_invalid" {
		t.Fatalf("oversized original accepted: %v", err)
	}
}

func TestKnowledgePackInvalid(t *testing.T) {
	e := newPackTestEnv(t)
	packFixtureDocuments(e)
	space := packFakeSpace(t, e, []float32{1, 0, 0, 1}, "active")
	packFillVectors(t, e, space.ID)
	data := packExportBytes(e, packExportRequest{Vectors: true})
	for _, test := range []struct{ name, passphrase, code string }{
		{"hash", "", "knowledge.pack_invalid"}, {"count", "", "knowledge.pack_invalid"},
		{"unknown", "", "knowledge.pack_invalid"}, {"duplicate", "", "knowledge.pack_invalid"},
		{"zero vector", "", "knowledge.pack_invalid"}, {"uncompressed limit", "", "knowledge.pack_invalid"},
		{"document limit", "", "knowledge.pack_invalid"}, {"repository file limit", "", "knowledge.pack_invalid"},
		{"vector limit", "", "knowledge.pack_invalid"},
		{"unsigned with passphrase", "wrong", "knowledge.pack_signature"}, {"signed without passphrase", "", "knowledge.pack_signature"},
		{"wrong passphrase", "wrong", "knowledge.pack_signature"}, {"new format", "", "knowledge.pack_format"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mf, files := packRawFiles(t, data)
			extra := ""
			switch test.name {
			case "hash":
				files["documents.jsonl"] = bytes.Replace(files["documents.jsonl"], []byte("orders"), []byte("others"), 1)
			case "count":
				mf.Files[0].Count++
			case "unknown":
				extra = "../outside"
			case "duplicate":
				extra = "documents.jsonl"
			case "zero vector":
				clear(files["embeddings.bin"][sha256.Size : sha256.Size+8])
				packReplaceFile(t, &mf, files, "embeddings.bin", files["embeddings.bin"], mf.Files[5].Count)
			case "uncompressed limit":
				mf.Files[0].Bytes = packUncompressedMax / 2
				mf.Files[1].Bytes = packUncompressedMax / 2
			case "document limit":
				mf.Files[0].Count = packDocumentsMax + 1
			case "repository file limit":
				mf.Files[3].Count = packRepoFilesMax + 1
			case "vector limit":
				mf.Files[5].Count = packVectorsMax + 1
			case "signed without passphrase", "wrong passphrase":
				mf.Signature, _ = signManifest(mf, "correct")
			case "new format":
				mf.Format = 2
			}
			rec := packUploadResponse(e, packAssemble(t, mf, files, extra), test.passphrase)
			var failure struct {
				Code string `json:"code"`
			}
			decode(t, rec, &failure)
			if rec.Code != http.StatusBadRequest || failure.Code != test.code {
				t.Fatalf("refusal: %d %s", rec.Code, rec.Body.String())
			}
			if strings.HasSuffix(test.name, "limit") && !strings.Contains(rec.Body.String(), "Max") {
				t.Fatalf("limit not named: %s", rec.Body.String())
			}
			var jobs int
			if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_import_jobs`).Scan(&jobs); err != nil || jobs != 0 {
				t.Fatalf("rejected job retained: %d %v", jobs, err)
			}
			left, err := os.ReadDir(filepath.Join(e.module.dataDir, "kb-import"))
			if err != nil || len(left) != 0 {
				t.Fatalf("rejected pack retained: %v %v", left, err)
			}
		})
	}
}

func TestKnowledgePackCountsActualDocuments(t *testing.T) {
	manifest := packManifest{Format: 1, PackID: strings.Repeat("a", 32), Origin: strings.Repeat("b", 32), ExportedAt: time.Now()}
	files := map[string][]byte{}
	for _, name := range packNames[:4] {
		manifest.Files = append(manifest.Files, packFile{Name: name})
		packReplaceFile(t, &manifest, files, name, nil, 0)
	}
	var docs bytes.Buffer
	for i := range packDocumentsMax + 1 {
		fmt.Fprintf(&docs, "{\"path\":\"%d.txt\"}\n", i)
	}
	packReplaceFile(t, &manifest, files, "documents.jsonl", docs.Bytes(), 0)
	_, err := readPack(bytes.NewReader(packAssemble(t, manifest, files, "")), packTrust{}, packVisitor{})
	var ue *userError
	if !errors.As(err, &ue) || ue.code != "knowledge.pack_invalid" || !strings.Contains(ue.message, "packDocumentsMax") {
		t.Fatalf("actual document count did not enforce the limit: %v", err)
	}
}

func TestKnowledgePackVectorsOnlyForImportedChunks(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	space := packFakeSpace(t, a, []float32{1, 0, 0, 1}, "active")
	packFillVectors(t, a, space.ID)
	data := packExportBytes(a, packExportRequest{Vectors: true})
	b := newPackTestEnv(t)
	space = packFakeSpace(t, b, []float32{1, 0, 0, 1}, "active")
	b.upload("admin", []testFile{{"local.md", "# 仅在目标环境\n\n保留这篇本地文档的独立内容。"}}, nil)
	var localKey string
	if err := b.pool.QueryRow(t.Context(), `SELECT encode(c.embed_key, 'hex') FROM knowledge_chunks c
		JOIN knowledge_documents d ON d.id = c.document_id WHERE d.path = 'local.md' AND c.embed_key IS NOT NULL LIMIT 1`).Scan(&localKey); err != nil {
		t.Fatal(err)
	}
	manifest, files := packRawFiles(t, data)
	docs, _ := packContent(t, data, "")
	docs[0].EmbedKeys = append(docs[0].EmbedKeys, localKey)
	var documents, vectors bytes.Buffer
	for _, doc := range docs {
		if err := json.NewEncoder(&documents).Encode(doc); err != nil {
			t.Fatal(err)
		}
	}
	packReplaceFile(t, &manifest, files, "documents.jsonl", documents.Bytes(), int64(len(docs)))
	vectors.Write(files["embeddings.bin"])
	key, err := hex.DecodeString(localKey)
	if err != nil {
		t.Fatal(err)
	}
	vectors.Write(key)
	if err := binary.Write(&vectors, binary.LittleEndian, []float32{3, 4}); err != nil {
		t.Fatal(err)
	}
	packReplaceFile(t, &manifest, files, "embeddings.bin", vectors.Bytes(), manifest.Files[5].Count+1)
	data = packAssemble(t, manifest, files, "")
	if _, err := readPack(bytes.NewReader(data), packTrust{}, packVisitor{vector: func(k []byte, v []float32) error {
		if bytes.Equal(k, key) && (v[0] != .6 || v[1] != .8) {
			t.Fatalf("vector not normalized: %v", v)
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		job := packComplete(b, packUpload(b, data, ""), false)
		if job.Result.VectorsInserted == 0 || attempt == 1 && job.Result.Skipped != len(docs) {
			t.Fatalf("imported chunks did not adopt vectors: %+v", job.Result)
		}
		var unexpected, pending int
		if err := b.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_embeddings
			WHERE space_id = $1 AND embed_key = decode($2, 'hex')`, space.ID, localKey).Scan(&unexpected); err != nil || unexpected != 0 {
			t.Fatalf("local vector injected: %d %v", unexpected, err)
		}
		if err := b.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_chunks c
			JOIN knowledge_documents d ON d.id = c.document_id WHERE d.imported_from = $1 AND c.embed_key IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings e WHERE e.space_id = $2 AND e.embed_key = c.embed_key)`, job.Origin, space.ID).Scan(&pending); err != nil || pending != 0 {
			t.Fatalf("imported vectors missing: %d %v", pending, err)
		}
		if attempt == 0 {
			if _, err := b.pool.Exec(t.Context(), `DELETE FROM knowledge_embeddings WHERE space_id = $1`, space.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestKnowledgePackDocumentFailuresContinue(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	data := packExportBytes(a, packExportRequest{})
	manifest, files := packRawFiles(t, data)
	docs, _ := packContent(t, data, "")
	docs[0].Original = []byte{0xff, 0xfe, 'a', 0}
	sum := sha256.Sum256(docs[0].Original)
	docs[0].SHA256 = hex.EncodeToString(sum[:])
	var documents bytes.Buffer
	for _, doc := range docs {
		if err := json.NewEncoder(&documents).Encode(doc); err != nil {
			t.Fatal(err)
		}
	}
	packReplaceFile(t, &manifest, files, "documents.jsonl", documents.Bytes(), int64(len(docs)))
	b := newPackTestEnv(t)
	job := packComplete(b, packUpload(b, packAssemble(t, manifest, files, ""), ""), false)
	if job.Result.New != 2 || job.Result.Failed != 1 || len(job.Result.Failures) != 1 ||
		job.Result.Failures[0].Path != docs[0].Path || job.Result.Failures[0].Error == "" || job.Progress.Done != 3 {
		t.Fatalf("document failure stopped import: %+v", job)
	}
	job = packComplete(b, packUpload(b, data, ""), false)
	if job.Result.New != 1 || job.Result.Skipped != 2 || job.Result.Failed != 0 {
		t.Fatalf("document failure was not retryable: %+v", job.Result)
	}
}

func TestKnowledgePackDocumentFailureCap(t *testing.T) {
	result := packImportResult{}
	for i := range 101 {
		if !result.failDocument(fmt.Sprintf("%d.md", i), userErrorf("无法解析")) {
			t.Fatal("document failure not recorded")
		}
	}
	if result.Failed != 101 || len(result.Failures) != 100 || result.Failures[99].Path != "99.md" {
		t.Fatalf("failure cap: %+v", result)
	}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, errors.New("database unavailable")} {
		if result.failDocument("infrastructure.md", err) {
			t.Fatalf("infrastructure failure was swallowed: %v", err)
		}
	}
}

func TestKnowledgePackNoCredentials(t *testing.T) {
	e := newPackTestEnv(t)
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	const token = "private-repository-credential-123456789"
	sealed, err := box.Seal(repoTokenPurpose, []byte(token))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.store.createRepo(t.Context(), repoInput{name: "app", url: "https://user:password@git.example.org/app.git", branch: "main",
		includePaths: []string{}, excludePaths: []string{}, extensions: []string{"go"}, notesPaths: defaultRepoNotesPaths}, sealed, "admin"); err != nil {
		t.Fatal(err)
	}
	data := packExportBytes(e, packExportRequest{Repos: []string{"app"}})
	_, files := packRawFiles(t, data)
	var plain bytes.Buffer
	for _, data := range files {
		plain.Write(data)
	}
	for _, secret := range []string{token, "token", "sealed", "user:password"} {
		if bytes.Contains(data, []byte(secret)) || bytes.Contains(plain.Bytes(), []byte(secret)) {
			t.Fatalf("pack contains credential field or value %q", secret)
		}
	}
	var repo packRepo
	if err := json.Unmarshal(bytes.TrimSpace(files["repos.jsonl"]), &repo); err != nil || repo.URL != "https://git.example.org/app.git" {
		t.Fatalf("exported URL: %+v %v", repo, err)
	}
}

func TestKnowledgePackMirror(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	first := packExportBytes(a, packExportRequest{})
	var id int64
	if err := a.pool.QueryRow(t.Context(), `SELECT id FROM knowledge_documents WHERE path = 'sop/restart.md'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := a.module.store.remove(t.Context(), id, "admin"); err != nil {
		t.Fatal(err)
	}
	newer := packExportBytes(a, packExportRequest{})
	b := newPackTestEnv(t)
	packComplete(b, packUpload(b, first, ""), false)
	job := packUpload(b, newer, "")
	if job.Plan.Mirror.Count != 1 || !slices.Equal(job.Plan.Mirror.Paths, []string{"sop/restart.md"}) {
		t.Fatalf("mirror preview: %+v", job.Plan.Mirror)
	}
	job = packComplete(b, job, false)
	if job.Result.Deleted != 0 || len(packSearchPaths(b)) != 3 {
		t.Fatalf("deleted without mirror: %+v", job.Result)
	}
	job = packComplete(b, packUpload(b, newer, ""), true)
	if job.Result.Deleted != 1 || len(packSearchPaths(b)) != 2 {
		t.Fatalf("mirror did not delete: %+v", job.Result)
	}
	// A local upload after preview revokes the origin's right to delete this path.
	packComplete(b, packUpload(b, first, ""), false)
	job = packUpload(b, newer, "")
	b.upload("admin", []testFile{{"sop/restart.md", "# 本地接管\n\n连接保留。"}}, nil)
	job = packComplete(b, job, true)
	if job.Result.Deleted != 0 || len(packSearchPaths(b)) != 3 {
		t.Fatalf("mirror deleted a newly local document: %+v", job.Result)
	}
}

func TestKnowledgePackOfflineRepo(t *testing.T) {
	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	a := newPackTestEnv(t)
	r, err := a.module.store.createRepo(t.Context(), repoInput{name: "app", url: server.URL + "/app.git", branch: "main", version: "v1.0.0",
		includePaths: []string{}, excludePaths: []string{}, extensions: []string{"go"}, notesPaths: defaultRepoNotesPaths}, nil, "admin")
	if err != nil {
		t.Fatal(err)
	}
	stats := RepoStats{}
	budget := &indexBudget{files: &stats.Files, chunks: &stats.Chunks, maxFiles: repoFilesMax, maxChunks: repoChunksMax, stats: &stats, countChunker: true}
	commit := strings.Repeat("b", 40)
	indexed, err := a.module.indexRepoFile(t.Context(), r, nil, budget, commit, "pool.go", strings.Repeat("a", 40), func() ([]byte, error) {
		return []byte("package pool\n\n// Acquire returns a connection.\nfunc Acquire() string { return \"connection\" }\n"), nil
	})
	if err != nil || !indexed {
		t.Fatalf("fixture code: %t %v", indexed, err)
	}
	if err := a.module.store.finishSync(t.Context(), r.ID, repoSyncResult{commit: commit, version: "v1.0.0", stats: stats}, nil); err != nil {
		t.Fatal(err)
	}
	space := packFakeSpace(t, a, []float32{1, 0, 0, 1}, "active")
	packFillVectors(t, a, space.ID)
	data := packExportBytes(a, packExportRequest{Repos: []string{"app"}, Vectors: true})
	existing, err := a.module.store.repoFiles(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	stats = RepoStats{}
	budget = &indexBudget{files: &stats.Files, chunks: &stats.Chunks, maxFiles: repoFilesMax, maxChunks: repoChunksMax, stats: &stats, countChunker: true}
	nextCommit := strings.Repeat("d", 40)
	indexed, err = a.module.indexRepoFile(t.Context(), r, existing, budget, nextCommit, "client.go", strings.Repeat("c", 40), func() ([]byte, error) {
		return []byte("package pool\n\nfunc Connect() string { return \"new connection\" }\n"), nil
	})
	if err != nil || !indexed {
		t.Fatalf("fixture update: %t %v", indexed, err)
	}
	if err := a.module.store.finishFiles(t.Context(), r.ID, []int64{existing["pool.go"].id}, nextCommit, []string{"client.go"}); err != nil {
		t.Fatal(err)
	}
	if err := a.module.store.finishSync(t.Context(), r.ID, repoSyncResult{commit: nextCommit, version: "v1.1.0", stats: stats}, nil); err != nil {
		t.Fatal(err)
	}
	packFillVectors(t, a, space.ID)
	newer := packExportBytes(a, packExportRequest{Repos: []string{"app"}, Vectors: true})
	b := newPackTestEnv(t)
	space = packFakeSpace(t, b, []float32{1, 0, 0, 1}, "active")
	job := packComplete(b, packUpload(b, data, ""), false)
	rows, err := b.module.store.listRepos(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("offline sources: %+v %v", rows, err)
	}
	repo := rows[0]
	if !repo.Offline || repo.HasToken || repo.IntervalMinutes != 0 || repo.LastSyncedAt != nil || repo.LastCommit != commit || repo.Version != "v1.0.0" || job.Result.Repos != 1 {
		t.Fatalf("offline source: %+v result=%+v", repo, job.Result)
	}
	if job.Result.VectorsInserted == 0 {
		t.Fatalf("offline source vectors missing: %+v", job.Result)
	}
	if repo.VectorEnabled {
		t.Fatalf("offline import turned on vector indexing the source had off: %+v", repo)
	}
	search, _ := b.search("q=connection&type=code")
	if search.Total != 1 || search.Items[0].Document.RepoPath != "pool.go" {
		t.Fatalf("offline file is not searchable: %+v", search)
	}
	var defs definitionsResponse
	decode(t, b.do("viewer", http.MethodGet, fmt.Sprintf("/api/v1/knowledge/symbols/definitions?repo=%d&name=Acquire", repo.ID), nil, ""), &defs)
	if defs.Total != 1 || defs.Items[0].Path != "pool.go" {
		t.Fatalf("offline definitions: %+v", defs)
	}
	for _, request := range []struct{ method, target, body string }{
		{http.MethodPost, fmt.Sprintf("/api/v1/knowledge/repos/%d/sync", repo.ID), "{}"},
		{http.MethodPost, "/api/v1/knowledge/repos/check", fmt.Sprintf(`{"id":%d,"url":%q,"branch":"main"}`, repo.ID, repo.URL)},
		{http.MethodPost, "/api/v1/knowledge/repos/check", fmt.Sprintf(`{"id":%d}`, repo.ID)},
		{http.MethodPut, fmt.Sprintf("/api/v1/knowledge/repos/%d", repo.ID), `{"name":"app","url":"https://example.org/new.git"}`},
		{http.MethodGet, fmt.Sprintf("/api/v1/knowledge/repos/%d/versions", repo.ID), ""},
		{http.MethodPost, fmt.Sprintf("/api/v1/knowledge/repos/%d/history/check", repo.ID), "{}"},
	} {
		rec := b.do("admin", request.method, request.target, strings.NewReader(request.body), "application/json")
		var failure struct {
			Code string `json:"code"`
		}
		decode(t, rec, &failure)
		if failure.Code != "knowledge.repo_offline" {
			t.Fatalf("offline route allowed: %s %d %s", request.target, rec.Code, rec.Body.String())
		}
	}
	if _, err := b.pool.Exec(t.Context(), `UPDATE knowledge_repos SET sync_requested = true, next_sync_at = now() WHERE id = $1`, repo.ID); err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := b.module.store.claimRepo(t.Context()); err != nil || claimed {
		t.Fatalf("claimed offline source: %t %v", claimed, err)
	}
	if history := b.module.presentRepo(repo.Repo).History; history.Status != "unavailable" || history.Reason != "offline" {
		t.Fatalf("offline history: %+v", history)
	}
	job = packUpload(b, newer, "")
	if len(job.Plan.Repos) != 1 || job.Plan.Repos[0].Decision != "update" || job.Plan.Repos[0].Files != 1 {
		t.Fatalf("offline update plan: %+v", job.Plan.Repos)
	}
	job = packComplete(b, job, false)
	if job.Result.VectorsInserted == 0 {
		t.Fatalf("updated offline source vectors missing: %+v", job.Result)
	}
	files, err := b.module.store.repoFiles(t.Context(), repo.ID)
	if err != nil || len(files) != 1 || files["client.go"].id == 0 || files["pool.go"].id != 0 {
		t.Fatalf("offline files not replaced: %+v %v", files, err)
	}
	decode(t, b.do("viewer", http.MethodGet, fmt.Sprintf("/api/v1/knowledge/symbols/definitions?repo=%d&name=Connect", repo.ID), nil, ""), &defs)
	if defs.Total != 1 || defs.Items[0].Path != "client.go" {
		t.Fatalf("updated offline definitions: %+v", defs)
	}
	// A pack of another source under the same name leaves this one alone.
	if _, err := b.pool.Exec(t.Context(), `UPDATE knowledge_repos SET url = 'https://elsewhere.example/app.git' WHERE id = $1`, repo.ID); err != nil {
		t.Fatal(err)
	}
	job = packUpload(b, data, "")
	if len(job.Plan.Repos) != 1 || job.Plan.Repos[0].Decision != "skip" {
		t.Fatalf("same name, other source plan: %+v", job.Plan.Repos)
	}
	packComplete(b, job, false)
	if files, err := b.module.store.repoFiles(t.Context(), repo.ID); err != nil || len(files) != 1 || files["client.go"].id == 0 {
		t.Fatalf("other source replaced files: %+v %v", files, err)
	}
	rename := b.do("admin", http.MethodPut, fmt.Sprintf("/api/v1/knowledge/repos/%d", repo.ID), strings.NewReader(`{"name":"离线应用"}`), "application/json")
	if rename.Code != http.StatusOK {
		t.Fatalf("offline rename: %d %s", rename.Code, rename.Body.String())
	}
	if rec := b.do("admin", http.MethodDelete, fmt.Sprintf("/api/v1/knowledge/repos/%d", repo.ID), nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("offline delete: %d %s", rec.Code, rec.Body.String())
	}
	c := newPackTestEnv(t)
	packFakeSpace(t, c, []float32{1, 0, 0, 1}, "active")
	online, err := c.module.store.createRepo(t.Context(), repoInput{name: "app", url: server.URL + "/local.git", branch: "main",
		includePaths: []string{}, excludePaths: []string{}, extensions: []string{"go"}, notesPaths: defaultRepoNotesPaths}, nil, "admin")
	if err != nil {
		t.Fatal(err)
	}
	job = packUpload(c, newer, "")
	if len(job.Plan.Repos) != 1 || job.Plan.Repos[0].Decision != "skip" {
		t.Fatalf("online source plan: %+v", job.Plan.Repos)
	}
	job = packComplete(c, job, false)
	kept, err := c.module.store.repo(t.Context(), online.ID)
	files, fileErr := c.module.store.repoFiles(t.Context(), online.ID)
	if err != nil || fileErr != nil || kept.Offline || kept.URL != online.URL || len(files) != 0 || job.Result.Repos != 0 || job.Result.VectorsInserted != 0 {
		t.Fatalf("online source changed: %+v %+v %v %v", kept, job.Result, err, fileErr)
	}
	if fetches.Load() != 0 {
		t.Fatalf("offline import fetched Git %d times", fetches.Load())
	}
}

func TestKnowledgePackCancel(t *testing.T) {
	a := newPackTestEnv(t)
	files := []testFile{}
	for i := range 8 {
		files = append(files, testFile{fmt.Sprintf("manuals/%d.md", i), fmt.Sprintf("# 文件 %d\n\n连接检查。", i)})
	}
	if result := a.upload("admin", files, nil); result.Imported != len(files) {
		t.Fatalf("fixture: %+v", result)
	}
	data := packExportBytes(a, packExportRequest{})
	b := newPackTestEnv(t)
	job := packUpload(b, data, "")
	b.module.parser = testParser(t, "slow", discardLog(), testMarkersEnv+"="+t.TempDir())
	packStart(b, job.ID, false)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var n int
		if err := b.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_documents`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no document committed before cancellation")
		}
	}
	latest := b.do("admin", http.MethodGet, "/api/v1/knowledge/import", nil, "")
	var current packImportJob
	decode(t, latest, &current)
	if latest.Code != http.StatusOK || current.ID != job.ID || current.State != "running" {
		t.Fatalf("running job not recoverable: %d %+v", latest.Code, current)
	}
	rec := b.do("admin", http.MethodPost, fmt.Sprintf("/api/v1/knowledge/import/%d/cancel", job.ID), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	decode(t, rec, &job)
	if job.State != "cancelled" {
		t.Fatalf("cancel state: %+v", job)
	}
	if _, err := os.Stat(b.module.packFilename(job.ID)); !os.IsNotExist(err) {
		t.Fatalf("cancelled pack retained: %v", err)
	}
	b.module.parser = testParser(t, "parse", discardLog())
	job = packUpload(b, data, "")
	if job.Plan.Documents.Same == 0 || job.Plan.Documents.New == 0 {
		t.Fatalf("cancel did not leave resumable work: %+v", job.Plan.Documents)
	}
	packComplete(b, job, false)
}

func TestKnowledgePackJobFiles(t *testing.T) {
	a := newPackTestEnv(t)
	packFixtureDocuments(a)
	data := packExportBytes(a, packExportRequest{})
	b := newPackTestEnv(t)
	if rec := b.do("admin", http.MethodGet, "/api/v1/knowledge/import", nil, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "null" {
		t.Fatalf("empty latest job: %d %s", rec.Code, rec.Body.String())
	}
	expired := packUpload(b, data, "")
	if _, err := b.pool.Exec(t.Context(), `UPDATE knowledge_import_jobs SET created_at = now() - interval '2 hours' WHERE id = $1`, expired.ID); err != nil {
		t.Fatal(err)
	}
	checked := packUpload(b, data, "")
	latest := b.do("admin", http.MethodGet, "/api/v1/knowledge/import", nil, "")
	var current packImportJob
	decode(t, latest, &current)
	if latest.Code != http.StatusOK || current.ID != checked.ID || current.State != "checked" {
		t.Fatalf("checked job not recoverable: %d %+v", latest.Code, current)
	}
	if rec := b.do("admin", http.MethodGet, fmt.Sprintf("/api/v1/knowledge/import/%d", expired.ID), nil, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expired preview retained: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(b.module.packFilename(expired.ID)); !os.IsNotExist(err) {
		t.Fatalf("expired pack retained: %v", err)
	}
	rec := b.do("admin", http.MethodPost, fmt.Sprintf("/api/v1/knowledge/import/%d/cancel", checked.ID), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel checked job: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(b.module.packFilename(checked.ID)); !os.IsNotExist(err) {
		t.Fatalf("cancelled preview retained: %v", err)
	}
	failed := packUpload(b, data, "")
	if err := os.WriteFile(b.module.packFilename(failed.ID), []byte("damaged after precheck"), 0600); err != nil {
		t.Fatal(err)
	}
	packStart(b, failed.ID, false)
	failed = packWait(b, failed.ID)
	if failed.State != "failed" || failed.Error == "" {
		t.Fatalf("failed job: %+v", failed)
	}
	if _, err := os.Stat(b.module.packFilename(failed.ID)); !os.IsNotExist(err) {
		t.Fatalf("failed pack retained: %v", err)
	}
	retry := packUpload(b, data, "")
	if retry.ID == failed.ID {
		t.Fatal("retry reused a failed job")
	}
	packComplete(b, retry, false)
	if rec := b.do("admin", http.MethodGet, "/api/v1/knowledge/import", nil, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "null" {
		t.Fatalf("terminal job returned as unfinished: %d %s", rec.Code, rec.Body.String())
	}
}

func TestKnowledgePackExportScope(t *testing.T) {
	e := newPackTestEnv(t)
	packFixtureDocuments(e)
	e.upload("admin", []testFile{{"cases/example.md", "---\ntype: case\n---\n# 历史案例\n\n连接检查。"}}, nil)
	rec := e.do("admin", http.MethodPost, "/api/v1/knowledge/export", strings.NewReader(`{"types":["Runbook"],"path_prefix":"runbooks/","vectors":true}`), "application/json")
	if rec.Code != http.StatusOK || rec.Header().Get("X-Picus-Vectors") != "none" {
		t.Fatalf("content-only export: %d %s", rec.Code, rec.Body.String())
	}
	read, err := readPack(bytes.NewReader(rec.Body.Bytes()), packTrust{}, packVisitor{})
	if err != nil || len(read.manifest.Files) != 4 || read.manifest.Files[0].Count != 1 {
		t.Fatalf("export scope: %+v %v", read.manifest, err)
	}
	docs, _ := packContent(t, packExportBytes(e, packExportRequest{}), "")
	if len(docs) != 3 {
		t.Fatalf("default export included a case: %+v", docs)
	}
}
