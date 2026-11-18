// Package gitfetch reads a Git repository's history on demand, over smart HTTP, as little at a time
// as each question needs: the references, the commits between two versions (commits only), the
// files a commit changed (its trees, no file contents) and one commit's diff (the changed files'
// contents). It supports what GitHub and GitLab (gitlab.com and self-hosted) serve.
//
// It is the only code that speaks go-git's low-level upload-pack protocol, and it depends on these
// types of go-git v5.18.0, which a go-git upgrade must keep working:
//   - transport.UploadPackSession (AdvertisedReferencesContext, UploadPack), from client.NewClient;
//   - packp.AdvRefs (References, Peeled, Capabilities) and packp.UploadPackRequest with Wants,
//     Depth (packp.DepthCommits, packp.DepthReference for deepen-not) and Filter;
//   - capability.Shallow, DeepenNot, Filter, AllowReachableSHA1InWant, AllowTipSHA1InWant,
//     Sideband and Sideband64k (deleted from requests, so the response is the pack itself);
//   - packfile.UpdateObjectStorage, which writes a response pack into the cache's storage.
//
// Everything fetched is kept in a cache on disk, one go-git object store per source, so a question
// asked twice is answered without the network. The cache is bounded (see Cache).
package gitfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/memory"
)

// Limits bound one step: a single request to the server and what is made of its answer.
type Limits struct {
	StepBytes       int64         // bytes received in one request
	StepTimeout     time.Duration // one request
	DiffBytes       int           // the text of one commit's diff; more is cut and marked
	DiffFileBytes   int64         // a file larger than this (either side) gets no patch, only Large
	IntervalCommits int           // commits listed for one interval; the newest are kept
}

var DefaultLimits = Limits{StepBytes: 8 << 20, StepTimeout: 30 * time.Second, DiffBytes: 64 << 10, DiffFileBytes: 512 << 10, IntervalCommits: 2000}

// Source is what to read. ID names the cache directory (never the URL or the name: they could
// reach outside it). Token, when set, is sent only to the URL's origin and only over https.
type Source struct {
	ID    int64
	URL   string
	Token string
}

// Capabilities are what the server announced that history reading needs.
type Capabilities struct {
	Shallow    bool // depth limits
	DeepenNot  bool // "the commits of this version, not those of the previous one"
	Filter     bool // partial fetches: commits without trees, trees without file contents
	WantByHash bool // asking for a commit or file by hash, not only branch and tag tips
}

// Missing names what is missing ("shallow", "deepen-not", "filter", "want-by-hash"); empty when
// history can be read.
func (c Capabilities) Missing() []string {
	var missing []string
	for _, item := range []struct {
		name string
		has  bool
	}{{"shallow", c.Shallow}, {"deepen-not", c.DeepenNot}, {"filter", c.Filter}, {"want-by-hash", c.WantByHash}} {
		if !item.has {
			missing = append(missing, item.name)
		}
	}
	return missing
}

// Ref is a branch or tag. Commit is what it points at, an annotated tag peeled.
type Ref struct {
	Name   string // full name: refs/heads/main, refs/tags/3.5.16
	Commit string
}

// Commit is one commit as listed. The author's e-mail is never kept: it is personal data and of no
// use to finding a change.
type Commit struct {
	Hash    string
	Parents []string
	Author  string // name only
	When    time.Time
	Message string // full message, trailers that carry an e-mail address (Signed-off-by: …) removed
}

// Interval is the commits reachable from To and not from From, newest first.
type Interval struct {
	Commits []Commit
	// Truncated: more commits than Limits.IntervalCommits (or than one step could carry); the
	// newest are listed.
	Truncated bool
	// Linear: From is an ancestor of To, so the interval is exactly what the second version added.
	// False when the names say one thing and the history another; the commits are then still
	// listed, in time order, and the caller says the relation is uncertain.
	Linear bool
	Bytes  int64 // received from the server for this answer; 0 when the cache had it
}

// Change is one file a commit changed against its first parent.
type Change struct {
	Path   string // the new path; the old one for a deletion
	From   string // the old path of a rename, else ""
	Action string // "add", "modify", "delete", "rename"
}

// FileDiff is one file of a commit's diff. A file the caller left out (a secret, or outside the
// source's rules) has Omitted set and no patch: its content is never fetched.
type FileDiff struct {
	Change
	Added, Deleted int
	Patch          string // unified diff
	Omitted        bool
	Binary         bool
	Large          bool // a side over Limits.DiffFileBytes: no patch
	// Uncounted says why Added and Deleted were not computed and are not zeros that mean "no line
	// changed": "size_limit" (the file is Large), "transfer_limit" (the changed contents together
	// are over one step, none was fetched), "text_budget" (the diff's text was used up before this
	// file). "" when they were counted; a file left out or binary has none either.
	Uncounted string
}

