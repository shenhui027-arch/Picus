package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitserver "github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/memory"

	"picus/internal/gitfetch"
	"picus/internal/secrets"
)

// gitServer serves one in-memory repository over smart HTTP, read-only, behind a token.
type gitServer struct {
	t     *testing.T
	repo  *git.Repository
	files billy.Filesystem
	token string
	// sawToken is set once a request carried credentials.
	sawToken atomic.Bool
	// refuse, when set, fails the fetches that want this commit; slow delays them by a second.
	refuse, slow atomic.Value // string
	// fetched counts the fetches that wanted each commit.
	fetchedMu sync.Mutex
	fetched   map[string]int
}

func (g *gitServer) fetches(commit string) int {
	g.fetchedMu.Lock()
	defer g.fetchedMu.Unlock()
	return g.fetched[commit]
}

func (g *gitServer) Load(*transport.Endpoint) (storer.Storer, error) { return g.repo.Storer, nil }

func (g *gitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		g.sawToken.Store(true)
	}
	if _, password, _ := r.BasicAuth(); password != g.token {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	endpoint, _ := transport.NewEndpoint("/")
	session, err := gitserver.NewServer(g).NewUploadPackSession(endpoint, nil)
	if err != nil {
		g.t.Logf("git server: %v", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/info/refs"):
		refs, err := session.AdvertisedReferencesContext(r.Context())
		if err != nil {
			g.t.Logf("git server: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Real servers advertise what an annotated tag points at ("^{}"); go-git's does not.
		for name, hash := range refs.References {
			for peeled := hash; ; {
				tag, err := g.repo.TagObject(peeled)
				if err != nil {
					if peeled != hash {
						refs.Peeled[name] = peeled
					}
					break
				}
				peeled = tag.Target
			}
		}
		refs.Prefix = [][]byte{[]byte("# service=git-upload-pack"), pktline.Flush}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		_ = refs.Encode(w)
	case strings.HasSuffix(r.URL.Path, "/git-upload-pack"):
		request := packp.NewUploadPackRequest()
		if err := request.Decode(r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		g.fetchedMu.Lock()
		if g.fetched == nil {
			g.fetched = map[string]int{}
		}
		for _, want := range request.Wants {
			g.fetched[want.String()]++
		}
		g.fetchedMu.Unlock()
		if slow, _ := g.slow.Load().(string); slow != "" && slices.Contains(request.Wants, plumbing.NewHash(slow)) {
			time.Sleep(time.Second)
		}
		if refuse, _ := g.refuse.Load().(string); refuse != "" && slices.Contains(request.Wants, plumbing.NewHash(refuse)) {
			http.Error(w, "refused by the test", http.StatusInternalServerError)
			return
		}
		// go-git's server cannot cut history; real Git servers can. Serve the whole history and
		// answer the depth request with an empty shallow update, as a server with nothing to cut would.
		request.Capabilities.Delete(capability.Shallow)
		full := *request
		full.Depth = packp.DepthCommits(0)
		response, err := session.UploadPack(r.Context(), &full)
		if err != nil {
			g.t.Logf("git server: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		_ = packp.NewUploadPackResponseWithPackfile(request, response).Encode(w)
	default:
		http.NotFound(w, r)
	}
}

// commit writes the files (nil content removes one) and returns the new commit.
func (g *gitServer) commit(files map[string]*string) string {
	g.t.Helper()
	tree, err := g.repo.Worktree()
	if err != nil {
		g.t.Fatal(err)
	}
	for name, content := range files {
		if content == nil {
			if _, err := tree.Remove(name); err != nil {
				g.t.Fatal(err)
			}
			continue
		}
		f, err := g.files.Create(name)
		if err != nil {
			g.t.Fatal(err)
		}
		_, _ = f.Write([]byte(*content))
		_ = f.Close()
		if _, err := tree.Add(name); err != nil {
			g.t.Fatal(err)
		}
	}
	hash, err := tree.Commit("change", &git.CommitOptions{Author: &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()}})
	if err != nil {
		g.t.Fatal(err)
	}
	return hash.String()
}

func str(s string) *string { return &s }

// newGitServer serves an empty repository over HTTPS (tokens are only sent over HTTPS), with go-git
// trusting the test certificate until the test ends.
func newGitServer(t *testing.T, token string) (*gitServer, *httptest.Server) {
	t.Helper()
	files := memfs.New()
	repo, err := git.Init(memory.NewStorage(), files)
	if err != nil {
		t.Fatal(err)
	}
	server := &gitServer{t: t, repo: repo, files: files, token: token}
	web := httptest.NewTLSServer(server)
	gitfetch.InstallTransport(web.Client().Transport)
	t.Cleanup(func() { web.Close(); gitfetch.InstallTransport(http.DefaultTransport) })
	return server, web
}

// startRepoSync starts the sync loop on an empty set of sources.
func (e *testEnv) startRepoSync() {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), `TRUNCATE knowledge_repos RESTART IDENTITY CASCADE`); err != nil {
		e.t.Fatal(err)
	}
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		e.t.Fatal(err)
	}
	e.module.StartRepoSync(context.Background(), box)
	e.t.Cleanup(func() { e.module.Stop(context.Background()) })
}

type repoList struct {
	Items []Repo `json:"items"`
}

// waitSynced polls the list until the only repository is no longer syncing.
func (e *testEnv) waitSynced() Repo {
	e.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var list repoList
		decode(e.t, e.do("admin", http.MethodGet, "/api/v1/knowledge/repos", nil, ""), &list)
		if len(list.Items) == 1 && list.Items[0].Status != "syncing" {
			return list.Items[0]
		}
	}
	e.t.Fatal("the sync did not finish")
	return Repo{}
}

// A repository is connected, synced, searched, synced again after a change, and removed.
func TestRepositorySourceSyncsIncrementally(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	const token = "test-token-0123456789"
	server, web := newGitServer(t, token)
	// A document imported before repository sources existed, at the path the first source's file will want.
	if _, err := env.pool.Exec(ctx, `INSERT INTO knowledge_documents (title, doc_type, format, path, body, original, size_bytes, sha256, updated_at, imported_by)
		VALUES ('手工文档', 'sop', 'text', 'repos/1/config/conflict.yaml', 'handwritten', 'handwritten', 11, '', now(), 'admin')`); err != nil {
		t.Fatal(err)
	}
	pool := "package pool\n\n// ErrPoolExhausted is returned when no connection is free.\nvar ErrPoolExhausted = errors.New(\"exhausted\")\n"
	server.commit(map[string]*string{
		"internal/pool/pool.go":     str(pool),
		"docs/runbook.md":           str("# 故障处理\n\n连接池耗尽时调大 max_connections。\n"),
		"deploy/legacy.yaml":        str("kind: Deployment\nmetadata:\n  name: retiredgateway\n"),
		"node_modules/dep/index.js": str("const ErrPoolExhausted = 1\n"),
		"assets/logo.conf":          str("\x00\x01\x02 ErrPoolExhausted"),
		"notes/ignored.unknownext":  str("ErrPoolExhausted"),
		"config/conflict.yaml":      str("conflictmarker: true\n"),
	})

	request := func(tok string) string {
		body, _ := json.Marshal(map[string]any{"name": "gateway", "url": web.URL + "/gateway.git", "branch": "master", "token": tok})
		return string(body)
	}
	if rec := env.do("operator", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(request(token)), "application/json"); rec.Code != http.StatusForbidden {
		t.Fatalf("operator created a source: %d", rec.Code)
	}
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(request("wrong")), "application/json"); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "knowledge.repo_auth_failed") {
		t.Fatalf("wrong token: %d %s", rec.Code, rec.Body.String())
	}
	rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(request(token)), "application/json")
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var sealed []byte
	if err := env.pool.QueryRow(ctx, `SELECT token_sealed FROM knowledge_repos`).Scan(&sealed); err != nil || strings.Contains(string(sealed), token) {
		t.Fatalf("token stored unsealed (err %v)", err)
	}

	synced := env.waitSynced()
	if synced.Status != "partial" || synced.Stats.Files != 3 || synced.Stats.SkippedBinary != 1 || synced.Stats.SkippedConflict != 1 || synced.LastSyncedAt == nil ||
		synced.Stats.SyntaxFiles != 1 || synced.Stats.MarkdownFiles != 1 || synced.Stats.LineFiles != 1 {
		t.Fatalf("first sync: %+v", synced)
	}
	var body string
	var owner *int64
	if err := env.pool.QueryRow(ctx, `SELECT body, repo_id FROM knowledge_documents WHERE path = 'repos/1/config/conflict.yaml'`).Scan(&body, &owner); err != nil || body != "handwritten" || owner != nil {
		t.Fatalf("the imported document was taken over: %q %v %v", body, owner, err)
	}
	result, searchRecorder := env.search(q("ErrPoolExhausted") + "&type=code&repo=1")
	if result.Total != 1 {
		t.Fatalf("want the one source file, got %d hits", result.Total)
	}
	hit := result.Items[0]
	if hit.Section != nil || strings.Contains(searchRecorder.Body.String(), `"section_body"`) {
		t.Fatalf("repository hit must not carry a section body: %s", searchRecorder.Body.String())
	}
	if hit.Document.RepoPath != "internal/pool/pool.go" || hit.Document.RepoCommit != synced.LastCommit || hit.Document.Source != "gateway" ||
		hit.Chunk.StartLine == nil || *hit.Chunk.StartLine != 1 || *hit.Chunk.EndLine != 4 || hit.Chunk.Heading != "ErrPoolExhausted" || len(hit.Highlights) == 0 {
		t.Fatalf("hit: %+v chunk %+v", hit.Document, hit.Chunk)
	}
	unchanged := hit.Document

	// One file changes, one goes away, one stays.
	tip := server.commit(map[string]*string{
		"docs/runbook.md":    str("# 故障处理\n\n连接池耗尽时先查 slowquerylog。\n"),
		"deploy/legacy.yaml": nil,
	})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	// The unchanged file is not cut again, and still counts as cut by syntax.
	if synced = env.waitSynced(); synced.Status != "partial" || synced.LastCommit != tip || synced.Stats.Files != 2 || synced.Documents != 2 ||
		synced.Stats.SyntaxFiles != 1 || synced.Stats.MarkdownFiles != 1 || synced.Stats.LineFiles != 0 {
		t.Fatalf("second sync: %+v", synced)
	}
	if result, _ := env.search(q("slowquerylog")); result.Total != 1 || result.Items[0].Document.RepoCommit != tip {
		t.Fatalf("changed file not reindexed: %+v", result.Items)
	}
	if result, _ := env.search(q("retiredgateway")); result.Total != 0 {
		t.Fatal("the removed file is still in the index")
	}
	if result, _ := env.search(q("ErrPoolExhausted")); result.Total != 1 || !result.Items[0].Document.ImportedAt.Equal(unchanged.ImportedAt) || result.Items[0].Document.RepoCommit != tip {
		t.Fatal("the unchanged file was indexed again, or kept its old commit")
	}

	// With the conflicting document gone, a manual sync takes the file in although the branch has not moved.
	if _, err := env.pool.Exec(ctx, `DELETE FROM knowledge_documents WHERE path = 'repos/1/config/conflict.yaml'`); err != nil {
		t.Fatal(err)
	}
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	if synced = env.waitSynced(); synced.Status != "ok" || synced.LastCommit != tip || synced.Stats.Files != 3 || synced.Stats.SkippedConflict != 0 {
		t.Fatalf("manual sync after the conflict went: %+v", synced)
	}

	if rec := env.do("admin", http.MethodDelete, "/api/v1/knowledge/documents/"+itoa(unchanged.ID), nil, ""); rec.Code != http.StatusConflict {
		t.Fatalf("a repository file was deleted on its own: %d", rec.Code)
	}
	if rec := env.do("admin", http.MethodDelete, "/api/v1/knowledge/repos/1", nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	var documents, audits int
	_ = env.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM knowledge_documents), (SELECT count(*) FROM audit_log WHERE action = 'knowledge.repo.delete')`).Scan(&documents, &audits)
	if documents != 0 || audits != 1 {
		t.Fatalf("after delete: %d documents, %d audit rows", documents, audits)
	}
}

// A stored token goes only to the server it was saved for, and never over plain http.
func TestStoredTokenStaysWithItsServer(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	const token = "test-token-0123456789"
	home, homeWeb := newGitServer(t, token)
	home.commit(map[string]*string{"README.md": str("home\n")})
	other, otherWeb := newGitServer(t, "")
	other.commit(map[string]*string{"README.md": str("other\n")})
	send := func(method, target string, body map[string]any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		return env.do("admin", method, target, strings.NewReader(string(data)), "application/json")
	}

	if rec := send(http.MethodPost, "/api/v1/knowledge/repos/check", map[string]any{"url": "http://example.invalid/r.git", "branch": "master", "token": token}); !strings.Contains(rec.Body.String(), "knowledge.repo_token_needs_https") {
		t.Fatalf("token over http: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(http.MethodPost, "/api/v1/knowledge/repos", map[string]any{"name": "home", "url": homeWeb.URL + "/r.git", "branch": "master", "token": token}); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	if rec := send(http.MethodPost, "/api/v1/knowledge/repos/check", map[string]any{"id": 1, "url": otherWeb.URL + "/r.git", "branch": "master"}); rec.Code != http.StatusOK || other.sawToken.Load() {
		t.Fatalf("check sent the stored token elsewhere: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(http.MethodPut, "/api/v1/knowledge/repos/1", map[string]any{"name": "home", "url": otherWeb.URL + "/r.git", "branch": "master"}); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"has_token":true`) {
		t.Fatalf("moving the source kept the token: %d %s", rec.Code, rec.Body.String())
	}
	if synced := env.waitSynced(); synced.Status != "ok" || other.sawToken.Load() {
		t.Fatalf("after the move: %+v, token sent: %v", synced, other.sawToken.Load())
	}
}

