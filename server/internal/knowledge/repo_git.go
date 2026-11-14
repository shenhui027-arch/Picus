package knowledge

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/go-git/go-billy/v5/osfs"
	git "github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitclient "github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/memory"

	"picus/internal/httpapi"
)

// Git is spoken read-only: this file lists references and fetches one or two commits, nothing else.
// All of it goes through one HTTP client, which sends a request only to the host of the
// repository being read, does not follow redirects and counts what it receives.

// egress is what one check or sync may do on the network.
type egress struct {
	origin     string       // scheme://host:port the requests may go to
	remaining  atomic.Int64 // bytes it may still receive
	redirected atomic.Bool
	tooLarge   atomic.Bool
}

type egressKey struct{}

type repoTransport struct{ next http.RoundTripper }

func (t repoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	e, _ := req.Context().Value(egressKey{}).(*egress)
	if e == nil || origin(req.URL) != e.origin {
		return nil, errors.New("request outside the configured repository host refused")
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 3 {
		resp.Body.Close()
		e.redirected.Store(true)
		return nil, errors.New("the server answered with a redirect")
	}
	resp.Body = &countedBody{ReadCloser: resp.Body, e: e}
	return resp, nil
}

type countedBody struct {
	io.ReadCloser
	e *egress
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.e.remaining.Add(-int64(n)) < 0 {
		b.e.tooLarge.Store(true)
		return 0, errors.New("the repository is larger than the transfer limit")
	}
	return n, err
}

func init() { installGitTransport(http.DefaultTransport) }

// installGitTransport routes go-git's HTTP(S) through repoTransport over next. Tests pass the
// transport of a TLS test server, which trusts its certificate.
func installGitTransport(next http.RoundTripper) {
	c := githttp.NewClient(&http.Client{Transport: repoTransport{next: next}, CheckRedirect: httpapi.NoRedirect})
	gitclient.InstallProtocol("http", c)
	gitclient.InstallProtocol("https", c)
}

// origin is scheme://host:port with the scheme's default port written out, so https://h and
// https://h:443 compare equal (go-git drops a default port when it builds request URLs).
func origin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// sameOrigin reports whether two repository addresses lead to the same server: a stored token
// may only ever be sent to the origin it was saved for.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && origin(ua) == origin(ub)
}

// repoTarget is what to read: a validated URL, branch and version (a tag, or ""), and the token if
// there is one.
type repoTarget struct{ url, branch, version, token string }

func (t repoTarget) auth() transport.AuthMethod {
	if t.token == "" {
		return nil
	}
	// Git services take a token as the password of any user name.
	return &githttp.BasicAuth{Username: "git", Password: t.token}
}

func (t repoTarget) egress(ctx context.Context) (context.Context, *egress) {
	e := &egress{}
	if u, err := url.Parse(t.url); err == nil {
		e.origin = origin(u)
	}
	e.remaining.Store(repoTransferMax)
	return context.WithValue(ctx, egressKey{}, e), e
}

// fail turns a Git failure into the reason shown to the administrator.
func (t repoTarget) fail(ctx context.Context, e *egress, err error) error {
	detail := err.Error()
	if t.token != "" {
		detail = strings.ReplaceAll(detail, t.token, "***")
	}
	detail = truncateRunes(detail, repoErrorMaxRunes)
	code := "knowledge.repo_unreachable"
	switch {
	case e.redirected.Load():
		code = "knowledge.repo_redirected"
	case e.tooLarge.Load():
		code = "knowledge.repo_too_large"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		code = "knowledge.repo_timeout"
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		code = "knowledge.repo_auth_failed"
	case errors.Is(err, transport.ErrRepositoryNotFound):
		code = "knowledge.repo_not_found"
	case errors.Is(err, transport.ErrEmptyRemoteRepository), errors.Is(err, errBranchNotFound):
		code = "knowledge.repo_branch_not_found"
	case errors.Is(err, errVersionNotFound):
		code = "knowledge.repo_version_not_found"
	}
	// A recognised reason says it all; the raw text (often a server's HTML error page) only helps
	// when the reason is unknown.
	if code != "knowledge.repo_unreachable" {
		detail = ""
	}
	return &repoError{code: code, detail: detail}
}

var (
	errBranchNotFound  = errors.New("the branch does not exist")
	errVersionNotFound = errors.New("the version tag does not exist")
)

// repoRefs is what a probe found: the commit the branch points at, the commit the version tag
// points at (annotated tags peeled; "" without a version) and the tags, newest version first.
type repoRefs struct {
	branch, version string
	tags            []string
}

// code is the commit the code is indexed at.
func (r repoRefs) code() string {
	if r.version != "" {
		return r.version
	}
	return r.branch
}