// Diff is one commit's changes with their content.
type Diff struct {
	Commit    Commit
	Files     []FileDiff
	Truncated bool  // the patches were cut at Limits.DiffBytes
	Bytes     int64 // received from the server for this answer
}

// Errors, for the caller to name the reason. The token is never in their text.
var (
	ErrUnsupported  = errors.New("the server does not support reading history on demand")
	ErrTooLarge     = errors.New("the answer is larger than the step limit")
	ErrRedirected   = errors.New("the server answered with a redirect")
	ErrAuth         = errors.New("authentication failed")
	ErrNotFound     = errors.New("repository not found")
	ErrRefNotFound  = errors.New("reference not found")
	ErrInsecureAuth = errors.New("a token is only sent over https")
)

// Fetcher reads history for many sources through one bounded Cache. Calls for one source run one
// at a time; different sources run in parallel.
type Fetcher struct {
	cache  *Cache
	limits Limits
}

func New(cache *Cache, limits Limits) *Fetcher { return &Fetcher{cache: cache, limits: limits} }

// Refs lists the branches and tags and what the server can do. It is not cached: references move.
func (f *Fetcher) Refs(ctx context.Context, src Source) ([]Ref, Capabilities, error) {
	session, adv, err := f.session(ctx, src)
	if err != nil {
		return nil, Capabilities{}, err
	}
	defer session.Close()
	return advertisedRefs(adv), advertisedCapabilities(adv), nil
}

// Interval lists the commits of the version to (a full ref name) that the version from (a full
// ref name; "" for the first) does not have: one request with want=<to's commit>,
// deepen-not=<from>, filter=tree:0. An interval fetched whole before is answered from what was
// stored then; any other is fetched anew.
func (f *Fetcher) Interval(ctx context.Context, src Source, from, to string) (Interval, error) {
	var out Interval
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, dir string) (err error) {
		session, adv, err := f.session(ctx, src)
		if err != nil {
			return err
		}
		defer session.Close()
		refs := advertisedRefs(adv)
		head, err := resolveRef(refs, to)
		if err != nil {
			return err
		}
		var base plumbing.Hash
		if from != "" {
			base, err = resolveRef(refs, from)
			if err != nil {
				return err
			}
		}
		// Two versions at one commit (a release tagged again under another name) have nothing between
		// them. The server answers such a request with nothing, which the client reports as an error.
		if from != "" && head == base {
			out = Interval{Linear: true}
			return nil
		}
		// The cache answers only an interval fetched whole before, from the answer stored then.
		if known, ok := knownInterval(dir, base, head); ok {
			out = known
			return nil
		}
		// What belongs to the interval is what the server sends for it, so the answer is read from
		// a store of this fetch alone: the cache holds commits of other fetches (a tree for a count,
		// another interval, a diff's parent), and "it is in the cache" is not "it is in the interval".
		var ready bool
		scratch := memory.NewStorage()
		var depth packp.Depth = packp.DepthCommits(f.limits.IntervalCommits + 1)
		if from != "" {
			depth = packp.DepthReference(from)
		}
		received, err := f.upload(ctx, src, scratch, session, adv, []plumbing.Hash{head}, depth, "tree:0")
		// The older version has every commit of the newer one (to is behind from): nothing is sent.
		if from != "" && errors.Is(err, transport.ErrEmptyUploadPackRequest) {
			out = Interval{Bytes: received}
			return nil
		}
		truncated := errors.Is(err, ErrTooLarge)
		if truncated {
			var retried int64
			scratch = memory.NewStorage()
			retried, err = f.upload(ctx, src, scratch, session, adv, []plumbing.Hash{head}, packp.DepthCommits(f.limits.IntervalCommits), "tree:0")
			received += retried
		}
		if err != nil {
			out.Bytes = received
			return err
		}
		// deepen-not cuts at every commit with a parent the older version has, merges included: a
		// branch merged into the release line comes back as the merge alone, without what its
		// other parents brought. Ask for those parents, still without the older version's commits,
		// until nothing new is missing; a parent the older version has comes back as nothing.
		if from != "" && !truncated {
			asked := map[plumbing.Hash]bool{}
			for round := 0; ; round++ {
				wants, err := boundaryParents(scratch, head, base, asked)
				if err != nil || len(wants) == 0 {
					break
				}
				if round == mergeRounds {
					truncated = true // parents still missing after the last round
					break
				}
				// base as a have: a parent the older version has is then sent as nothing, by GitHub
				// and GitLab alike (GitLab answers a want of it with its history otherwise).
				n, err := f.upload(ctx, src, scratch, session, adv, wants, packp.DepthReference(from), "tree:0", base)
				received += n
				// Every parent asked for is the older version's: the server answers with nothing.
				if errors.Is(err, transport.ErrEmptyUploadPackRequest) {
					continue
				}
				if errors.Is(err, ErrTooLarge) {
					truncated = true
					break
				}
				if err != nil {
					out.Bytes = received
					return err
				}
			}
		}
		out, ready, err = readInterval(scratch, head, base, f.limits.IntervalCommits)
		out.Bytes = received
		out.Truncated = out.Truncated || truncated
		if err == nil && !ready {
			err = plumbing.ErrObjectNotFound
		}
		if err == nil && !out.Truncated {
			// Not remembered, the interval is only fetched again next time: the answer stands.
			if err := rememberInterval(dir, base, head, out); err != nil {
				slog.Warn("remember fetched interval", "source", src.ID, "error", err)
			}
		}
		return err
	})
	return out, fetchError(src, nil, err)
}

