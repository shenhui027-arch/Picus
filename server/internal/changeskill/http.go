package changeskill

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Register adds the change skill API. Error codes use the "change_skill." prefix.
//
//	POST /api/v1/changes/{id}/skill-drafts   ExtractRequest  -> Draft (201)          operator
//	GET  /api/v1/change-skills?status=&change_id=  -        -> {"items": []Summary} operator
//	GET  /api/v1/change-skills/{id}          -               -> Draft                operator
//	PUT  /api/v1/change-skills/{id}          UpdateRequest   -> Draft                operator (author)
//	POST /api/v1/change-skills/{id}/publish  PublishRequest  -> Draft                admin (not author)
//	POST /api/v1/change-skills/{id}/archive  ArchiveRequest  -> Draft                operator (admin, or author of a draft)
//
// Errors:
//
//	400 change_skill.invalid_id / invalid_status / invalid_body / invalid_text (NUL in a string)
//	404 change_skill.not_found, change_skill.change_not_found
//	409 change_skill.change_open        the change is not closed yet
//	409 change_skill.no_component       no catalog entry for the component
//	409 change_skill.no_model           no default chat model is configured
//	502 change_skill.proposal_failed    the model call failed or its answer could not be read
//	403 change_skill.edit_forbidden     not the author
//	403 change_skill.self_publish       the author tried to publish
//	403 change_skill.archive_forbidden  not admin, or not the author of a draft
//	409 change_skill.not_draft          published or archived already
//	409 change_skill.digest_changed     the draft changed since the reviewer loaded it
//	409 change_skill.name_taken         a skill of that name exists and is not from a change
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("POST /api/v1/changes/{id}/skill-drafts", "operator", m.extractHTTP)
	r.Handle("GET /api/v1/change-skills", "operator", m.listHTTP)
	r.Handle("GET /api/v1/change-skills/{id}", "operator", m.getHTTP)
	r.Handle("PUT /api/v1/change-skills/{id}", "operator", m.updateHTTP)
	r.Handle("POST /api/v1/change-skills/{id}/publish", "admin", m.publishHTTP)
	r.Handle("POST /api/v1/change-skills/{id}/archive", "operator", m.archiveHTTP)
}

// The handlers follow internal/changes/http.go: parse the path id (positive int64, else
// invalid_id), httpapi.ReadJSON the body, reject NUL in strings, call the method, map errors with
// errors.Is to the codes listed on Register (pgx.ErrNoRows -> not_found; for extract, a missing
// change -> change_not_found), anything else httpapi.Fail. Messages are zh-CN like the changes
// package. PUT reads the body as raw JSON {"plan": ...} and passes the plan bytes through
// DecodePlan, so unknown fields become findings instead of a 400.

func changeSkillID(w http.ResponseWriter, text string) (int64, bool) {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_skill.invalid_id", "编号无效")
		return 0, false
	}
	return id, true
}

func jsonHasNUL(data []byte) bool {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(&value) == nil && hasNUL(value)
}

func hasNUL(value any) bool {
	switch value := value.(type) {
	case string:
		return strings.ContainsRune(value, 0)
	case []any:
		return slices.ContainsFunc(value, hasNUL)
	case map[string]any:
		for k, v := range value {
			if strings.ContainsRune(k, 0) || hasNUL(v) {
				return true
			}
		}
	}
	return false
}

func invalidText(w http.ResponseWriter) {
	httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_skill.invalid_text", "文本不能包含空字符")
}

func invalidBody(w http.ResponseWriter, message string) {
	httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_skill.invalid_body", message)
}

