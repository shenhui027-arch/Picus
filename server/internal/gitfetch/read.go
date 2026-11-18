package gitfetch

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// Reading a version's files on demand: what analysis asks of a repository while it runs. Every
// call names a full commit (Resolve turns a ref name into one); what the cache lacks is fetched
// from the server, within the same step limits and origin rules as history. Nothing here promises
// that a version can be read without the server: the cache only saves fetching twice.

// ErrUnreachable: the server could not be reached (name resolution, connection, timeout before an
// answer). Told apart from ErrAuth, ErrNotFound and ErrRefNotFound so the caller can say which.
var ErrUnreachable = errors.New("the repository server cannot be reached")

// ErrPathNotFound: the commit has no regular file (or directory, for Tree) at that path.
var ErrPathNotFound = errors.New("path not found at this commit")

// Resolve turns rev into a full commit hash: a full ref name (refs/heads/x, refs/tags/x), a branch
// or tag short name (tags first), or a 40-character hash (returned lower-cased as is, not checked:
// reading it is what checks it). An annotated tag is peeled.
func (f *Fetcher) Resolve(ctx context.Context, src Source, rev string) (string, error) {
	if len(rev) == 40 {
		var hash [20]byte
		if _, err := hex.Decode(hash[:], []byte(rev)); err == nil {
			return strings.ToLower(rev), nil
		}
	}
	var commit string
	err := f.cache.use(ctx, src, func(_ *filesystem.Storage, _ string) error {
		session, adv, err := f.session(ctx, src)
		if errors.Is(err, transport.ErrEmptyRemoteRepository) {
			return ErrRefNotFound
		}
		if err != nil {
			return err
		}
		defer session.Close()
		refs := advertisedRefs(adv)
		for _, name := range []string{rev, "refs/tags/" + rev, "refs/heads/" + rev} {
			if hash, err := resolveRef(refs, name); err == nil {
				commit = hash.String()
				return nil
			}
		}
		return fmt.Errorf("%w: %s", ErrRefNotFound, rev)
	})
	return commit, fetchError(src, nil, err)
}

// Blob is one file of a commit.
type Blob struct {
	Commit, Path, Hash string
	Size               int64
	Data               []byte // nil when Size is over the caller's max
}

// ReadBlob reads the file at path in commit: the commit's trees (depth 1, filter=blob:none, by
// hash) when the cache lacks them, then that one blob. A file larger than max is returned with its
// size and no data. Not a regular or executable file (a directory, a symlink, a submodule):
// ErrPathNotFound.
func (f *Fetcher) ReadBlob(ctx context.Context, src Source, commit, path string, max int64) (Blob, error) {
	var out Blob
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) error {
		tree, err := f.commitTree(ctx, src, store, commit)
		if err != nil {
			return err
		}
		entry, err := tree.FindEntry(path)
		if errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound) || errors.Is(err, plumbing.ErrObjectNotFound) {
			return ErrPathNotFound
		}
		if err != nil {
			return err
		}
		if entry.Mode != filemode.Regular && entry.Mode != filemode.Executable {
			return ErrPathNotFound
		}
		size, err := store.EncodedObjectSize(entry.Hash)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			if _, err := f.fetchObjects(ctx, src, store, []plumbing.Hash{entry.Hash}, nil, ""); err != nil {
				return err
			}
			size, err = store.EncodedObjectSize(entry.Hash)
		}
		if err != nil {
			return err
		}
		out = Blob{Commit: strings.ToLower(commit), Path: path, Hash: entry.Hash.String(), Size: size}
		if size > max {
			return nil
		}
		blob, err := object.GetBlob(store, entry.Hash)
		if err != nil {
			return err
		}
		r, err := blob.Reader()
		if err != nil {
			return err
		}
		out.Data, err = io.ReadAll(r)
		return errors.Join(err, r.Close())
	})
	return out, fetchError(src, nil, err)
}

// TreeEntry is one entry of a directory.
type TreeEntry struct {
	Name string
	Dir  bool
	Hash string
}

