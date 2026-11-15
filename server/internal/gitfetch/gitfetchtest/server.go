// Package gitfetchtest is a Git smart-HTTP server for tests, offline, over a small repository the
// test builds commit by commit. Unlike go-git's own server it answers what history reading asks:
// shallow and deepen-not requests, filter=tree:0 and filter=blob:none, and wants of any reachable
// object by hash; it advertises peeled tags as real servers do. Options turn capabilities off, to
// test a server that lacks them.
package gitfetchtest

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/sideband"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitserver "github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/memory"

	"picus/internal/gitfetch"
)

// Server serves one repository over HTTPS at <URL>/repo.git.
type Server struct {
	*httptest.Server
	// Requests counts upload-pack requests, so a test can see the cache answer instead.
	Requests int

	t     *testing.T
	repo  *git.Repository
	files billy.Filesystem
	opts  Options
}

// Options are what the server lacks or wants.
type Options struct {
	NoFilter, NoDeepenNot, NoWantByHash bool
	Token                               string // required as the Basic password when set
}

// New starts the server with an empty repository; it closes at the end of the test.
func New(t *testing.T, opts Options) *Server {
	t.Helper()
	files := memfs.New()
	repo, err := git.Init(memory.NewStorage(), files)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{t: t, repo: repo, files: files, opts: opts}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serveHTTP))
	gitfetch.InstallTransport(s.Client().Transport)
	t.Cleanup(func() {
		s.Close()
		gitfetch.InstallTransport(http.DefaultTransport)
	})
	return s
}

// Commit writes files (nil removes one) with the message, and returns the commit hash.
func (s *Server) Commit(message string, files map[string]*string) string {
	return s.CommitOn(nil, message, files)
}

// CommitOn commits like Commit with the given parents instead of the newest commit (two for a
// merge); the tree is the working tree with files written. The new commit becomes the newest.
func (s *Server) CommitOn(parents []string, message string, files map[string]*string) string {
	s.t.Helper()
	worktree, err := s.repo.Worktree()
	if err != nil {
		s.t.Fatal(err)
	}
	for name, content := range files {
		if content == nil {
			if _, err := worktree.Remove(name); err != nil {
				s.t.Fatal(err)
			}
			continue
		}
		if err := s.files.MkdirAll(path.Dir(name), 0755); err != nil {
			s.t.Fatal(err)
		}
		file, err := s.files.Create(name)
		if err != nil {
			s.t.Fatal(err)
		}
		_, err = file.Write([]byte(*content))
		if err := errors.Join(err, file.Close()); err != nil {
			s.t.Fatal(err)
		}
		if _, err := worktree.Add(name); err != nil {
			s.t.Fatal(err)
		}
	}
	opts := &git.CommitOptions{Author: &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()}, AllowEmptyCommits: true}
	for _, parent := range parents {
		opts.Parents = append(opts.Parents, plumbing.NewHash(parent))
	}
	hash, err := worktree.Commit(message, opts)
	if err != nil {
		s.t.Fatal(err)
	}
	return hash.String()
}

// Tag tags the newest commit, annotated when message is not "".
func (s *Server) Tag(name, message string) {
	s.t.Helper()
	head, err := s.repo.Head()
	if err != nil {
		s.t.Fatal(err)
	}
	var opts *git.CreateTagOptions
	if message != "" {
		opts = &git.CreateTagOptions{
			Message: message,
			Tagger:  &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()},
		}
	}
	if _, err := s.repo.CreateTag(name, head.Hash(), opts); err != nil {
		s.t.Fatal(err)
	}
}

