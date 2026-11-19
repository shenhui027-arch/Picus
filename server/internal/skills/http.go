package skills

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/skilltool"
)

// Register adds the skill routes.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/skills", "viewer", m.list)
	r.Handle("GET /api/v1/skills/{name}", "viewer", m.getHandler)
	r.Handle("POST /api/v1/skills", "admin", m.createHandler)
	r.Handle("PUT /api/v1/skills/{name}", "admin", m.updateHandler)
	r.Handle("PUT /api/v1/skills/{name}/tools/{tool}", "admin", m.toolHandler)
	r.Handle("GET /api/v1/skills/{name}/tools/{tool}/runs", "viewer", m.toolRunsHandler)
	r.Handle("DELETE /api/v1/skills/{name}", "admin", m.deleteHandler)
	r.Handle("POST /api/v1/skills/{name}/enable", "admin", m.enableHandler(true))
	r.Handle("POST /api/v1/skills/{name}/disable", "admin", m.enableHandler(false))
	r.Handle("POST /api/v1/skills/{name}/copy", "admin", m.copyHandler)
	r.Handle("POST /api/v1/skills/upload", "admin", m.uploadHandler)
	r.Handle("GET /api/v1/skills/{name}/download", "viewer", m.downloadHandler)
}

func skillView(e entry, s state, toolStates map[string]toolState, runStats map[string]toolRunStat, lang string, detail bool) Skill {
	meta := e.Meta
	files := e.Files
	if files == nil {
		files = []string{}
	}
	item := Skill{
		Name: meta.Name, Title: meta.Title(""), Description: meta.Description,
		DisplayTitle: meta.Title(lang), DisplayDescription: meta.DescriptionIn(lang),
		Category: meta.Category(), Tools: meta.Tools(), Source: e.source, OverridesBuiltin: e.overrides,
		Enabled: s.Enabled, Uses: s.Uses, LastUsedAt: s.LastUsedAt, UpdatedAt: e.modified, Files: files,
	}
	if detail {
		item.Instructions = e.Body
		item.Findings = e.warnings
	}
	item.SkillTools = make([]SkillTool, 0, len(e.Tools))
	for _, t := range e.Tools {
		title := t.Title
		switch lang {
		case "zh-TW":
			title = cmp.Or(t.TitleZhTW, title)
		case "en":
			title = cmp.Or(t.TitleEn, title)
		}
		runtimes := t.Runtimes
		if len(runtimes) == 0 {
			runtimes = []string{skilltool.RuntimeProcess, skilltool.RuntimeContainer, skilltool.RuntimePod}
		}
		key := meta.Name + "/" + t.Name
		s, recorded := toolStates[e.source+"/"+key]
		stats := runStats[key]
		enabled, stale := toolEnabled(e.source, t, s, recorded)
		checks := t.lint
		if checks == nil {
			checks = []skilltool.LintFinding{}
		}
		tool := SkillTool{
			Name: t.Name, Title: cmp.Or(title, t.Name), Description: t.Description,
			Component: t.Component, Kind: t.Kind(), Runtimes: runtimes,
			TimeoutSeconds: cmp.Or(t.TimeoutSeconds, skilltool.DefaultTimeout),
			MaxOutputKB:    cmp.Or(t.MaxOutputKB, skilltool.DefaultOutputKB),
			Params:         make([]SkillToolParam, 0, len(t.Params)),
			Hash:           t.hash, Enabled: enabled, Stale: stale, UpdatedBy: s.UpdatedBy,
			Checks: checks, Blocked: len(checks) > 0,
			Runs: stats.runs, LastRunAt: stats.lastAt,
		}
		if recorded {
			tool.UpdatedAt = &s.UpdatedAt
		}
		if t.Script != nil {
			tool.ScriptFile = t.Script.File
		}
		if detail {
			tool.Content = toolContent(t)
		}
		for _, p := range t.Params {
			values := p.Values
			if values == nil {
				values = []string{}
			}
			tool.Params = append(tool.Params, SkillToolParam{
				Name: p.Name, Type: p.Type, Required: p.Required, Description: p.Description,
				Pattern: p.Pattern, Min: p.Min, Max: p.Max, Values: values, Default: p.Default,
			})
		}
		item.SkillTools = append(item.SkillTools, tool)
	}
	return item
}

func (m *Module) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	c := m.snapshot()
	states, err := m.states(r.Context())
	if m.failed(w, r, err) {
		return
	}
	toolStates, err := m.toolStates(r.Context())
	if m.failed(w, r, err) {
		return
	}
	runStats, err := m.toolRunStats(r.Context())
	if m.failed(w, r, err) {
		return
	}
	lang := r.URL.Query().Get("lang")
	items := make([]Skill, 0, len(c.skills))
	for name, e := range c.skills {
		items = append(items, skillView(e, stateOf(states, name), toolStates, runStats, lang, false))
	}
	slices.SortFunc(items, func(a, b Skill) int {
		return cmp.Or(cmp.Compare(b.Uses, a.Uses), strings.Compare(a.Name, b.Name))
	})
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) skill(ctx context.Context, name, lang string) (Skill, error) {
	e, ok := m.snapshot().skills[name]
	if !ok {
		return Skill{}, errNotFound
	}
	states, err := m.states(ctx)
	if err != nil {
		return Skill{}, err
	}
	toolStates, err := m.toolStates(ctx)
	if err != nil {
		return Skill{}, err
	}
	runStats, err := m.toolRunStats(ctx)
	if err != nil {
		return Skill{}, err
	}
	return skillView(e, stateOf(states, name), toolStates, runStats, lang, true), nil
}

