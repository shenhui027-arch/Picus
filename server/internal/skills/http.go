package skills

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	exportVersion = 1
)

// Register adds the skill routes.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/skills", "viewer", m.list)
	r.Handle("GET /api/v1/skills/export", "viewer", m.export)
	r.Handle("POST /api/v1/skills/import", "admin", m.importHandler)
	r.Handle("GET /api/v1/skills/{id}", "viewer", m.getHandler)
	r.Handle("POST /api/v1/skills", "admin", m.createHandler)
	r.Handle("PUT /api/v1/skills/{id}", "admin", m.updateHandler)
	r.Handle("DELETE /api/v1/skills/{id}", "admin", m.deleteHandler)
	r.Handle("POST /api/v1/skills/{id}/enable", "admin", m.enableHandler(true))
	r.Handle("POST /api/v1/skills/{id}/disable", "admin", m.enableHandler(false))
	r.Handle("POST /api/v1/skills/{id}/copy", "admin", m.copyHandler)
}

func (m *Module) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := query(r.Context(), m.pool, false, "")
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	lang := r.URL.Query().Get("lang")
	for i, s := range items {
		items[i] = m.localizeBuiltin(s, lang)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) getHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	m.write(w, r, http.StatusOK, id)
}

// readInput decodes and checks a create or update body.
func readInput(w http.ResponseWriter, r *http.Request) (Input, bool) {
	var in Input
	if !httpapi.ReadJSON(w, r, &in) {
		return in, false
	}
	in = in.normalized()
	if err := in.validate(); err != nil {
		problem := err.(*inputProblem)
		httpapi.WriteErrorParams(w, http.StatusBadRequest, problem.Code, problem.Message, problem.Params)
		return in, false
	}
	return in, true
}

func (m *Module) createHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	in, ok := readInput(w, r)
	if !ok {
		return
	}
	id, err := m.create(r.Context(), user, in, "skills.create")
	if m.failed(w, r, err) {
		return
	}
	m.write(w, r, http.StatusCreated, id)
}

func (m *Module) updateHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := readInput(w, r)
	if !ok {
		return
	}
	if m.failed(w, r, m.update(r.Context(), user, id, in)) {
		return
	}
	m.write(w, r, http.StatusOK, id)
}

func (m *Module) deleteHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if m.failed(w, r, m.remove(r.Context(), user, id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) enableHandler(enabled bool) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, user auth.User) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if m.failed(w, r, m.setEnabled(r.Context(), user, id, enabled)) {
			return
		}
		m.write(w, r, http.StatusOK, id)
	}
}

func (m *Module) copyHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	newID, err := m.copySkill(r.Context(), user, id)
	if m.failed(w, r, err) {
		return
	}
	m.write(w, r, http.StatusCreated, newID)
}

// exportFile is the JSON shape of an export, and of an import body.
type exportFile struct {
	Version int     `json:"picus_skills"`
	Skills  []Input `json:"skills"`
}

func (m *Module) export(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var items []Skill
	var err error
	if raw := strings.TrimSpace(r.URL.Query().Get("ids")); raw != "" {
		var ids []int64
		for _, part := range strings.Split(raw, ",") {
			id, parseErr := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if parseErr != nil || id <= 0 {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "skills.invalid_ids", "ids 必须是逗号分隔的技能编号")
				return
			}
			ids = append(ids, id)
		}
		items, err = query(r.Context(), m.pool, true, `id = ANY($1)`, ids)
	} else {
		items, err = query(r.Context(), m.pool, true, `NOT builtin`)
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	file := exportFile{Version: exportVersion, Skills: make([]Input, 0, len(items))}
	for _, s := range items {
		file.Skills = append(file.Skills, Input{
			Name: s.Name, Description: s.Description, Category: s.Category, Instructions: s.Instructions, Tools: s.Tools,
		})
	}
	w.Header().Set("Content-Disposition", `attachment; filename="picus-skills.json"`)
	httpapi.WriteJSON(w, http.StatusOK, file)
}

func (m *Module) importHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var file exportFile
	if !httpapi.ReadJSON(w, r, &file) {
		return
	}
	switch {
	case file.Version != exportVersion:
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "skills.import_version_unsupported", "不认识这个文件的版本，请使用 Picus 导出的技能文件",
			map[string]any{"expected": exportVersion})
		return
	case len(file.Skills) == 0:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "skills.import_empty", "文件里没有技能")
		return
	}
	results, err := m.importSkills(r.Context(), user, file.Skills)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"results": results})
}

// failed answers for err and reports whether there was one.
func (m *Module) failed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "skills.not_found", "技能不存在")
	case errors.Is(err, errNameTaken):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.name_taken", "已有同名的技能，请换一个名称")
	case errors.Is(err, errBuiltinEdit):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.builtin_edit", "内置技能不能直接编辑，请复制为自建后再改")
	case errors.Is(err, errBuiltinDelete):
		httpapi.WriteErrorCode(w, http.StatusConflict, "skills.builtin_delete", "内置技能不能删除，可以停用它")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
	return true
}

func (m *Module) write(w http.ResponseWriter, r *http.Request, status int, id int64) {
	s, err := get(r.Context(), m.pool, id)
	if m.failed(w, r, err) {
		return
	}
	if r.Method == http.MethodGet {
		s = m.localizeBuiltin(s, r.URL.Query().Get("lang"))
	}
	httpapi.WriteJSON(w, status, s)
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "skills.not_found", "技能不存在")
		return 0, false
	}
	return id, true
}