// The intervals fetched whole are kept as their answers, one file each in the source's store
// directory (removed with the store): <base>-<head>.json.
const intervalsDir = "intervals"

func intervalFile(dir string, base, head plumbing.Hash) string {
	return filepath.Join(dir, intervalsDir, base.String()+"-"+head.String()+".json")
}

func knownInterval(dir string, base, head plumbing.Hash) (Interval, bool) {
	data, err := os.ReadFile(intervalFile(dir, base, head))
	if err != nil {
		return Interval{}, false
	}
	var out Interval
	if json.Unmarshal(data, &out) != nil {
		return Interval{}, false
	}
	return out, true
}

func rememberInterval(dir string, base, head plumbing.Hash, interval Interval) error {
	interval.Bytes = 0 // answered from the cache, nothing is received
	data, err := json.Marshal(interval)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, intervalsDir), 0o700); err != nil {
		return err
	}
	return os.WriteFile(intervalFile(dir, base, head), data, 0o600)
}

// Changes lists the files each commit changed, fetching their trees and their first parents'
// (filter=blob:none) where the cache lacks them. Commits are hashes the caller got from Interval.
// It also returns the bytes received from the server.
func (f *Fetcher) Changes(ctx context.Context, src Source, commits []string) (map[string][]Change, int64, error) {
	var out map[string][]Change
	var received int64
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) (err error) {
		if received, err = f.ensureTrees(ctx, src, store, commits); err != nil {
			return err
		}
		out = make(map[string][]Change, len(commits))
		for _, hash := range commits {
			_, changes, err := commitChanges(ctx, store, hash)
			if err != nil {
				return err
			}
			out[hash] = make([]Change, 0, len(changes))
			for _, change := range changes {
				out[hash] = append(out[hash], describeChange(change))
			}
		}
		return nil
	})
	return out, received, fetchError(src, nil, err)
}

// Diff is one commit's diff. include decides which files' content may be fetched and shown; the
// others are listed by path with Omitted set.
func (f *Fetcher) Diff(ctx context.Context, src Source, commit string, include func(path string) bool) (Diff, error) {
	var out Diff
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) (err error) {
		out.Bytes, err = f.ensureTrees(ctx, src, store, []string{commit})
		if err != nil {
			return err
		}
		obj, changes, err := commitChanges(ctx, store, commit)
		if err != nil {
			return err
		}
		out.Commit = describeCommit(obj)
		return f.diffChanges(ctx, src, store, changes, include, &out)
	})
	return out, fetchError(src, nil, err)
}

