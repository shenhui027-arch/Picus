package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
)

// Version history: what changed between the releases of a repository source, read on demand from
// its Git server through gitfetch (commits, their changed files, one commit's diff) and cached on
// disk under <data dir>/repo-cache/<source id>. Nothing of it is stored in the database except
// whether the server can serve it (history_status), checked once and again by hand.
//
// Commit messages, diffs and release notes are written by whoever can push to the repository: the
// tools hand them to the model as data (the agent frames every tool result so), and the console
// shows them as plain text. An author's e-mail is never kept (gitfetch drops it). A secret-like
// file or one the source's rules leave out is listed by path only; its content is never fetched.

const (
	historyCacheDir = "repo-cache"
	// historyPageMax is the most commits one version_commits page lists.
	historyPageMax = 100
)

// historySecrets are files whose diff is never fetched, whatever the source's rules say.
var historySecrets = append(slices.Clone(repoSecretFiles), "*.p12", "*.pfx", "*.jks", "*.keystore", "*.env")

// historyLimits are the fetch limits history starts with; a test lowers them before the start.
var historyLimits = gitfetch.DefaultLimits

// History is a source's history availability as the API shows it.
type History struct {
	// Status: "" not checked yet, "ok", "unsupported" (Detail names what the server lacks) or
	// "failed" (the check could not reach the server; Detail is the reason code), or
	// "unavailable" with Reason "offline" for a source carried in a pack.
	Status    string     `json:"status"`
	Detail    string     `json:"detail"`
	Reason    string     `json:"reason,omitempty"`
	CheckedAt *time.Time `json:"checked_at"`
}

func (m *Module) historyRoutes(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/repos/{id}/versions", "viewer", m.repoVersions)
	r.Handle("GET /api/v1/knowledge/repos/{id}/versions/commits", "viewer", m.versionCommits)
	r.Handle("GET /api/v1/knowledge/repos/{id}/commits/{hash}", "viewer", m.commitDetail)
	r.Handle("GET /api/v1/knowledge/repos/{id}/trace", "viewer", m.traceVersions)
	r.Handle("POST /api/v1/knowledge/repos/{id}/history/check", "admin", m.checkHistory)
}

// startHistory opens the cache in the data directory and removes the stores of sources that no
// longer exist. Without a usable cache, history reading answers "unavailable" and the rest of the
// module works as before.
func (m *Module) startHistory(ctx context.Context) {
	if m.dataDir == "" {
		return
	}
	cache, err := gitfetch.OpenCache(filepath.Join(m.dataDir, historyCacheDir), int64(m.repoCache.PerSourceMB)<<20, int64(m.repoCache.TotalMB)<<20)
	if err != nil {
		m.log.Error("open repository history cache", "error", err)
		return
	}
	history := gitfetch.New(cache, historyLimits)
	rows, err := m.store.listRepos(ctx)
	if err != nil {
		m.log.Error("list repository history sources", "error", err)
		return
	}
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	if err := cache.Prune(ids); err != nil {
		// A leftover that cannot be removed only keeps its disk space.
		m.log.Error("prune repository history cache", "error", err)
	}
	m.history, m.historyCache = history, cache
}

// historySource loads a source and opens its token: what gitfetch needs, plus the row.
func (m *Module) historySource(ctx context.Context, id int64) (repoRow, gitfetch.Source, error) {
	row, err := m.store.repo(ctx, id)
	if err != nil {
		return repoRow{}, gitfetch.Source{}, err
	}
	if row.Offline {
		return row, gitfetch.Source{}, userErrorCode("knowledge.repo_offline", "离线来源，没有可连接的 Git 服务")
	}
	if m.history == nil {
		return repoRow{}, gitfetch.Source{}, userErrorCode("knowledge.history_unavailable", "版本追溯不可用：服务端没有可用的缓存目录")
	}
	src := gitfetch.Source{ID: row.ID, URL: row.URL}
	if len(row.tokenSealed) > 0 {
		plaintext, err := m.box.Open(repoTokenPurpose, row.tokenSealed)
		if err != nil {
			return repoRow{}, gitfetch.Source{}, err
		}
		src.Token = string(plaintext)
	}
	return row, src, nil
}

// ensureHistory checks the server's capabilities when the source has not been checked yet (or force
// is set), records the result, and returns an error naming the reason when history cannot be read.
func (m *Module) ensureHistory(ctx context.Context, row repoRow, src gitfetch.Source, force bool) error {
	if row.History.Status == "ok" && !force {
		return nil
	}
	_, err := m.checkHistoryRefs(ctx, row, src)
	return err
}

