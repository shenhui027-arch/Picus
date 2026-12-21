package gitfetch

import (
	"context"
	"errors"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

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