// probeRepo asks the server for its references. It is the connectivity check, and what a sync does
// first to see whether anything changed.
func probeRepo(ctx context.Context, t repoTarget) (repoRefs, error) {
	ctx, e := t.egress(ctx)
	remote := git.NewRemote(memory.NewStorage(), &gitconfig.RemoteConfig{Name: "origin", URLs: []string{t.url}})
	refs, err := remote.ListContext(ctx, &git.ListOptions{Auth: t.auth(), PeelingOption: git.AppendPeeled})
	if err != nil {
		return repoRefs{}, t.fail(ctx, e, err)
	}
	var out repoRefs
	tags := map[string]string{}
	peeled := map[string]string{}
	for _, ref := range refs {
		name := ref.Name()
		switch {
		case name == plumbing.NewBranchReferenceName(t.branch):
			out.branch = ref.Hash().String()
		case name.IsTag():
			tag := name.Short()
			if base, ok := strings.CutSuffix(tag, "^{}"); ok {
				peeled[base] = ref.Hash().String()
			} else {
				tags[tag] = ref.Hash().String()
			}
		}
	}
	if out.branch == "" {
		return repoRefs{}, t.fail(ctx, e, errBranchNotFound)
	}
	if t.version != "" {
		if _, ok := tags[t.version]; !ok {
			return repoRefs{}, t.fail(ctx, e, errVersionNotFound)
		}
		out.version = tags[t.version]
		if commit, ok := peeled[t.version]; ok {
			out.version = commit
		}
	}
	out.tags = sortTags(slices.Collect(maps.Keys(tags)))
	if len(out.tags) > repoTagsMax {
		out.tags = out.tags[:repoTagsMax]
	}
	return out, nil
}

// repoSnapshot is the tree of one commit, read from a fetched pack without a checkout.
type repoSnapshot struct {
	commit string
	repo   *git.Repository
	tree   *object.Tree
}

// fetchRepo fetches the commit the code is indexed at alone (depth 1) into dir: the version tag when
// one is set, else the branch. With a version and notes, the branch's newest commit comes in the
// same pack for its release notes; files the two share arrive once. notes is nil otherwise.
func fetchRepo(ctx context.Context, t repoTarget, withNotes bool, dir string) (code, notes *repoSnapshot, err error) {
	ctx, e := t.egress(ctx)
	repo, err := git.Init(filesystem.NewStorage(osfs.New(dir), cache.NewObjectLRUDefault()), nil)
	if err != nil {
		return nil, nil, err
	}
	if _, err := repo.CreateRemote(&gitconfig.RemoteConfig{Name: "origin", URLs: []string{t.url}}); err != nil {
		return nil, nil, err
	}
	branch := plumbing.NewBranchReferenceName(t.branch)
	codeRef := branch
	var specs []gitconfig.RefSpec
	if t.version != "" {
		codeRef = plumbing.NewTagReferenceName(t.version)
		specs = append(specs, gitconfig.RefSpec("+"+codeRef.String()+":"+codeRef.String()))
	}
	if t.version == "" || withNotes {
		specs = append(specs, gitconfig.RefSpec("+"+branch.String()+":"+branch.String()))
	}
	err = repo.FetchContext(ctx, &git.FetchOptions{RemoteName: "origin", RefSpecs: specs, Depth: 1, Tags: git.NoTags, Auth: t.auth()})
	if err != nil {
		if errors.Is(err, git.NoMatchingRefSpecError{}) {
			err = errBranchNotFound
			if t.version != "" {
				err = errVersionNotFound
			}
		}
		return nil, nil, t.fail(ctx, e, err)
	}
	if code, err = snapshot(repo, codeRef); err != nil {
		return nil, nil, err
	}
	if t.version != "" && withNotes {
		if notes, err = snapshot(repo, branch); err != nil {
			return nil, nil, err
		}
	}
	return code, notes, nil
}

// snapshot reads the tree of the commit a fetched reference points at, peeling an annotated tag.
func snapshot(repo *git.Repository, name plumbing.ReferenceName) (*repoSnapshot, error) {
	ref, err := repo.Reference(name, true)
	if err != nil {
		return nil, err
	}
	hash := ref.Hash()
	if tag, err := repo.TagObject(hash); err == nil {
		commit, err := tag.Commit()
		if err != nil {
			return nil, err
		}
		hash = commit.Hash
	}
	commit, err := repo.CommitObject(hash)
	if err != nil {
		return nil, err
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, err
	}
	return &repoSnapshot{commit: hash.String(), repo: repo, tree: tree}, nil
}

// walk calls fn for every regular file of the tree with its path and blob hash, in tree order.
// Symbolic links and submodules are left out. No file content is read.
func (s *repoSnapshot) walk(fn func(path, blob string) error) error {
	walker := object.NewTreeWalker(s.tree, true, nil)
	defer walker.Close()
	for {
		name, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Mode != filemode.Regular && entry.Mode != filemode.Executable {
			continue
		}
		if err := fn(name, entry.Hash.String()); err != nil {
			return err
		}
	}
}

// read returns a file's content, or nil with its size when it is larger than limit.
func (s *repoSnapshot) read(blob string, limit int64) ([]byte, int64, error) {
	b, err := s.repo.BlobObject(plumbing.NewHash(blob))
	if err != nil {
		return nil, 0, err
	}
	if b.Size > limit {
		return nil, b.Size, nil
	}
	r, err := b.Reader()
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit))
	return data, b.Size, err
}