// By default, files that commonly hold secrets stay out of the index, whatever their case.
func TestDefaultRulesLeaveOutSecrets(t *testing.T) {
	rules := newRepoRules(Repo{ExcludePaths: defaultRepoExcludes, Extensions: defaultRepoExtensions})
	for _, file := range []string{"config/app.yaml", "deploy/main.tf"} {
		if !rules.match(file) {
			t.Errorf("%s left out", file)
		}
	}
	for _, file := range []string{".env.production.json", "config/secrets.yaml", "deploy/Secret.yml", "k8s/db-secret.yaml",
		"config/credentials.json", "certs/server.pem", "certs/server.key", "ssh/id_rsa.pub", "infra/prod.tfvars.json"} {
		if rules.match(file) {
			t.Errorf("%s indexed", file)
		}
	}
}

// A file that holds the parser (unclosed parentheses make it slow beyond any limit of its own)
// is cut by lines once its worker runs out of time, and the sync goes on to the end.
func TestPathologicalFileDoesNotHoldTheSync(t *testing.T) {
	env := newTestEnv(t)
	env.module.parser.repoTimeout = 2 * time.Second
	env.startRepoSync()
	server, web := newGitServer(t, "")
	server.commit(map[string]*string{
		"web/stuck.js":                     str("x = " + strings.Repeat("(\n", 60000)),
		"srv/server.go":                    str("package srv\n\nfunc Start() {}\n"),
		".github/pull_request_template.md": str("<!--\nDescribe the change.\n-->\n"),
	})
	body, _ := json.Marshal(map[string]any{"name": "web", "url": web.URL + "/web.git", "branch": "master"})
	started := time.Now()
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	if took := time.Since(started); took > 15*time.Second {
		t.Fatalf("the sync took %s", took)
	}
	if synced.Status != "ok" || synced.Stats.Files != 3 || synced.Stats.SyntaxFiles != 1 || synced.Stats.SyntaxFailed != 1 ||
		synced.Stats.LineFiles != 1 || len(synced.Stats.SyntaxFailedPaths) != 1 || synced.Stats.SyntaxFailedPaths[0] != "web/stuck.js" {
		t.Fatalf("sync: %+v", synced)
	}
}