// Tree lists one directory of commit ("" for the root), directories first then files, each by
// name. Symlinks and submodules are left out. Not a directory: ErrPathNotFound.
func (f *Fetcher) Tree(ctx context.Context, src Source, commit, dir string) ([]TreeEntry, error) {
	var out []TreeEntry
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) error {
		tree, err := f.commitTree(ctx, src, store, commit)
		if err != nil {
			return err
		}
		if dir != "" {
			tree, err = tree.Tree(dir)
			if errors.Is(err, object.ErrDirectoryNotFound) {
				return ErrPathNotFound
			}
			if err != nil {
				return err
			}
		}
		out = make([]TreeEntry, 0, len(tree.Entries))
		for _, entry := range tree.Entries {
			switch entry.Mode {
			case filemode.Dir, filemode.Regular, filemode.Executable:
				out = append(out, TreeEntry{Name: entry.Name, Dir: entry.Mode == filemode.Dir, Hash: entry.Hash.String()})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Dir != out[j].Dir {
				return out[i].Dir
			}
			return out[i].Name < out[j].Name
		})
		return nil
	})
	return out, fetchError(src, nil, err)
}

// ScanBudget bounds one Scan.
type ScanBudget struct {
	FetchBytes int64 // received from the server by this scan, all batches together
	FileBytes  int64 // a file larger than this is skipped (counted in ScanResult.Large)
}

// ScanResult says how much of the matching files were handed to visit.
type ScanResult struct {
	Commit  string
	Files   int   // matching files
	Visited int   // handed to visit
	Large   int   // skipped: over FileBytes
	Bytes   int64 // received from the server
	// Stopped is why not every matching file was visited: "" all were, "fetch" (FetchBytes spent),
	// "time" (ctx's deadline), "visit" (visit returned ErrStopScan).
	Stopped string
	// Next is the exclusive cursor after the paths processed so far ("" when Stopped is "").
	Next string
}

// ErrStopScan, returned by visit, ends a Scan without an error (Stopped "visit").
var ErrStopScan = errors.New("stop scan")

// Scan hands visit the regular and executable files of commit that match, in tree order (byte
// order of the full path), starting after the path After (exclusive; "" from the start). The
// contents the cache lacks are fetched in batches: each batch is one request within the step
// limit; a batch answered ErrTooLarge is split in two and asked again, and a single file that is
// still too large is counted Large and skipped. Visiting stops when the budget's FetchBytes is
// spent or ctx ends (Stopped "fetch" / "time"; what was visited stays valid, no error).
func (f *Fetcher) Scan(ctx context.Context, src Source, commit, after string, match func(path string) bool, budget ScanBudget,
	visit func(path, hash string, data []byte) error) (ScanResult, error) {
	out := ScanResult{Commit: strings.ToLower(commit), Next: after}
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) error {
		tree, err := f.commitTree(ctx, src, store, commit)
		if err != nil {
			return err
		}
		type entry struct {
			path string
			hash plumbing.Hash
		}
		var entries []entry
		walker := object.NewTreeWalker(tree, true, nil)
		defer walker.Close()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			name, e, err := walker.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if (e.Mode == filemode.Regular || e.Mode == filemode.Executable) && name > after && match(name) {
				entries = append(entries, entry{path: name, hash: e.Hash})
			}
		}
		out.Files = len(entries)
		oversized := make(map[plumbing.Hash]bool)
		var session transport.UploadPackSession
		var adv *packp.AdvRefs
		for len(entries) != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Checked between batches: a scan may go over by at most one step.
			if out.Bytes >= budget.FetchBytes {
				out.Stopped = "fetch"
				return nil
			}
			batch := min(256, len(entries))
			for {
				var wants []plumbing.Hash
				missing := make(map[plumbing.Hash]bool)
				for _, e := range entries[:batch] {
					if oversized[e.hash] || missing[e.hash] {
						continue
					}
					err := store.HasEncodedObject(e.hash)
					if errors.Is(err, plumbing.ErrObjectNotFound) {
						wants = append(wants, e.hash)
						missing[e.hash] = true
					} else if err != nil {
						return err
					}
				}
				if len(wants) == 0 {
					break
				}
				if session == nil {
					var err error
					session, adv, err = f.session(ctx, src)
					if err != nil {
						return err
					}
					defer session.Close()
				}
				received, err := f.upload(ctx, src, store, session, adv, wants, nil, "")
				out.Bytes += received
				if err == nil {
					break
				}
				if !errors.Is(err, ErrTooLarge) {
					return err
				}
				if len(wants) == 1 {
					oversized[wants[0]] = true
					break
				}
				batch /= 2
			}
			for _, e := range entries[:batch] {
				if err := ctx.Err(); err != nil {
					return err
				}
				if oversized[e.hash] {
					out.Large++
					out.Next = e.path
					continue
				}
				size, err := store.EncodedObjectSize(e.hash)
				if err != nil {
					return err
				}
				if size > budget.FileBytes {
					out.Large++
					out.Next = e.path
					continue
				}
				blob, err := object.GetBlob(store, e.hash)
				if err != nil {
					return err
				}
				r, err := blob.Reader()
				if err != nil {
					return err
				}
				data, err := io.ReadAll(r)
				if err := errors.Join(err, r.Close()); err != nil {
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				out.Visited++
				err = visit(e.path, e.hash.String(), data)
				if err != nil && !errors.Is(err, ErrStopScan) {
					return err
				}
				out.Next = e.path
				if err != nil {
					out.Stopped = "visit"
					return nil
				}
			}
			entries = entries[batch:]
		}
		out.Next = ""
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) || err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		out.Stopped, err = "time", nil
	}
	return out, fetchError(src, nil, err)
}

