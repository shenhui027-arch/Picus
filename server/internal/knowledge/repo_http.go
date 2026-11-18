package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
)

func (m *Module) registerRepos(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/repos", "viewer", m.listRepos)
	r.Handle("POST /api/v1/knowledge/repos/check", "admin", m.checkRepo)
	r.Handle("POST /api/v1/knowledge/repos", "admin", m.createRepo)
	r.Handle("PUT /api/v1/knowledge/repos/{id}", "admin", m.updateRepo)
	r.Handle("DELETE /api/v1/knowledge/repos/{id}", "admin", m.deleteRepo)
	r.Handle("POST /api/v1/knowledge/repos/{id}/sync", "admin", m.requestRepoSync)
	m.historyRoutes(r)
	m.readRoutes(r)
}

type repoRequest struct {
	Name            string   `json:"name"`
	URL             string   `json:"url"`
	Branch          string   `json:"branch"`
	Version         string   `json:"version"`
	NotesPaths      []string `json:"notes_paths"`
	Token           string   `json:"token"`
	ClearToken      bool     `json:"clear_token"`
	IncludePaths    []string `json:"include_paths"`
	ExcludePaths    []string `json:"exclude_paths"`
	Extensions      []string `json:"extensions"`
	IntervalMinutes *int     `json:"interval_minutes"`
	VectorEnabled   *bool    `json:"vector_enabled"`
}

func (req repoRequest) input() (repoInput, error) {
	in := repoInput{
		name: strings.TrimSpace(req.Name), url: req.URL, branch: req.Branch, version: strings.TrimSpace(req.Version),
		token: strings.TrimSpace(req.Token), clearToken: req.ClearToken, intervalMinutes: 60,
		vectorEnabledOmitted: req.VectorEnabled == nil,
	}
	if req.VectorEnabled != nil {
		in.vectorEnabled = *req.VectorEnabled
	}
	if n := utf8.RuneCountInString(in.name); n == 0 || n > 100 || hasControl(in.name) {
		return repoInput{}, userErrorCode("knowledge.repo_name_invalid", "来源名称须为 1–100 个字，且不含控制字符")
	}
	if err := validateRepoTarget(in.url, in.branch, in.version); err != nil {
		return repoInput{}, err
	}
	if len(in.token) > 1000 || hasControl(in.token) {
		return repoInput{}, userErrorCode("knowledge.repo_token_invalid", "访问令牌不能超过 1000 字节，且不含控制字符")
	}
	if req.ExcludePaths == nil {
		req.ExcludePaths = defaultRepoExcludes
	}
	if req.Extensions == nil {
		req.Extensions = defaultRepoExtensions
	}
	if req.NotesPaths == nil {
		req.NotesPaths = defaultRepoNotesPaths
	}
	var err error
	if in.notesPaths, err = normalizeRepoRules(req.NotesPaths, false); err != nil {
		return repoInput{}, err
	}
	if in.includePaths, err = normalizeRepoRules(req.IncludePaths, false); err != nil {
		return repoInput{}, err
	}
	if in.excludePaths, err = normalizeRepoRules(req.ExcludePaths, false); err != nil {
		return repoInput{}, err
	}
	if in.extensions, err = normalizeRepoRules(req.Extensions, true); err != nil {
		return repoInput{}, err
	}
	if len(in.extensions) == 0 {
		return repoInput{}, userErrorCode("knowledge.repo_extensions_required", "请至少选择一种要索引的文件类型")
	}
	if req.IntervalMinutes != nil {
		in.intervalMinutes = *req.IntervalMinutes
	}
	if in.intervalMinutes != 0 && (in.intervalMinutes < minRepoInterval || in.intervalMinutes > maxRepoInterval) {
		return repoInput{}, userErrorCode("knowledge.repo_interval_invalid", "同步间隔须为 0 或 %d–%d 分钟", minRepoInterval, maxRepoInterval)
	}
	return in, nil
}