func (f *Fetcher) diffChanges(ctx context.Context, src Source, store *filesystem.Storage, changes object.Changes, include func(path string) bool, out *Diff) error {
	out.Files = make([]FileDiff, len(changes))
	missing := make(map[plumbing.Hash]bool)
	for i, change := range changes {
		file := &out.Files[i]
		file.Change = describeChange(change)
		file.Omitted = !include(file.Path) || file.From != "" && !include(file.From)
		if file.Omitted {
			continue
		}
		for _, entry := range []object.ChangeEntry{change.From, change.To} {
			if entry.Name == "" || entry.TreeEntry.Mode == filemode.Submodule {
				continue
			}
			err := store.HasEncodedObject(entry.TreeEntry.Hash)
			if errors.Is(err, plumbing.ErrObjectNotFound) {
				missing[entry.TreeEntry.Hash] = true
			} else if err != nil {
				return err
			}
		}
	}
	if len(missing) != 0 {
		var wants []plumbing.Hash
		for hash := range missing {
			wants = append(wants, hash)
		}
		received, err := f.fetchObjects(ctx, src, store, wants, nil, "")
		out.Bytes += received
		// The changed files together are larger than one step: they are listed, without content.
		if errors.Is(err, ErrTooLarge) {
			out.Truncated = true
			for i := range out.Files {
				if !out.Files[i].Omitted {
					out.Files[i].Uncounted = "transfer_limit"
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
	remaining := f.limits.DiffBytes
	for i, change := range changes {
		file := &out.Files[i]
		if file.Omitted {
			continue
		}
		// A side larger than a file the index takes is not diffed: both sides are read whole.
		for _, entry := range []object.ChangeEntry{change.From, change.To} {
			if entry.Name == "" || entry.TreeEntry.Mode == filemode.Submodule {
				continue
			}
			if obj, err := store.EncodedObject(plumbing.BlobObject, entry.TreeEntry.Hash); err == nil && obj.Size() > f.limits.DiffFileBytes {
				file.Large = true
			}
		}
		if file.Large {
			file.Uncounted = "size_limit"
			continue
		}
		// Once the text budget is spent, the later files get no patch: none is computed.
		if remaining == 0 {
			out.Truncated = true
			file.Uncounted = "text_budget"
			continue
		}
		patch, err := change.PatchContext(ctx)
		if err != nil {
			return err
		}
		for _, part := range patch.FilePatches() {
			file.Binary = file.Binary || part.IsBinary()
		}
		if file.Binary {
			continue
		}
		for _, stat := range patch.Stats() {
			file.Added += stat.Addition
			file.Deleted += stat.Deletion
		}
		text := patch.String()
		if len(text) > remaining {
			out.Truncated = true
			end := remaining
			for end > 0 && !utf8.RuneStart(text[end]) {
				end--
			}
			file.Patch = text[:end]
			remaining = 0
		} else {
			file.Patch = text
			remaining -= len(text)
		}
	}
	return nil
}

func advertisedCapabilities(adv *packp.AdvRefs) Capabilities {
	c := adv.Capabilities
	return Capabilities{
		Shallow:    c.Supports(capability.Shallow),
		DeepenNot:  c.Supports(capability.DeepenNot),
		Filter:     c.Supports(capability.Filter),
		WantByHash: c.Supports(capability.AllowReachableSHA1InWant) || c.Supports(capability.AllowTipSHA1InWant),
	}
}

func advertisedRefs(adv *packp.AdvRefs) []Ref {
	var refs []Ref
	for name, hash := range adv.References {
		ref := plumbing.ReferenceName(name)
		if !ref.IsBranch() && !ref.IsTag() {
			continue
		}
		if peeled, ok := adv.Peeled[name]; ok {
			hash = peeled
		}
		refs = append(refs, Ref{Name: name, Commit: hash.String()})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	return refs
}

func resolveRef(refs []Ref, name string) (plumbing.Hash, error) {
	for _, ref := range refs {
		if ref.Name == name {
			return plumbing.NewHash(ref.Commit), nil
		}
	}
	return plumbing.ZeroHash, fmt.Errorf("%w: %s", ErrRefNotFound, name)
}

func (f *Fetcher) session(ctx context.Context, src Source) (transport.UploadPackSession, *packp.AdvRefs, error) {
	ep, err := transport.NewEndpoint(src.URL)
	if err != nil {
		return nil, nil, fetchError(src, nil, err)
	}
	var auth transport.AuthMethod
	if src.Token != "" {
		if ep.Protocol != "https" {
			return nil, nil, ErrInsecureAuth
		}
		auth = &githttp.BasicAuth{Username: "git", Password: src.Token}
	}
	remote, err := client.NewClient(ep)
	if err != nil {
		return nil, nil, fetchError(src, nil, err)
	}
	session, err := remote.NewUploadPackSession(ep, auth)
	if err != nil {
		return nil, nil, fetchError(src, nil, err)
	}
	ctx, e := Guard(ctx, src.URL, f.limits.StepBytes)
	ctx, cancel := context.WithTimeout(ctx, f.limits.StepTimeout)
	defer cancel()
	adv, err := session.AdvertisedReferencesContext(ctx)
	if err != nil {
		session.Close()
		return nil, nil, fetchError(src, e, err)
	}
	return session, adv, nil
}

func (f *Fetcher) fetchObjects(ctx context.Context, src Source, store *filesystem.Storage, wants []plumbing.Hash, depth packp.Depth, filter packp.Filter) (int64, error) {
	session, adv, err := f.session(ctx, src)
	if err != nil {
		return 0, err
	}
	defer session.Close()
	return f.upload(ctx, src, store, session, adv, wants, depth, filter)
}

// upload sends one upload-pack request and stores the pack it answers with. haves are commits the
// server is told the client has, so that nothing reachable from them is sent.
func (f *Fetcher) upload(ctx context.Context, src Source, store storage.Storer, session transport.UploadPackSession, adv *packp.AdvRefs, wants []plumbing.Hash, depth packp.Depth, filter packp.Filter, haves ...plumbing.Hash) (int64, error) {
	caps := advertisedCapabilities(adv)
	if !adv.Capabilities.Supports(capability.AllowReachableSHA1InWant) {
		tips := make(map[plumbing.Hash]bool)
		for _, hash := range adv.References {
			tips[hash] = true
		}
		for _, hash := range adv.Peeled {
			tips[hash] = true
		}
		for _, hash := range wants {
			if !tips[hash] {
				caps.WantByHash = false
			}
		}
	}
	if missing := caps.Missing(); len(missing) != 0 {
		return 0, fmt.Errorf("%w: %s", ErrUnsupported, strings.Join(missing, ", "))
	}
	req := packp.NewUploadPackRequestFromCapabilities(adv.Capabilities)
	req.Wants = wants
	req.Haves = haves
	if depth != nil {
		req.Depth = depth
		_ = req.Capabilities.Set(capability.Shallow)
		if _, ok := depth.(packp.DepthReference); ok {
			_ = req.Capabilities.Set(capability.DeepenNot)
		}
	}
	if filter != "" {
		req.Filter = filter
		_ = req.Capabilities.Set(capability.Filter)
	}
	req.Capabilities.Delete(capability.Sideband)
	req.Capabilities.Delete(capability.Sideband64k)
	ctx, e := Guard(ctx, src.URL, f.limits.StepBytes)
	ctx, cancel := context.WithTimeout(ctx, f.limits.StepTimeout)
	defer cancel()
	resp, err := session.UploadPack(ctx, req)
	if err != nil {
		return e.Received(), fetchError(src, e, err)
	}
	err = packfile.UpdateObjectStorage(store, resp)
	err = errors.Join(err, resp.Close())
	if err != nil {
		return e.Received(), fetchError(src, e, err)
	}
	shallow, err := store.Shallow()
	if err != nil {
		return e.Received(), err
	}
	merged := make(map[plumbing.Hash]bool, len(shallow)+len(resp.Shallows))
	for _, hash := range shallow {
		merged[hash] = true
	}
	for _, hash := range resp.Unshallows {
		delete(merged, hash)
	}
	for _, hash := range resp.Shallows {
		merged[hash] = true
	}
	shallow = shallow[:0]
	for hash := range merged {
		shallow = append(shallow, hash)
	}
	plumbing.HashesSort(shallow)
	return e.Received(), store.SetShallow(shallow)
}

type redactedError struct {
	err   error
	token string
}

func (e *redactedError) Error() string { return strings.ReplaceAll(e.err.Error(), e.token, "***") }
func (e *redactedError) Unwrap() error { return e.err }

func fetchError(src Source, e *Egress, err error) error {
	if err == nil {
		return nil
	}
	var reason error
	var dns *net.DNSError
	var op *net.OpError
	var request *url.Error
	switch {
	case e != nil && e.Redirected():
		reason = ErrRedirected
	case e != nil && e.TooLarge():
		reason = ErrTooLarge
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		reason = ErrAuth
	case errors.Is(err, transport.ErrRepositoryNotFound):
		reason = ErrNotFound
	case e != nil && !e.responded.Load() &&
		(errors.As(err, &dns) || errors.As(err, &op) || errors.Is(err, syscall.ECONNREFUSED) ||
			errors.As(err, &request) && request.Timeout() || errors.Is(err, context.DeadlineExceeded)):
		reason = ErrUnreachable
	}
	if reason != nil && !errors.Is(err, reason) {
		err = fmt.Errorf("%w: %w", reason, err)
	}
	if src.Token != "" && strings.Contains(err.Error(), src.Token) {
		err = &redactedError{err: err, token: src.Token}
	}
	return err
}

// mergeRounds caps the requests for the other parents of merges an interval's first answer cut at.
const mergeRounds = 8

// boundaryParents lists the parents, not yet asked for and not in the store, of the boundary
// (shallow) commits reachable from head without going through base's ancestors in the store.
func boundaryParents(store storage.Storer, head, base plumbing.Hash, asked map[plumbing.Hash]bool) ([]plumbing.Hash, error) {
	shallow, err := store.Shallow()
	if err != nil {
		return nil, err
	}
	boundary := map[plumbing.Hash]bool{}
	for _, hash := range shallow {
		boundary[hash] = true
	}
	excluded := map[plumbing.Hash]bool{}
	for stack := []plumbing.Hash{base}; base != plumbing.ZeroHash && len(stack) > 0; {
		hash := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if excluded[hash] {
			continue
		}
		excluded[hash] = true
		if commit, err := object.GetCommit(store, hash); err == nil {
			stack = append(stack, commit.ParentHashes...)
		}
	}
	var wants []plumbing.Hash
	seen := map[plumbing.Hash]bool{}
	for stack := []plumbing.Hash{head}; len(stack) > 0; {
		hash := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[hash] || excluded[hash] {
			continue
		}
		seen[hash] = true
		commit, err := object.GetCommit(store, hash)
		if err != nil {
			continue
		}
		for _, parent := range commit.ParentHashes {
			if errors.Is(store.HasEncodedObject(parent), plumbing.ErrObjectNotFound) {
				// The older version itself is what deepen-not leaves out; asking for it would bring its
				// whole history.
				if boundary[hash] && !asked[parent] && parent != base {
					asked[parent] = true
					wants = append(wants, parent)
				}
				continue
			}
			stack = append(stack, parent)
		}
	}
	return wants, nil
}

// readInterval lists the interval from the store of its fetch. A parent missing behind a shallow
// boundary is where the server cut; any other missing parent means the fetch is not whole (false).
func readInterval(store storage.Storer, head, base plumbing.Hash, limit int) (Interval, bool, error) {
	out := Interval{Linear: base == plumbing.ZeroHash || head == base}
	shallow, err := store.Shallow()
	if err != nil {
		return out, false, err
	}
	boundaries := make(map[plumbing.Hash]bool, len(shallow))
	for _, hash := range shallow {
		boundaries[hash] = true
	}
	// Ancestors of From the server sent (a fetch cut by depth, without deepen-not) stay out, also
	// when another merge parent reaches them.
	excluded := make(map[plumbing.Hash]bool)
	stack := []plumbing.Hash{base}
	for base != plumbing.ZeroHash && len(stack) != 0 {
		hash := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if excluded[hash] {
			continue
		}
		excluded[hash] = true
		commit, err := object.GetCommit(store, hash)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			continue
		}
		if err != nil {
			return out, false, err
		}
		stack = append(stack, commit.ParentHashes...)
	}
	type pending struct {
		hash     plumbing.Hash
		boundary bool
	}
	queue := []pending{{hash: head}}
	seen := make(map[plumbing.Hash]bool)
	var commits []*object.Commit
	unknownBoundary := false
	for len(queue) != 0 {
		next := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if next.hash == base {
			out.Linear = true
		}
		if seen[next.hash] || excluded[next.hash] {
			continue
		}
		seen[next.hash] = true
		commit, err := object.GetCommit(store, next.hash)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			if !next.boundary {
				return out, false, nil
			}
			unknownBoundary = true
			continue
		}
		if err != nil {
			return out, false, err
		}
		commits = append(commits, commit)
		for i := len(commit.ParentHashes) - 1; i >= 0; i-- {
			queue = append(queue, pending{hash: commit.ParentHashes[i], boundary: boundaries[commit.Hash]})
		}
	}
	sort.SliceStable(commits, func(i, j int) bool {
		return commits[i].Committer.When.After(commits[j].Committer.When)
	})
	// Without From, an unknown boundary is where the depth cut the history. With From, the server cut
	// at what From has: the interval is whole even when From is not an ancestor (Linear says so).
	out.Truncated = len(commits) > limit || unknownBoundary && base == plumbing.ZeroHash
	if len(commits) > limit {
		commits = commits[:limit]
	}
	for _, commit := range commits {
		out.Commits = append(out.Commits, describeCommit(commit))
	}
	return out, true, nil
}

var (
	trailerKey   = regexp.MustCompile(`^[A-Za-z0-9-]+:[ \t]+`)
	trailerEmail = regexp.MustCompile(`<[^<>\r\n]*@[^<>\r\n]*>`)
)

func describeCommit(commit *object.Commit) Commit {
	out := Commit{Hash: commit.Hash.String(), Author: commit.Author.Name, When: commit.Committer.When}
	for _, parent := range commit.ParentHashes {
		out.Parents = append(out.Parents, parent.String())
	}
	lines := strings.Split(commit.Message, "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	start := end
	for start > 0 && trailerKey.MatchString(lines[start-1]) {
		start--
	}
	kept := lines[:0]
	for i, line := range lines {
		if i >= start && i < end && trailerEmail.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	out.Message = strings.Join(kept, "\n")
	return out
}

func (f *Fetcher) ensureTrees(ctx context.Context, src Source, store *filesystem.Storage, commits []string) (int64, error) {
	var wants []plumbing.Hash
	seen := make(map[plumbing.Hash]bool)
	for _, hash := range commits {
		h := plumbing.NewHash(hash)
		if seen[h] {
			continue
		}
		seen[h] = true
		commit, err := object.GetCommit(store, h)
		if err == nil {
			err = checkTrees(commit)
		}
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			wants = append(wants, h)
		} else if err != nil {
			return 0, err
		}
	}
	if len(wants) == 0 {
		return 0, nil
	}
	return f.fetchObjects(ctx, src, store, wants, packp.DepthCommits(2), "blob:none")
}

func checkTrees(commit *object.Commit) error {
	commits := []*object.Commit{commit}
	if len(commit.ParentHashes) != 0 {
		parent, err := commit.Parent(0)
		if err != nil {
			return err
		}
		commits = append(commits, parent)
	}
	for _, commit := range commits {
		tree, err := commit.Tree()
		if err != nil {
			return err
		}
		walker := object.NewTreeWalker(tree, true, nil)
		for {
			_, _, err := walker.Next()
			if err != nil {
				walker.Close()
				if !errors.Is(err, io.EOF) {
					return err
				}
				break
			}
		}
	}
	return nil
}

func commitChanges(ctx context.Context, store *filesystem.Storage, hash string) (*object.Commit, object.Changes, error) {
	commit, err := object.GetCommit(store, plumbing.NewHash(hash))
	if err != nil {
		return nil, nil, err
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, nil, err
	}
	var before *object.Tree
	if len(commit.ParentHashes) != 0 {
		parent, err := commit.Parent(0)
		if err != nil {
			return nil, nil, err
		}
		before, err = parent.Tree()
		if err != nil {
			return nil, nil, err
		}
	}
	changes, err := object.DiffTreeWithOptions(ctx, before, tree, &object.DiffTreeOptions{DetectRenames: false})
	if err != nil {
		return nil, nil, err
	}
	deleted := make(map[plumbing.Hash][]*object.Change)
	for _, change := range changes {
		if change.To.Name == "" {
			h := change.From.TreeEntry.Hash
			deleted[h] = append(deleted[h], change)
		}
	}
	paired := make(map[*object.Change]bool)
	for _, change := range changes {
		if change.From.Name != "" {
			continue
		}
		h := change.To.TreeEntry.Hash
		if candidates := deleted[h]; len(candidates) != 0 {
			change.From = candidates[0].From
			paired[candidates[0]] = true
			deleted[h] = candidates[1:]
		}
	}
	out := changes[:0]
	for _, change := range changes {
		if !paired[change] {
			out = append(out, change)
		}
	}
	sort.Sort(out)
	return commit, out, nil
}

func describeChange(change *object.Change) Change {
	switch {
	case change.From.Name == "":
		return Change{Path: change.To.Name, Action: "add"}
	case change.To.Name == "":
		return Change{Path: change.From.Name, Action: "delete"}
	case change.From.Name != change.To.Name:
		return Change{Path: change.To.Name, From: change.From.Name, Action: "rename"}
	default:
		return Change{Path: change.To.Name, Action: "modify"}
	}
}

// File is one file of a commit read by Files. Data is nil when the file is larger than the limit.
type File struct {
	Commit     string // the commit it was read at
	Path, Blob string
	Data       []byte
}

// Files reads the files of ref's newest commit that match, without the rest of the tree's content:
// the commit's trees first (depth 1, filter=blob:none), then only the matching files' contents by
// hash. For a release notes path in a large repository it is a few megabytes instead of a checkout.
//
// The files are handed to visit one at a time, in tree order, and not kept: memory holds one file,
// however many paths match (several paths may name one blob, and text compresses well, so neither
// the transfer limit nor the file size limit bounds the total). Every matching file is visited; it
// is for visit to stop (a caller that skips some files cannot say beforehand how many it has to
// see): an error from visit ends the reading and is returned. It returns the commit.
func (f *Fetcher) Files(ctx context.Context, src Source, ref string, match func(path string) bool, limit int64, visit func(File) error) (commit string, err error) {
	err = f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) error {
		session, adv, err := f.session(ctx, src)
		if err != nil {
			return err
		}
		defer session.Close()
		head, err := resolveRef(advertisedRefs(adv), ref)
		if err != nil {
			return err
		}
		commit = head.String()
		tree, err := f.headTree(ctx, src, store, session, adv, head)
		if err != nil {
			return err
		}
		type entry struct {
			path string
			blob plumbing.Hash
		}
		var entries []entry
		var missing []plumbing.Hash
		wanted := map[plumbing.Hash]bool{}
		walker := object.NewTreeWalker(tree, true, nil)
		defer walker.Close()
		for {
			name, e, err := walker.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if (e.Mode != filemode.Regular && e.Mode != filemode.Executable) || !match(name) {
				continue
			}
			entries = append(entries, entry{name, e.Hash})
			if !wanted[e.Hash] && errors.Is(store.HasEncodedObject(e.Hash), plumbing.ErrObjectNotFound) {
				wanted[e.Hash] = true
				missing = append(missing, e.Hash)
			}
		}
		if len(missing) > 0 {
			if _, err := f.fetchObjects(ctx, src, store, missing, nil, ""); err != nil {
				return err
			}
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			blob, err := object.GetBlob(store, e.blob)
			if err != nil {
				return err
			}
			file := File{Commit: commit, Path: e.path, Blob: e.blob.String()}
			if blob.Size <= limit {
				r, err := blob.Reader()
				if err != nil {
					return err
				}
				file.Data, err = io.ReadAll(io.LimitReader(r, limit))
				r.Close()
				if err != nil {
					return err
				}
			}
			if err := visit(file); err != nil {
				return err
			}
		}
		return nil
	})
	return commit, fetchError(src, nil, err)
}

// Count counts the files of ref's newest commit that match, from its trees alone (depth 1,
// filter=blob:none, no file content): what a source would index, estimated before it syncs. For
// StarRocks that is about 700 KB.
func (f *Fetcher) Count(ctx context.Context, src Source, ref string, match func(path string) bool) (int, error) {
	var count int
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) error {
		session, adv, err := f.session(ctx, src)
		if err != nil {
			return err
		}
		defer session.Close()
		head, err := resolveRef(advertisedRefs(adv), ref)
		if err != nil {
			return err
		}
		tree, err := f.headTree(ctx, src, store, session, adv, head)
		if err != nil {
			return err
		}
		walker := object.NewTreeWalker(tree, true, nil)
		defer walker.Close()
		for {
			name, entry, err := walker.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if (entry.Mode == filemode.Regular || entry.Mode == filemode.Executable) && match(name) {
				count++
			}
		}
	})
	return count, fetchError(src, nil, err)
}