// historyCheckError is a failed capability check whose outcome was saved successfully.
type historyCheckError struct{ error }

func (e *historyCheckError) Unwrap() error { return e.error }

func (m *Module) checkHistoryRefs(ctx context.Context, row repoRow, src gitfetch.Source) ([]gitfetch.Ref, error) {
	refs, caps, err := m.history.Refs(ctx, src)
	if missing := caps.Missing(); err == nil && len(missing) > 0 {
		err = fmt.Errorf("%w: %s", gitfetch.ErrUnsupported, strings.Join(missing, ","))
	}
	status, detail := "ok", ""
	if err != nil {
		code, reason := historyFailure(err)
		status, detail = "failed", code
		if errors.Is(err, gitfetch.ErrUnsupported) {
			status, detail = "unsupported", reason
		}
	}
	if saveErr := m.store.recordHistory(ctx, row.ID, row.URL, status, detail); saveErr != nil {
		return nil, saveErr
	}
	if err != nil {
		return refs, &historyCheckError{err}
	}
	return refs, nil
}

// repoVersions: GET .../versions. The source's version in use placed among its tags (mapVersions
// over the refs gitfetch lists), its branch, and History. Without a version in use it says so and
// still lists the newest releases, so the model can tell the user to set one.
func (m *Module) repoVersions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	row, src, err := m.historySource(r.Context(), id)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	var refs []gitfetch.Ref
	if row.History.Status == "ok" {
		refs, _, err = m.history.Refs(r.Context(), src)
	} else {
		refs, err = m.checkHistoryRefs(r.Context(), row, src)
	}
	if err != nil && !errors.Is(err, gitfetch.ErrUnsupported) {
		m.writeHistoryError(w, r, err)
		return
	}
	if row.History.Status != "ok" {
		row, err = m.store.repo(r.Context(), id)
		if err != nil {
			m.writeHistoryError(w, r, err)
			return
		}
	}
	tags, branches := historyRefNames(refs)
	out := struct {
		versionMap
		Branch  string   `json:"branch"`
		Tags    []string `json:"tags"`
		History History  `json:"history"`
		Note    string   `json:"note,omitempty"`
	}{versionMap: mapVersions(row.Version, tags, branches), Branch: row.Branch, Tags: tags, History: m.presentRepo(row.Repo).History}
	if row.Version == "" {
		out.Note = "尚未设置在用版本，请管理员在仓库来源里设置；可先查看最新发布版本。"
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

// versionCommits: GET .../versions/commits?to=<tag>&from=<tag>&offset=&limit=. The commits of the
// version to that from does not have, newest first, paged (limit default 30, at most
// historyPageMax). from defaults to the release before to on its line (mapVersions); for the first
// release of a line, to the newest release of the line before. Each commit: hash, title (the first
// line), author name, time; the answer carries total, truncated, linear and the bytes fetched.
func (m *Module) versionCommits(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	to, from := strings.TrimSpace(query.Get("to")), strings.TrimSpace(query.Get("from"))
	if !validRefName(to) || from != "" && !validRefName(from) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_version_invalid", "to 须为有效标签名，from 可省略或填有效标签名")
		return
	}
	offset, limit := 0, 30
	var err error
	if value := query.Get("offset"); value != "" {
		if offset, err = strconv.Atoi(value); err != nil || offset < 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.history_offset_invalid", "offset 须为非负整数")
			return
		}
	}
	if value := query.Get("limit"); value != "" {
		if limit, err = strconv.Atoi(value); err != nil || limit < 1 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.history_limit_invalid", "limit 须为正整数，最多返回 100 条")
			return
		}
	}
	limit = min(limit, historyPageMax)
	if from == "" && !parseSemver(to).ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.history_from_required", "非语义化版本须同时指定 from 和 to 标签")
		return
	}
	// Reversed only on one release line: across lines a higher number may well be the older side (what
	// 3.2.10 has that 3.3.1 lacks, to see whether a fix was backported); linear in the answer says
	// whether from is an ancestor.
	if a, b := parseSemver(from), parseSemver(to); a.ok && b.ok && a.line() == b.line() && a.compare(b) >= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.history_range_reversed", "from 须比 to 早：区间是 to 有而 from 没有的提交")
		return
	}
	row, src, err := m.historySource(r.Context(), id)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	if err := m.ensureHistory(r.Context(), row, src, false); err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	if from == "" {
		refs, _, err := m.history.Refs(r.Context(), src)
		if err != nil {
			m.writeHistoryError(w, r, err)
			return
		}
		tags, branches := historyRefNames(refs)
		versions := mapVersions(to, tags, branches)
		if len(versions.Previous) == 0 {
			// The first release of a line (x.y.0): the newest release of the line before is seldom its
			// ancestor (lines branch apart), so the interval would be cut at 2000 commits.
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.history_from_required", fmt.Sprintf(
				"%s 是这条发布线的第一个版本，和上一发布线的版本往往不是祖先关系，直接比会得到被截断的大区间；请显式给 from（例如它从哪个版本分出来），或改看 %s 之后的区间", to, to))
			return
		}
		from = versions.Previous[0]
	}
	fromRef := ""
	if from != "" {
		fromRef = "refs/tags/" + from
	}
	interval, err := m.history.Interval(r.Context(), src, fromRef, "refs/tags/"+to)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	type commit struct {
		Hash   string    `json:"hash"`
		Title  string    `json:"title"`
		Author string    `json:"author"`
		Time   time.Time `json:"time"`
	}
	total := len(interval.Commits)
	start := min(offset, total)
	items := make([]commit, 0, min(limit, total-start))
	for _, c := range interval.Commits[start : start+min(limit, total-start)] {
		title, _, _ := strings.Cut(c.Message, "\n")
		items = append(items, commit{Hash: c.Hash, Title: strings.TrimSuffix(title, "\r"), Author: c.Author, Time: c.When})
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		From      string   `json:"from"`
		To        string   `json:"to"`
		Items     []commit `json:"items"`
		Total     int      `json:"total"`
		Offset    int      `json:"offset"`
		Limit     int      `json:"limit"`
		Truncated bool     `json:"truncated"`
		Linear    bool     `json:"linear"`
		Bytes     int64    `json:"bytes"`
	}{from, to, items, total, offset, limit, interval.Truncated, interval.Linear, interval.Bytes})
}

