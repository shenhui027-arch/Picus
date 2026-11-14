package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitserver "github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/memory"

	"picus/internal/secrets"
)

// gitServer serves one in-memory repository over smart HTTP, read-only, behind a token.
type gitServer struct {
	t     *testing.T
	repo  *git.Repository
	files billy.Filesystem
	token string
}

func (g *gitServer) Load(*transport.Endpoint) (storer.Storer, error) { return g.repo.Storer, nil }

func (g *gitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
		refs.Prefix = [][]byte{[]byte("# service=git-upload-pack"), pktline.Flush}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		_ = refs.Encode(w)
	case strings.HasSuffix(r.URL.Path, "/git-upload-pack"):
		request := packp.NewUploadPackRequest()
		if err := request.Decode(r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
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

type repoList struct {
	Items []Repo `json:"items"`
}

// waitSynced polls the list until the only repository is no longer syncing.
func (e *testEnv) waitSynced() Repo {
	e.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var list repoList
		decode(e.t, e.do("viewer", http.MethodGet, "/api/v1/knowledge/repos", nil, ""), &list)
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
	if _, err := env.pool.Exec(ctx, `TRUNCATE knowledge_repos RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	env.module.StartRepoSync(ctx, box)
	t.Cleanup(func() { env.module.Stop(context.Background()) })

	const token = "test-token-0123456789"
	files := memfs.New()
	repo, err := git.Init(memory.NewStorage(), files)
	if err != nil {
		t.Fatal(err)
	}
	server := &gitServer{t: t, repo: repo, files: files, token: token}
	web := httptest.NewServer(server)
	t.Cleanup(web.Close)
	pool := "package pool\n\n// ErrPoolExhausted is returned when no connection is free.\nvar ErrPoolExhausted = errors.New(\"exhausted\")\n"
	server.commit(map[string]*string{
		"internal/pool/pool.go":     str(pool),
		"docs/runbook.md":           str("# 故障处理\n\n连接池耗尽时调大 max_connections。\n"),
		"deploy/legacy.yaml":        str("kind: Deployment\nmetadata:\n  name: retiredgateway\n"),
		"node_modules/dep/index.js": str("const ErrPoolExhausted = 1\n"),
		"assets/logo.conf":          str("\x00\x01\x02 ErrPoolExhausted"),
		"notes/ignored.unknownext":  str("ErrPoolExhausted"),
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
	if synced.Status != "ok" || synced.Stats.Files != 3 || synced.Stats.SkippedBinary != 1 || synced.LastSyncedAt == nil {
		t.Fatalf("first sync: %+v", synced)
	}
	result, _ := env.search(q("ErrPoolExhausted") + "&type=code&repo=1")
	if result.Total != 1 {
		t.Fatalf("want the one source file, got %d hits", result.Total)
	}
	hit := result.Items[0]
	if hit.Document.RepoPath != "internal/pool/pool.go" || hit.Document.RepoCommit != synced.LastCommit || hit.Document.Source != "gateway" ||
		hit.Chunk.StartLine == nil || *hit.Chunk.StartLine != 1 || *hit.Chunk.EndLine != 4 || len(hit.Highlights) == 0 {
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
	if synced = env.waitSynced(); synced.Status != "ok" || synced.LastCommit != tip || synced.Stats.Files != 2 || synced.Documents != 2 {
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