// headTree is the whole tree of commit head, fetched (depth 1, filter=blob:none) when the cache lacks
// it.
func (f *Fetcher) headTree(ctx context.Context, src Source, store *filesystem.Storage, session transport.UploadPackSession, adv *packp.AdvRefs, head plumbing.Hash) (*object.Tree, error) {
	tree, err := treeOf(ctx, store, head)
	if !errors.Is(err, plumbing.ErrObjectNotFound) {
		return tree, err
	}
	if _, err := f.upload(ctx, src, store, session, adv, []plumbing.Hash{head}, packp.DepthCommits(1), "blob:none"); err != nil {
		return nil, err
	}
	return treeOf(ctx, store, head)
}

// treeOf is the tree of a cached commit, with every subtree present (a commit fetched with tree:0
// has none; one fetched with blob:none has them all).
func treeOf(ctx context.Context, store *filesystem.Storage, hash plumbing.Hash) (*object.Tree, error) {
	commit, err := object.GetCommit(store, hash)
	if err != nil {
		return nil, err
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, err
	}
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, entry, err := walker.Next(); errors.Is(err, io.EOF) {
			// The walker also returns EOF when it cannot open a subtree.
			if entry.Mode == filemode.Dir {
				if _, err := object.GetTree(store, entry.Hash); err != nil {
					return nil, err
				}
				return nil, io.ErrUnexpectedEOF
			}
			return tree, nil
		} else if err != nil {
			return nil, err
		}
	}
}