// commitDetail: GET .../commits/{hash}. Message, author name, time, parents, changed files with
// added and deleted lines, and the diff of the files the source's rules index (newRepoRules match
// or notes) and not historySecrets; the others listed by path with omitted set. truncated when the
// diff was cut at the limit.
func (m *Module) commitDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	hash := strings.ToLower(r.PathValue("hash"))
	if len(hash) < 7 || len(hash) > 40 || strings.IndexFunc(hash, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
	}) >= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.history_hash_invalid", "提交号须为 7–40 位十六进制哈希；查看详情请使用 40 位完整哈希")
		return
	}
	if len(hash) != 40 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.history_ref_not_found", "无法展开提交前缀，请使用 40 位完整哈希")
		return
	}
	row, src, err := m.historySource(r.Context(), id)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	if err := m.ensureHistory(r.Context(), row, src, false); err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	rules := newRepoRules(row.Repo)
	diff, err := m.history.Diff(r.Context(), src, hash, func(p string) bool {
		return readable(rules, p)
	})
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	parents := append([]string{}, diff.Commit.Parents...)
	httpapi.WriteJSON(w, http.StatusOK, struct {
		Hash      string     `json:"hash"`
		Message   string     `json:"message"`
		Author    string     `json:"author"`
		Time      time.Time  `json:"time"`
		Parents   []string   `json:"parents"`
		Files     []diffFile `json:"files"`
		Truncated bool       `json:"truncated"`
		Bytes     int64      `json:"bytes"`
	}{diff.Commit.Hash, diff.Commit.Message, diff.Commit.Author, diff.Commit.When, parents, diffFiles(diff.Files), diff.Truncated, diff.Bytes})
}

type diffFile struct {
	Path    string `json:"path"`
	From    string `json:"from,omitempty"`
	Action  string `json:"action"`
	Added   *int   `json:"added"` // null when not computed: see uncounted
	Deleted *int   `json:"deleted"`
	// Uncounted: why added and deleted are null (size_limit, transfer_limit, text_budget).
	Uncounted string `json:"uncounted,omitempty"`
	Omitted   bool   `json:"omitted"`
	Binary    bool   `json:"binary"`
	Large     bool   `json:"large"`
	Diff      string `json:"diff,omitempty"`
}