func replyDraft(w http.ResponseWriter, r *http.Request, draft Draft, err error, status int) {
	if err == nil {
		httpapi.WriteJSON(w, status, draft)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if status == http.StatusCreated {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "change_skill.change_not_found", "变更不存在")
		} else {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "change_skill.not_found", "技能修订不存在")
		}
		return
	}
	for _, item := range []struct {
		err        error
		status     int
		code, text string
	}{
		{ErrChangeOpen, 409, "change_open", "变更尚未收尾"},
		{ErrNoComponent, 409, "no_component", "组件未登记提炼规则"},
		{ErrNoModel, 409, "no_model", "未配置默认对话模型"},
		{ErrProposal, 502, "proposal_failed", "模型提炼失败或提案无法读取"},
		{ErrNotEditor, 403, "edit_forbidden", "只有作者可以编辑草稿"},
		{ErrSelfPublish, 403, "self_publish", "须由作者以外的管理员发布"},
		{ErrNotArchiver, 403, "archive_forbidden", "只有管理员或草稿作者可以归档"},
		{ErrNotDraft, 409, "not_draft", "修订已发布或归档"},
		{ErrDigestChanged, 409, "digest_changed", "草稿内容已变更，请重新审阅"},
		{ErrNameTaken, 409, "name_taken", "已有同名技能"},
	} {
		if errors.Is(err, item.err) {
			httpapi.WriteErrorCode(w, item.status, "change_skill."+item.code, item.text)
			return
		}
	}
	httpapi.Fail(slog.Default(), w, r, err)
}

func (m *Module) extractHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeSkillID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var in ExtractRequest
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if strings.ContainsRune(in.Component+in.Kind, 0) {
		invalidText(w)
		return
	}
	if in.Kind != "" && in.Kind != "upgrade" && in.Kind != "config_change" {
		invalidBody(w, "处置计划类型须为 upgrade 或 config_change")
		return
	}
	draft, err := m.Extract(r.Context(), user, id, in)
	replyDraft(w, r, draft, err, http.StatusCreated)
}

func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	status := query.Get("status")
	switch status {
	case "", StatusDraft, StatusPublished, StatusArchived:
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_skill.invalid_status", "状态须为 draft、published 或 archived")
		return
	}
	var changeID int64
	if query.Has("change_id") {
		var ok bool
		changeID, ok = changeSkillID(w, query.Get("change_id"))
		if !ok {
			return
		}
	}
	items, err := m.List(r.Context(), status, changeID)
	if err != nil {
		httpapi.Fail(slog.Default(), w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string][]Summary{"items": items})
}

func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeSkillID(w, r.PathValue("id"))
	if !ok {
		return
	}
	draft, err := m.Get(r.Context(), user, id)
	replyDraft(w, r, draft, err, http.StatusOK)
}

func (m *Module) updateHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeSkillID(w, r.PathValue("id"))
	if !ok {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil || !json.Valid(data) {
		invalidBody(w, "请求体须为 256 KiB 以内的 JSON")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	var in struct {
		Plan json.RawMessage `json:"plan"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if len(in.Plan) == 0 || bytes.Equal(in.Plan, []byte("null")) {
		invalidBody(w, "请提供技能计划")
		return
	}
	if jsonHasNUL(in.Plan) {
		invalidText(w)
		return
	}
	plan, findings := DecodePlan(in.Plan)
	draft, err := m.Update(r.Context(), user, id, plan, findings)
	replyDraft(w, r, draft, err, http.StatusOK)
}

func (m *Module) publishHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeSkillID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var in PublishRequest
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if strings.ContainsRune(in.Digest, 0) {
		invalidText(w)
		return
	}
	digest, ok := strings.CutPrefix(in.Digest, "sha256:")
	if _, err := hex.DecodeString(digest); !ok || len(digest) != 64 || err != nil {
		invalidBody(w, "内容摘要须为 sha256: 加 64 位十六进制数")
		return
	}
	draft, err := m.Publish(r.Context(), user, id, in)
	replyDraft(w, r, draft, err, http.StatusOK)
}

func (m *Module) archiveHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeSkillID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var in ArchiveRequest
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	if strings.ContainsRune(in.Note, 0) {
		invalidText(w)
		return
	}
	if utf8.RuneCountInString(in.Note) > 2000 {
		invalidBody(w, "归档说明最多 2000 个字符")
		return
	}
	draft, err := m.Archive(r.Context(), user, id, in)
	replyDraft(w, r, draft, err, http.StatusOK)
}
