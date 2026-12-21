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
	"log/slog"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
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