func diffFiles(changes []gitfetch.FileDiff) []diffFile {
	files := make([]diffFile, len(changes))
	for i, f := range changes {
		files[i] = diffFile{Path: f.Path, From: f.From, Action: f.Action, Omitted: f.Omitted, Binary: f.Binary, Large: f.Large, Diff: f.Patch, Uncounted: f.Uncounted}
		if f.Uncounted == "" && !f.Omitted && !f.Binary {
			files[i].Added, files[i].Deleted = &f.Added, &f.Deleted
		}
	}
	return files
}

// checkHistory: POST .../history/check. Checks the server again and returns the new History.
func (m *Module) checkHistory(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	row, src, err := m.historySource(r.Context(), id)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	var checked *historyCheckError
	if err := m.ensureHistory(r.Context(), row, src, true); err != nil && !errors.As(err, &checked) {
		m.writeHistoryError(w, r, err)
		return
	}
	row, err = m.store.repo(r.Context(), id)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.presentRepo(row.Repo))
}

// writeHistoryError names a gitfetch failure: unsupported → 422 knowledge.history_unsupported with
// the missing capabilities as detail; auth, not found, redirect, too large, timeout → the existing
// knowledge.repo_* codes; a bad reference → 404 knowledge.history_ref_not_found.
func (m *Module) writeHistoryError(w http.ResponseWriter, r *http.Request, err error) {
	code, detail := historyFailure(err)
	if code != "server.internal" && err != nil {
		m.log.Warn("read repository history", "error", err)
	}
	status, message := http.StatusUnprocessableEntity, ""
	switch code {
	case "knowledge.history_unsupported":
		message = "版本追溯不可用：服务端不支持按需拉取历史"
	case "knowledge.history_too_large":
		message = "单次取数超过上限（8 MB）"
	case "knowledge.history_busy":
		status, message = http.StatusConflict, "正在为这个来源取数，请稍后再试"
	case "knowledge.history_ref_not_found":
		status, message = http.StatusNotFound, "版本或提交不存在"
	case "knowledge.repo_path_not_found":
		status, message = http.StatusNotFound, "该版本没有这个文件或目录"
	case "knowledge.repo_unreachable":
		status, message = http.StatusBadGateway, "仓库当前不可达：连不上 Git 服务"
	case "knowledge.repo_auth_failed", "knowledge.repo_not_found", "knowledge.repo_redirected", "knowledge.repo_timeout":
		message = repoCheckMessage(code)
	default:
		m.writeRepoError(w, r, err)
		return
	}
	httpapi.WriteErrorParams(w, status, code, message, map[string]any{"detail": detail})
}

func historyFailure(err error) (code, detail string) {
	switch {
	case errors.Is(err, gitfetch.ErrUnsupported):
		_, missing, _ := strings.Cut(err.Error(), gitfetch.ErrUnsupported.Error())
		missing, _, _ = strings.Cut(missing, "\n")
		return "knowledge.history_unsupported", strings.TrimSpace(strings.TrimPrefix(missing, ":"))
	case errors.Is(err, gitfetch.ErrAuth):
		return "knowledge.repo_auth_failed", ""
	case errors.Is(err, gitfetch.ErrNotFound):
		return "knowledge.repo_not_found", ""
	case errors.Is(err, gitfetch.ErrRedirected):
		return "knowledge.repo_redirected", ""
	case errors.Is(err, gitfetch.ErrTooLarge):
		return "knowledge.history_too_large", ""
	case errors.Is(err, gitfetch.ErrBusy):
		return "knowledge.history_busy", ""
	case errors.Is(err, gitfetch.ErrUnreachable):
		return "knowledge.repo_unreachable", ""
	case errors.Is(err, context.DeadlineExceeded):
		return "knowledge.repo_timeout", ""
	case errors.Is(err, gitfetch.ErrRefNotFound):
		return "knowledge.history_ref_not_found", ""
	case errors.Is(err, gitfetch.ErrPathNotFound):
		return "knowledge.repo_path_not_found", ""
	default:
		return "server.internal", ""
	}
}

func historyRefNames(refs []gitfetch.Ref) (tags, branches []string) {
	tags, branches = []string{}, []string{}
	for _, ref := range refs {
		if name, ok := strings.CutPrefix(ref.Name, "refs/tags/"); ok {
			tags = append(tags, name)
		} else if name, ok := strings.CutPrefix(ref.Name, "refs/heads/"); ok {
			branches = append(branches, name)
		}
	}
	return sortTags(tags), branches
}