// validateRepoTarget checks an address, a branch and a version ("" for none).
func validateRepoTarget(rawURL, branch, version string) error {
	u, err := url.Parse(rawURL)
	if err != nil || len(rawURL) > 500 || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || strings.ContainsAny(rawURL, "?#") {
		return userErrorCode("knowledge.repo_url_invalid", "只支持不超过 500 字符的 http(s) 地址，不能带查询串或片段；令牌请填在令牌栏而不是地址里")
	}
	if !validRefName(branch) {
		return userErrorCode("knowledge.repo_branch_invalid", "分支名须为不超过 200 个字的有效名称，不能含空白、控制字符、\\ : ? * [ ^ ~ 或 ..，不能以 - 或 / 开头或以 / 结尾")
	}
	if version != "" && !validRefName(version) {
		return userErrorCode("knowledge.repo_version_invalid", "版本须为不超过 200 个字的有效标签名，不能含空白、控制字符、\\ : ? * [ ^ ~ 或 ..，不能以 - 或 / 开头或以 / 结尾")
	}
	return nil
}

// validRefName is a branch or tag name Git accepts, a little stricter.
func validRefName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 200 && !hasControl(name) && strings.IndexFunc(name, unicode.IsSpace) < 0 &&
		!strings.ContainsAny(name, `\:?*[^~`) && !strings.Contains(name, "..") &&
		!strings.HasPrefix(name, "-") && !strings.HasPrefix(name, "/") && !strings.HasSuffix(name, "/")
}

