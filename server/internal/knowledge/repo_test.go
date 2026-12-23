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
	"picus/internal/gitfetch/gitfetchtest"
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

// Start after creating the Git test servers. Cleanup runs in reverse, so Stop joins
// the sync loop before the servers restore go-git's process-wide transport map.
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

// A repository is connected and synced into a code graph, its code is read from the server at the
// published commit, a change moves the graph, and removing the source removes what it left.
func TestRepositorySourceSyncsIncrementally(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	const token = "test-token-0123456789"
	server := gitfetchtest.New(t, gitfetchtest.Options{Token: token})
	env.startRepoSync()
	first := server.Commit("first", map[string]*string{
		"internal/pool/pool.go": str("package pool\n\n// ErrPoolExhausted is returned when no connection is free.\nvar ErrPoolExhausted = errors.New(\"exhausted\")\n"),
		"docs/runbook.md":       str("# 故障处理\n\n连接池耗尽时调大 max_connections。\n"),
	})

	request := func(tok string) string {
		body, _ := json.Marshal(map[string]any{"name": "gateway", "url": server.URL + "/repo.git", "branch": "master", "token": tok})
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
	if synced.Status != "ok" || synced.LastCommit != first || synced.GraphCommit != first || synced.Graph == nil || synced.Graph.Commit != first || synced.LastSyncedAt == nil {
		t.Fatalf("first sync: %+v", synced)
	}
	readPool := func() fileAnswer {
		var file fileAnswer
		decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/file?path=internal/pool/pool.go", nil, ""), &file)
		return file
	}
	if file := readPool(); file.Commit != first || !strings.Contains(file.Text, "ErrPoolExhausted") {
		t.Fatalf("file: %+v", file)
	}
	// The code is read from the server, never copied into the knowledge base.
	if result, _ := env.search(q("ErrPoolExhausted")); result.Total != 0 {
		t.Fatalf("code in the knowledge base: %d hits", result.Total)
	}

	tip := server.Commit("change", map[string]*string{"internal/pool/pool.go": str("package pool\n\nvar ErrPoolClosed = errors.New(\"closed\")\n")})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	if synced = env.waitSynced(); synced.Status != "ok" || synced.LastCommit != tip || synced.GraphCommit != tip || synced.Graph == nil || synced.Graph.Commit != tip {
		t.Fatalf("second sync: %+v", synced)
	}
	if file := readPool(); file.Commit != tip || !strings.Contains(file.Text, "ErrPoolClosed") {
		t.Fatalf("file after the change: %+v", file)
	}

	if rec := env.do("admin", http.MethodDelete, "/api/v1/knowledge/repos/1", nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	var audits int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'knowledge.repo.delete'`).Scan(&audits)
	if audits != 1 {
		t.Fatalf("after delete: %d audit rows", audits)
	}
}

// A stored token goes only to the server it was saved for, and never over plain http.
func TestStoredTokenStaysWithItsServer(t *testing.T) {
	env := newTestEnv(t)
	const token = "test-token-0123456789"
	home, homeWeb := newGitServer(t, token)
	home.commit(map[string]*string{"README.md": str("home\n")})
	other, otherWeb := newGitServer(t, "")
	env.startRepoSync()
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