// Compare is the diff from commit from to commit to (two trees, not their history): the files that
// differ with their patches, cut and marked like Diff. include decides what may be read, as for Diff.
// Commit in the result describes to.
func (f *Fetcher) Compare(ctx context.Context, src Source, from, to string, include func(path string) bool) (Diff, error) {
	var out Diff
	err := f.cache.use(ctx, src, func(store *filesystem.Storage, _ string) error {
		before, err := f.commitTree(ctx, src, store, from)
		if err != nil {
			return err
		}
		after, err := f.commitTree(ctx, src, store, to)
		if err != nil {
			return err
		}
		commit, err := object.GetCommit(store, plumbing.NewHash(to))
		if err != nil {
			return err
		}
		out.Commit = describeCommit(commit)
		// Similarity detection would read blobs before include is applied.
		changes, err := object.DiffTreeWithOptions(ctx, before, after, &object.DiffTreeOptions{
			DetectRenames: true, OnlyExactRenames: true,
		})
		if err != nil {
			return err
		}
		sort.Sort(changes)
		return f.diffChanges(ctx, src, store, changes, include, &out)
	})
	return out, fetchError(src, nil, err)
}

// commitTree is commit's full tree from the cache, fetched by hash (depth 1, filter=blob:none)
// when it is not there. Runs inside f.cache.use with the store given.
func (f *Fetcher) commitTree(ctx context.Context, src Source, store *filesystem.Storage, commit string) (*object.Tree, error) {
	head := plumbing.NewHash(commit)
	tree, err := treeOf(ctx, store, head)
	if !errors.Is(err, plumbing.ErrObjectNotFound) {
		return tree, err
	}
	session, adv, err := f.session(ctx, src)
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return nil, fmt.Errorf("%w: %s", ErrRefNotFound, commit)
	}
	if err != nil {
		return nil, err
	}
	defer session.Close()
	_, err = f.upload(ctx, src, store, session, adv, []plumbing.Hash{head}, packp.DepthCommits(1), "blob:none")
	if err != nil {
		if errors.Is(err, ErrAuth) || errors.Is(err, ErrNotFound) {
			return nil, err
		}
		detail := err.Error()
		var remote *githttp.Err
		if errors.As(err, &remote) {
			detail = strings.TrimSpace(remote.Reason)
		}
		if errors.Is(err, plumbing.ErrObjectNotFound) || detail == plumbing.ErrObjectNotFound.Error() ||
			strings.Contains(detail, "not our ref "+head.String()) {
			return nil, fmt.Errorf("%w: %w", ErrRefNotFound, err)
		}
		return nil, err
	}
	if _, err := object.GetCommit(store, head); errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrRefNotFound, commit)
	} else if err != nil {
		return nil, err
	}
	return treeOf(ctx, store, head)
}