func normalizeRepoRules(values []string, extensions bool) ([]string, error) {
	invalid := func() error {
		return userErrorCode("knowledge.repo_rules_invalid", "每组规则最多 %d 项，每项最多 %d 个字，不能含控制字符或 .. 路径段，扩展名不能含 /", maxRepoRules, maxRepoRuleRunes)
	}
	if len(values) > maxRepoRules {
		return nil, invalid()
	}
	result := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.ReplaceAll(strings.TrimSpace(value), `\`, "/")
		value = strings.Trim(strings.TrimPrefix(value, "./"), "/")
		for segment := range strings.SplitSeq(value, "/") {
			if segment == ".." {
				return nil, invalid()
			}
		}
		if extensions {
			value = strings.TrimPrefix(value, ".")
		}
		if value == "" {
			continue
		}
		if hasControl(value) || utf8.RuneCountInString(value) > maxRepoRuleRunes || extensions && strings.Contains(value, "/") {
			return nil, invalid()
		}
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result, nil
}

func (m *Module) presentRepo(repo Repo) Repo {
	if repo.Offline {
		repo.History = History{Status: "unavailable", Detail: "offline", Reason: "offline"}
	}
	repo.CreatedAt = repo.CreatedAt.In(m.loc).Truncate(time.Second)
	repo.UpdatedAt = repo.UpdatedAt.In(m.loc).Truncate(time.Second)
	if repo.LastSyncedAt != nil {
		t := repo.LastSyncedAt.In(m.loc).Truncate(time.Second)
		repo.LastSyncedAt = &t
	}
	if repo.LastAttemptAt != nil {
		t := repo.LastAttemptAt.In(m.loc).Truncate(time.Second)
		repo.LastAttemptAt = &t
	}
	if repo.History.CheckedAt != nil {
		t := repo.History.CheckedAt.In(m.loc).Truncate(time.Second)
		repo.History.CheckedAt = &t
	}
	return repo
}

type RepoSummary struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Offline bool   `json:"offline"`
	// The release the index holds and its commit, so that a document's revision can be shown by
	// the tag's name. Every signed-in user already sees the commit on each document.
	IndexedVersion string `json:"indexed_version"`
	LastCommit     string `json:"last_commit"`
	// Unindexed are the top-level folders an index limit left out: a search that finds nothing
	// there has not looked (the agent's tools say so).
	Unindexed []string `json:"unindexed,omitempty"`
}

func (m *Module) listRepos(w http.ResponseWriter, r *http.Request, user auth.User) {
	rows, err := m.store.listRepos(r.Context())
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if !user.Can("admin") {
		items := make([]RepoSummary, len(rows))
		for i, row := range rows {
			items[i] = RepoSummary{ID: row.ID, Name: row.Name, Status: row.Status, Offline: row.Offline, IndexedVersion: row.IndexedVersion, LastCommit: row.LastCommit}
			for _, dir := range row.Stats.Unindexed {
				items[i].Unindexed = append(items[i].Unindexed, dir.Dir)
			}
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
		return
	}
	items := make([]Repo, len(rows))
	for i, row := range rows {
		items[i] = m.presentRepo(row.Repo)
		if row.GraphCommit != "" {
			snap, ok, err := m.store.publishedSnapshot(r.Context(), row.ID)
			if err != nil {
				m.writeRepoError(w, r, err)
				return
			}
			if ok {
				items[i].GraphCommit = snap.Commit
				items[i].Graph = &RepoGraph{Commit: snap.Commit, Ref: snap.Ref, PublishedAt: snap.Published, Stats: snap.Stats}
			}
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": len(items),
		"defaults": map[string]any{"extensions": defaultRepoExtensions, "exclude_paths": defaultRepoExcludes, "notes_paths": defaultRepoNotesPaths, "interval_minutes": 60},
		"limits": map[string]any{
			"file_bytes": repoFileMax, "files": repoFilesMax, "chunks": repoChunksMax, "notes_files": repoNotesFilesMax, "notes_chunks": repoNotesChunksMax,
			"transfer_bytes": repoTransferMax, "timeout_seconds": int(repoSyncTimeout / time.Second),
		},
	})
}

func (m *Module) checkRepo(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req struct {
		ID      int64  `json:"id"`
		URL     string `json:"url"`
		Branch  string `json:"branch"`
		Version string `json:"version"`
		Token   string `json:"token"`
		// The rules, optional: with them the check estimates how many files would be indexed.
		IncludePaths []string `json:"include_paths"`
		ExcludePaths []string `json:"exclude_paths"`
		Extensions   []string `json:"extensions"`
		NotesPaths   []string `json:"notes_paths"`
	}
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	req.Version = strings.TrimSpace(req.Version)
	req.Token = strings.TrimSpace(req.Token)
	var row repoRow
	if req.ID != 0 {
		var err error
		if row, err = m.store.repo(r.Context(), req.ID); err != nil {
			m.writeRepoError(w, r, err)
			return
		}
		if row.Offline {
			m.writeRepoError(w, r, repoOfflineError())
			return
		}
	}
	if err := validateRepoTarget(req.URL, req.Branch, req.Version); err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	token, _, err := m.repoToken(row, req.URL, req.Token, false)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	refs, err := checkRepoTarget(r.Context(), repoTarget{url: req.URL, branch: req.Branch, version: req.Version, token: token})
	if err != nil {
		failure := &repoError{code: "knowledge.repo_unreachable"}
		var re *repoError
		if errors.As(err, &re) {
			failure = re
		}
		// A version missing on the server still lists the tags, to choose another.
		tags := refs.tags
		if tags == nil {
			tags = []string{}
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"ok": false, "code": failure.code, "detail": failure.detail, "tags": tags})
		return
	}
	// commit is what the code would be indexed at; tags, newest version first, are the choices of
	// version.
	out := map[string]any{"ok": true, "commit": refs.code(), "branch_commit": refs.branch, "tags": refs.tags}
	if req.Extensions != nil {
		if estimate := m.estimateFiles(r.Context(), req.ID, repoTarget{url: req.URL, branch: req.Branch, version: req.Version, token: token},
			req.IncludePaths, req.ExcludePaths, req.Extensions, req.NotesPaths); estimate != nil {
			out["estimate"] = estimate
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

// repoEstimateTimeout bounds the estimate of a check, on top of the check itself.
const repoEstimateTimeout = 20 * time.Second

// estimateFiles counts the files the rules would index at the commit the code is indexed at, from
// the trees alone (gitfetch.Count), so the dialog can say before saving that they will not all fit
// and suggest include paths. A source not saved yet counts in cache store 0, which a restart clears.
// It is a hint: without version history at hand, or when the server cannot serve trees alone or
// takes too long, there is none.
func (m *Module) estimateFiles(ctx context.Context, id int64, target repoTarget, include, exclude, extensions, notes []string) map[string]int {
	if m.history == nil {
		return nil
	}
	var rules repoRules
	{
		in, err := repoRequest{Name: "x", URL: target.url, Branch: target.branch, Version: target.version,
			IncludePaths: include, ExcludePaths: exclude, Extensions: extensions, NotesPaths: notes}.input()
		if err != nil {
			return nil
		}
		rules = newRepoRules(Repo{IncludePaths: in.includePaths, ExcludePaths: in.excludePaths, Extensions: in.extensions,
			Version: in.version, NotesPaths: in.notesPaths})
	}
	ref := plumbing.NewBranchReferenceName(target.branch).String()
	if target.version != "" {
		ref = plumbing.NewTagReferenceName(target.version).String()
	}
	ctx, cancel := context.WithTimeout(ctx, repoEstimateTimeout)
	defer cancel()
	files, err := m.history.Count(ctx, gitfetch.Source{ID: id, URL: target.url, Token: target.token}, ref, func(filePath string) bool {
		return validRepoPath(filePath) && !rules.notes(filePath) && rules.match(filePath)
	})
	if err != nil {
		return nil
	}
	return map[string]int{"files": files, "limit": repoFilesMax}
}

func checkRepoTarget(ctx context.Context, target repoTarget) (repoRefs, error) {
	ctx, cancel := context.WithTimeout(ctx, repoCheckTimeout)
	defer cancel()
	return probeRepo(ctx, target)
}

// repoToken decides the token a check or save sends to url, and whether the stored one is dropped.
// A stored token is used only for the origin (scheme, host, port) it was saved for; a save that
// points the source at another origin without a new token drops it.
// A token is never sent over plain http.
func (m *Module) repoToken(row repoRow, rawURL, token string, clear bool) (send string, clearStored bool, err error) {
	switch {
	case clear:
		return "", true, nil
	case token != "":
		send = token
	case len(row.tokenSealed) != 0 && gitfetch.SameOrigin(row.URL, rawURL):
		if m.box == nil {
			return "", false, userErrorCode("knowledge.secrets_unavailable", "令牌封存服务不可用，请稍后重试")
		}
		data, err := m.box.Open(repoTokenPurpose, row.tokenSealed)
		if err != nil {
			return "", false, err
		}
		send = string(data)
	case len(row.tokenSealed) != 0:
		return "", true, nil
	}
	if send != "" {
		u, _ := url.Parse(rawURL)
		if u.Scheme == "http" {
			return "", false, userErrorCode("knowledge.repo_token_needs_https", "令牌只能通过 https 发送；http 地址只能接入不需要令牌的仓库")
		}
	}
	return send, false, nil
}

func (m *Module) readRepoInput(w http.ResponseWriter, r *http.Request, row repoRow) (repoInput, []byte, bool) {
	var req repoRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return repoInput{}, nil, false
	}
	if row.Offline {
		if req.URL != "" || req.Branch != "" || req.Version != "" || req.NotesPaths != nil || req.Token != "" || req.ClearToken ||
			req.IncludePaths != nil || req.ExcludePaths != nil || req.Extensions != nil || req.IntervalMinutes != nil {
			m.writeRepoError(w, r, repoOfflineError())
			return repoInput{}, nil, false
		}
		name := strings.TrimSpace(req.Name)
		if utf8.RuneCountInString(name) == 0 || utf8.RuneCountInString(name) > 100 || hasControl(name) {
			m.writeRepoError(w, r, userErrorCode("knowledge.repo_name_invalid", "来源名称须为 1–100 个字，且不含控制字符"))
			return repoInput{}, nil, false
		}
		in := repoInput{name: name, url: row.URL, branch: row.Branch, version: row.Version, notesPaths: row.NotesPaths,
			includePaths: row.IncludePaths, excludePaths: row.ExcludePaths, extensions: row.Extensions, vectorEnabledOmitted: req.VectorEnabled == nil}
		if req.VectorEnabled != nil {
			in.vectorEnabled = *req.VectorEnabled
		}
		return in, nil, true
	}
	in, err := req.input()
	if err != nil {
		m.writeRepoError(w, r, err)
		return repoInput{}, nil, false
	}
	if in.vectorEnabledOmitted {
		in.vectorEnabled = row.VectorEnabled
	}
	if in.onlyVectorChanged(row) {
		return in, nil, true
	}
	token, clearStored, err := m.repoToken(row, in.url, in.token, in.clearToken)
	if err != nil {
		m.writeRepoError(w, r, err)
		return repoInput{}, nil, false
	}
	in.clearToken = clearStored
	if _, err = checkRepoTarget(r.Context(), repoTarget{url: in.url, branch: in.branch, version: in.version, token: token}); err != nil {
		m.writeRepoError(w, r, err)
		return repoInput{}, nil, false
	}
	var sealed []byte
	if in.token != "" && !in.clearToken {
		if sealed, err = m.box.Seal(repoTokenPurpose, []byte(in.token)); err != nil {
			m.writeRepoError(w, r, err)
			return repoInput{}, nil, false
		}
	}
	return in, sealed, true
}

func (m *Module) createRepo(w http.ResponseWriter, r *http.Request, user auth.User) {
	in, sealed, ok := m.readRepoInput(w, r, repoRow{})
	if !ok {
		return
	}
	row, err := m.store.createRepo(r.Context(), in, sealed, user.Username)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	m.wakeRepoSync()
	m.wakeIndexer()
	httpapi.WriteJSON(w, http.StatusCreated, m.presentRepo(row.Repo))
}

func (m *Module) updateRepo(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	row, err := m.store.repo(r.Context(), id)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	in, sealed, ok := m.readRepoInput(w, r, row)
	if !ok {
		return
	}
	urlChanged := row.URL != in.url
	row, err = m.store.updateRepo(r.Context(), id, in, sealed, user.Username)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if urlChanged && m.historyCache != nil {
		if err := m.historyCache.Remove(id); err != nil {
			m.writeRepoError(w, r, err)
			return
		}
	}
	if row.Status == "syncing" {
		m.wakeRepoSync()
	}
	m.wakeIndexer()
	httpapi.WriteJSON(w, http.StatusOK, m.presentRepo(row.Repo))
}

func (m *Module) deleteRepo(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	if err := m.store.deleteRepo(r.Context(), id, user.Username); err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	m.collectWanted.Store(true)
	m.wakeRepoSync()
	if m.historyCache != nil {
		if err := m.historyCache.Remove(id); err != nil {
			m.writeRepoError(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) requestRepoSync(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	if err := m.store.requestSync(r.Context(), id, user.Username); err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	m.wakeRepoSync()
	row, err := m.store.repo(r.Context(), id)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusAccepted, m.presentRepo(row.Repo))
}

func repoID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.repo_source_not_found", "仓库来源不存在")
		return 0, false
	}
	return id, true
}

func (m *Module) writeRepoError(w http.ResponseWriter, r *http.Request, err error) {
	var ue *userError
	var re *repoError
	switch {
	case errors.As(err, &ue):
		status := http.StatusBadRequest
		if ue.code == "knowledge.secrets_unavailable" {
			status = http.StatusServiceUnavailable
		}
		if ue.params != nil {
			httpapi.WriteErrorParams(w, status, ue.code, ue.message, ue.params)
		} else {
			httpapi.WriteErrorCode(w, status, ue.code, ue.message)
		}
	case errors.Is(err, errRepoNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.repo_source_not_found", "仓库来源不存在")
	case errors.Is(err, errRepoNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.repo_name_taken", "来源名称已被使用")
	case errors.Is(err, errTooManyRepos):
		httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.repo_limit", fmt.Sprintf("最多添加 %d 个仓库来源", maxRepos))
	case errors.As(err, &re):
		httpapi.WriteErrorParams(w, http.StatusUnprocessableEntity, re.code, repoCheckMessage(re.code), map[string]any{"detail": re.detail})
	default:
		httpapi.Fail(m.log, w, r, err)
	}
}

func repoCheckMessage(code string) string {
	switch code {
	case "knowledge.repo_auth_failed":
		return "认证失败，请检查访问令牌"
	case "knowledge.repo_not_found":
		return "仓库不存在或没有访问权限"
	case "knowledge.repo_branch_not_found":
		return "分支不存在"
	case "knowledge.repo_version_not_found":
		return "版本标签不存在"
	case "knowledge.repo_version_not_commit":
		return "版本标签没有指向提交"
	case "knowledge.repo_redirected":
		return "服务器要求跳转到别的地址，已拒绝，请填写最终地址"
	case "knowledge.repo_timeout":
		return "连接超时"
	case "knowledge.repo_too_large":
		return "仓库超过传输上限"
	default:
		return "无法连接仓库"
	}
}
