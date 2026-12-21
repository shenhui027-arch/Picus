package gitfetch

import (
	"context"
	"errors"
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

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