// Retag moves a tag to a known commit so cursor tests can detect changed history.
func (s *Server) Retag(name, commit string) {
	s.t.Helper()
	if err := s.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewTagReferenceName(name), plumbing.NewHash(commit))); err != nil {
		s.t.Fatal(err)
	}
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/repo.git/git-upload-pack" {
		s.Requests++
	}
	if s.opts.Token != "" {
		if _, password, ok := r.BasicAuth(); !ok || password != s.opts.Token {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	switch r.URL.Path {
	case "/repo.git/info/refs":
		if err := s.advertise(w, r); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	case "/repo.git/git-upload-pack":
		body, filter, err := takeFilter(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req := packp.NewUploadPackRequest()
		if err := req.Decode(body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Filter = filter
		if err := s.upload(w, req); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) advertise(w http.ResponseWriter, r *http.Request) error {
	ep, err := transport.NewEndpoint("/")
	if err != nil {
		return err
	}
	session, err := gitserver.NewServer(gitserver.MapLoader{ep.String(): s.repo.Storer}).NewUploadPackSession(ep, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	adv, err := session.AdvertisedReferencesContext(r.Context())
	if err != nil {
		return err
	}
	_ = adv.Capabilities.Set(capability.Shallow)
	for _, item := range []struct {
		cap capability.Capability
		off bool
	}{
		{capability.DeepenNot, s.opts.NoDeepenNot},
		{capability.Filter, s.opts.NoFilter},
		{capability.AllowReachableSHA1InWant, s.opts.NoWantByHash},
	} {
		if item.off {
			adv.Capabilities.Delete(item.cap)
		} else {
			_ = adv.Capabilities.Set(item.cap)
		}
	}
	if s.opts.NoWantByHash {
		adv.Capabilities.Delete(capability.AllowTipSHA1InWant)
	}
	for name, hash := range adv.References {
		if tag, err := s.repo.TagObject(hash); err == nil {
			commit, err := tag.Commit()
			if err != nil {
				return err
			}
			adv.Peeled[name] = commit.Hash
		}
	}
	adv.Prefix = [][]byte{[]byte("# service=git-upload-pack"), pktline.Flush}
	w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
	return adv.Encode(w)
}

func (s *Server) upload(w http.ResponseWriter, req *packp.UploadPackRequest) error {
	excluded := make(map[plumbing.Hash]bool)
	if ref, ok := req.Depth.(packp.DepthReference); ok {
		hash, err := s.repo.ResolveRevision(plumbing.Revision(ref))
		if err != nil {
			return err
		}
		stack := []plumbing.Hash{*hash}
		for len(stack) != 0 {
			hash := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if excluded[hash] {
				continue
			}
			excluded[hash] = true
			commit, err := s.repo.CommitObject(hash)
			if err != nil {
				return err
			}
			stack = append(stack, commit.ParentHashes...)
		}
	}
	depth := 0
	if n, ok := req.Depth.(packp.DepthCommits); ok {
		depth = int(n)
	}
	type pending struct {
		hash  plumbing.Hash
		level int
	}
	var queue []pending
	objects := make(map[plumbing.Hash]bool)
	for _, hash := range req.Wants {
		obj, err := s.repo.Storer.EncodedObject(plumbing.AnyObject, hash)
		if err != nil {
			return err
		}
		if obj.Type() == plumbing.BlobObject {
			objects[hash] = true
		} else {
			queue = append(queue, pending{hash: hash, level: 1})
		}
	}
	commits := make(map[plumbing.Hash]*object.Commit)
	for i := 0; i < len(queue); i++ {
		next := queue[i]
		if excluded[next.hash] || commits[next.hash] != nil {
			continue
		}
		commit, err := s.repo.CommitObject(next.hash)
		if err != nil {
			return err
		}
		commits[next.hash] = commit
		objects[next.hash] = true
		if depth != 0 && next.level >= depth {
			continue
		}
		// As git does with deepen-not: a commit with a parent the reference has is a boundary, and
		// none of its parents are walked, a merge's other parents included.
		if slices.ContainsFunc(commit.ParentHashes, func(parent plumbing.Hash) bool { return excluded[parent] }) {
			continue
		}
		for _, parent := range commit.ParentHashes {
			queue = append(queue, pending{hash: parent, level: next.level + 1})
		}
	}
	var shallow packp.ShallowUpdate
	for hash, commit := range commits {
		for _, parent := range commit.ParentHashes {
			if commits[parent] == nil {
				shallow.Shallows = append(shallow.Shallows, hash)
				break
			}
		}
		if req.Filter != "tree:0" {
			if err := s.addTree(objects, commit.TreeHash, req.Filter != "blob:none"); err != nil {
				return err
			}
		}
	}
	var hashes []plumbing.Hash
	for hash := range objects {
		hashes = append(hashes, hash)
	}
	plumbing.HashesSort(hashes)
	plumbing.HashesSort(shallow.Shallows)
	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
	if !req.Depth.IsZero() {
		if err := shallow.Encode(w); err != nil {
			return err
		}
	}
	if err := pktline.NewEncoder(w).EncodeString("NAK\n"); err != nil {
		return err
	}
	// A client that asked for side-band (go-git's own fetch does) gets the pack on channel 1.
	var pack io.Writer = w
	var mux *sideband.Muxer
	switch {
	case req.Capabilities.Supports(capability.Sideband64k):
		mux = sideband.NewMuxer(sideband.Sideband64k, w)
	case req.Capabilities.Supports(capability.Sideband):
		mux = sideband.NewMuxer(sideband.Sideband, w)
	}
	if mux != nil {
		pack = mux
	}
	if _, err := packfile.NewEncoder(pack, s.repo.Storer, false).Encode(hashes, 10); err != nil {
		return err
	}
	if mux != nil {
		return pktline.NewEncoder(w).Flush()
	}
	return nil
}

func (s *Server) addTree(objects map[plumbing.Hash]bool, hash plumbing.Hash, blobs bool) error {
	if objects[hash] {
		return nil
	}
	objects[hash] = true
	tree, err := s.repo.TreeObject(hash)
	if err != nil {
		return err
	}
	for _, entry := range tree.Entries {
		switch entry.Mode {
		case filemode.Dir:
			if err := s.addTree(objects, entry.Hash, blobs); err != nil {
				return err
			}
		case filemode.Submodule:
		default:
			if blobs {
				objects[entry.Hash] = true
			}
		}
	}
	return nil
}

// takeFilter removes the "filter <spec>" line from an upload-pack request, which go-git's request
// decoder does not know, and returns the rest with the spec.
func takeFilter(body io.Reader) (io.Reader, packp.Filter, error) {
	scanner := pktline.NewScanner(body)
	var out bytes.Buffer
	encoder := pktline.NewEncoder(&out)
	var filter packp.Filter
	for scanner.Scan() {
		line := scanner.Bytes()
		if spec, ok := bytes.CutPrefix(line, []byte("filter ")); ok {
			filter = packp.Filter(strings.TrimSpace(string(spec)))
			continue
		}
		var err error
		if len(line) == 0 {
			err = encoder.Flush()
		} else {
			err = encoder.Encode(line)
		}
		if err != nil {
			return nil, "", err
		}
	}
	return &out, filter, scanner.Err()
}