// After an upgrade of how files are cut, a sync cuts again only the files still cut the old way, so
// a sync cut short by its time limit or a restart keeps its progress.
func TestUpgradeRecutsOnlyOutdatedFiles(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	server, web := newGitServer(t, "")
	server.commit(map[string]*string{"a.go": str("package a\n\nfunc A() {}\n"), "b.go": str("package a\n\nfunc B() {}\n")})
	body, _ := json.Marshal(map[string]any{"name": "lib", "url": web.URL + "/lib.git", "branch": "master"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	firstChunk := func(path string) (id int64) {
		t.Helper()
		if err := env.pool.QueryRow(ctx, `SELECT min(c.id) FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id WHERE d.repo_path = $1`, path).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := firstChunk("a.go"), firstChunk("b.go")

	// The version went up, and a sync cut short had cut a.go again but not b.go.
	if _, err := env.pool.Exec(ctx, `UPDATE knowledge_repos SET chunker_version = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE knowledge_documents SET repo_chunker_version = 0 WHERE repo_path = 'b.go'`); err != nil {
		t.Fatal(err)
	}
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("sync: %d", rec.Code)
	}
	env.waitSynced()
	var version int
	_ = env.pool.QueryRow(ctx, `SELECT chunker_version FROM knowledge_repos`).Scan(&version)
	if firstChunk("a.go") != a || firstChunk("b.go") == b || version != repoChunkerVersion {
		t.Fatalf("a.go cut again: %v, b.go cut again: %v, source version %d", firstChunk("a.go") != a, firstChunk("b.go") != b, version)
	}
}

// A server refusing the token (403) or not knowing the repository (404) is told apart from one that
// cannot be reached, as a 401 is (TestStoredTokenStaysWithItsServer covers that one).
func TestRepositoryRefusalsAreClassified(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusForbidden:           "knowledge.repo_auth_failed",
		http.StatusNotFound:            "knowledge.repo_not_found",
		http.StatusInternalServerError: "knowledge.repo_unreachable",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		_, err := probeRepo(t.Context(), repoTarget{url: srv.URL + "/orders.git", branch: "main", token: "secret-token"})
		srv.Close()
		var failure *repoError
		if !errors.As(err, &failure) || failure.code != want || strings.Contains(failure.detail, "secret-token") {
			t.Errorf("%d: %v, want %s", status, err, want)
		}
	}
}
