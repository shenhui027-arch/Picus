package agenttools

import (
	"context"
	"slices"

	"picus/internal/auth"
)

// A code repository source whose files did not all fit its index limits is searched only in part.
// The code tools say which sources and which top-level folders, so that finding nothing there is
// not taken for "it is not in the code".

const partialNote = "partial_repos 里的仓库只索引了一部分（到了文件数或片段数上限），unindexed 是没有索引的顶层目录：在那里没找到不代表代码里没有。"

type partialRepo struct {
	Repo      string   `json:"repo"`
	Unindexed []string `json:"unindexed"`
}

// partialRepos lists the sources cut short among names, or all of them when names is empty. ok is
// false when the list could not be read: the answer stands, but whether its sources are whole is
// then unknown, which is not the same as whole (see partialUnknown).
func (t *toolset) partialRepos(ctx context.Context, user auth.User, names []string) (repos []partialRepo, ok bool) {
	var resp struct {
		Items []struct {
			Name      string   `json:"name"`
			Unindexed []string `json:"unindexed"` // what a viewer gets
			Stats     *struct {
				Unindexed []struct {
					Dir string `json:"dir"`
				} `json:"unindexed"`
			} `json:"stats"` // what an administrator gets
		} `json:"items"`
	}
	if t.get(ctx, user, "/api/v1/knowledge/repos", nil, &resp) != nil {
		return nil, false
	}
	var out []partialRepo
	for _, item := range resp.Items {
		if len(names) > 0 && !slices.Contains(names, item.Name) {
			continue
		}
		dirs := item.Unindexed
		if item.Stats != nil {
			for _, dir := range item.Stats.Unindexed {
				dirs = append(dirs, dir.Dir)
			}
		}
		if len(dirs) > 0 {
			out = append(out, partialRepo{Repo: item.Name, Unindexed: dirs})
		}
	}
	return out, true
}

// partialUnknown is said instead when the sources could not be checked.
const partialUnknown = "未能核对代码仓库的索引是否完整：没找到不代表代码里没有。"

// partialHint is the note to add for an answer over names: which sources are cut short, or that it
// could not be told.
func (t *toolset) partialHint(ctx context.Context, user auth.User, names []string) ([]partialRepo, string) {
	repos, ok := t.partialRepos(ctx, user, names)
	switch {
	case !ok:
		return nil, partialUnknown
	case len(repos) > 0:
		return repos, partialNote
	}
	return nil, ""
}

// reposOf collects the distinct non-empty repository names of hits.
func reposOf[T any](hits []T, repo func(T) string) []string {
	var names []string
	for _, hit := range hits {
		if name := repo(hit); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}