func (m *Module) write(w http.ResponseWriter, r *http.Request, status int, name string) {
	item, err := m.skill(r.Context(), name, r.URL.Query().Get("lang"))
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, status, item)
}

func (m *Module) getHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.write(w, r, http.StatusOK, r.PathValue("name"))
}

func (m *Module) createHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in Input
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	name, err := m.create(r.Context(), user, in)
	if m.failed(w, r, err) {
		return
	}
	m.write(w, r, http.StatusCreated, name)
}

func (m *Module) updateHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in Input
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	name, err := m.update(r.Context(), user, r.PathValue("name"), in)
	if m.failed(w, r, err) {
		return
	}
	m.write(w, r, http.StatusOK, name)
}

func (m *Module) deleteHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	if m.failed(w, r, m.remove(r.Context(), user, r.PathValue("name"))) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) enableHandler(enabled bool) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, user auth.User) {
		name := r.PathValue("name")
		if m.failed(w, r, m.setEnabled(r.Context(), user, name, enabled)) {
			return
		}
		m.write(w, r, http.StatusOK, name)
	}
}

func (m *Module) toolHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in struct {
		Enabled *bool  `json:"enabled"`
		Hash    string `json:"hash"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if in.Enabled == nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "request.invalid_json", "enabled 必须是布尔值")
		return
	}
	name, tool := r.PathValue("name"), r.PathValue("tool")
	if m.failed(w, r, m.setToolEnabled(r.Context(), user, name, tool, in.Hash, *in.Enabled)) {
		return
	}
	m.write(w, r, http.StatusOK, name)
}

func (m *Module) toolRunsHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	name, tool := r.PathValue("name"), r.PathValue("tool")
	e, ok := m.snapshot().skills[name]
	if !ok {
		m.failed(w, r, errNotFound)
		return
	}
	if !slices.ContainsFunc(e.Tools, func(t declaredTool) bool { return t.Name == tool }) {
		m.failed(w, r, errToolNotFound)
		return
	}
	limit := 20
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, 100)
	}
	items, err := m.toolRuns(r.Context(), name, tool, limit)
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) copyHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	name, err := m.copySkill(r.Context(), user, r.PathValue("name"))
	if m.failed(w, r, err) {
		return
	}
	m.write(w, r, http.StatusCreated, name)
}

func (m *Module) uploadHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "skills.cross_site_refused", "不允许跨站上传技能")
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/zip" {
		httpapi.WriteErrorCode(w, http.StatusUnsupportedMediaType, "skills.not_zip", "请求体必须是 ZIP 文件")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxZipBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		httpapi.WriteErrorParams(w, http.StatusRequestEntityTooLarge, "skills.upload_too_large",
			fmt.Sprintf("技能压缩包不能超过 %d MB", maxZipBytes>>20), map[string]any{"max_mb": maxZipBytes >> 20})
		return
	}
	if m.failed(w, r, err) {
		return
	}
	name, findings, err := m.upload(r.Context(), user, data, r.URL.Query().Get("overwrite") == "true")
	if m.failed(w, r, err) {
		return
	}
	item, err := m.skill(r.Context(), name, r.URL.Query().Get("lang"))
	if m.failed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"skill": item, "findings": findings})
}

func (m *Module) downloadHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	name := r.PathValue("name")
	e, ok := m.snapshot().skills[name]
	if !ok {
		m.failed(w, r, errNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, name))
	if err := pack(w, e.path, name); err != nil {
		m.log.Error("download skill", "skill", name, "error", err)
		panic(http.ErrAbortHandler)
	}
}

// failed answers for err and reports whether there was one.
func (m *Module) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	var invalid *invalidError
	var exists *existsError
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "skills.not_found", "技能不存在")
	case errors.Is(err, errToolNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "skills.tool_not_found", "技能工具不存在")
	case errors.Is(err, errToolChanged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.tool_changed", "工具内容已变更，请刷新后重新确认")
	case errors.Is(err, errToolUnsafe):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.tool_unsafe", "脚本没有通过只读检查，不能启用")
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.name_taken", "已有同名的技能，请换一个名称")
	case errors.Is(err, errReadonly):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.readonly", "内置技能是只读的，可以停用它，或复制一份再改")
	case errors.Is(err, errNoUserDir):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.no_user_dir", "没有配置用户技能目录（skills.user_dirs），不能保存技能")
	case errors.As(err, &invalid):
		httpapi.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"error": "技能不符合规范，见逐条说明", "code": "skills.invalid", "findings": invalid.findings,
		})
	case errors.As(err, &exists):
		httpapi.WriteJSON(w, http.StatusConflict, map[string]any{
			"error": "已有同名技能，确认后可以覆盖", "code": "skills.exists",
			"params": map[string]any{"name": exists.name}, "findings": exists.findings,
		})
	default:
		httpapi.Fail(m.log, w, r, err)
	}
	return true
}
