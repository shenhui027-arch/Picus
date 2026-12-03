package changes

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Register adds the change-record API. All routes are operator; closing is further limited to the
// creator or an admin (CloseRecord). Error codes use the "change." prefix.
//
//	POST /api/v1/changes             NewRecord  -> Record (201)
//	GET  /api/v1/changes?status=&page=&page_size= -> {"items": []Record, "total": n}
//	GET  /api/v1/changes?status=&cursor=&page_size= -> {"items": []Record, "total": n, "next_cursor": ""}
//	GET  /api/v1/changes/{id}        -          -> Detail
//	POST /api/v1/changes/{id}/close  Close      -> Record
//
// Linking a terminal window to a change happens in the existing POST /api/v1/terminal/requests,
// which gains an optional "change_id" field (the terminal module calls CanLink).
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("POST /api/v1/changes", "operator", m.createHTTP)
	r.Handle("GET /api/v1/changes", "operator", m.listHTTP)
	r.Handle("GET /api/v1/changes/{id}", "operator", m.getHTTP)
	r.Handle("POST /api/v1/changes/{id}/close", "operator", m.closeHTTP)
}

func (m *Module) createHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in NewRecord
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.title_required", "请填写变更标题")
		return
	}
	if strings.ContainsRune(in.Title+in.Component+in.FromVersion+in.ToVersion, 0) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_text", "文本不能包含空字符")
		return
	}
	record, err := m.Create(r.Context(), user.ID, user.Username, in)
	if err != nil {
		httpapi.Fail(slog.Default(), w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, record)
}

func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	status := query.Get("status")
	if status != "" && status != StatusOpen && status != StatusClosed {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_status", "变更状态必须为 open 或 closed")
		return
	}
	cursorMode := query.Has("cursor")
	var page int
	var after listCursor
	var ok bool
	if cursorMode {
		after, ok = decodeListCursor(query.Get("cursor"))
		if !ok {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.cursor_invalid", "变更列表游标无效")
			return
		}
	} else {
		page, ok = httpapi.PositiveInt(query.Get("page"), 1)
		if !ok {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.page_invalid", "页码必须是正整数")
			return
		}
	}
	pageSize, ok := httpapi.PositiveInt(query.Get("page_size"), 50)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.page_size_invalid", "每页条数必须是正整数")
		return
	}
	pageSize = min(pageSize, 200)
	var records []Record
	var total int
	var err error
	if cursorMode {
		records, total, err = m.list(r.Context(), status, 0, pageSize+1, &after)
	} else {
		records, total, err = m.List(r.Context(), status, page, pageSize)
	}
	if err != nil {
		httpapi.Fail(slog.Default(), w, r, err)
		return
	}
	response := map[string]any{"items": records, "total": total}
	if cursorMode {
		nextCursor := ""
		if len(records) > pageSize {
			last := records[pageSize-1]
			key := last.CreatedAt.UTC().Format(time.RFC3339Nano) + "/" + strconv.FormatInt(last.ID, 10)
			nextCursor = base64.RawURLEncoding.EncodeToString([]byte(key))
			response["items"] = records[:pageSize]
		}
		response["next_cursor"] = nextCursor
	}
	httpapi.WriteJSON(w, http.StatusOK, response)
}

func decodeListCursor(cursor string) (listCursor, bool) {
	if cursor == "" {
		return listCursor{}, true
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil {
		return listCursor{}, false
	}
	timestamp, rawID, ok := strings.Cut(string(key), "/")
	if !ok {
		return listCursor{}, false
	}
	createdAt, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return listCursor{}, false
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return listCursor{}, false
	}
	return listCursor{createdAt: createdAt, id: id}, true
}

func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_id", "变更编号无效")
		return
	}
	detail, err := m.Get(r.Context(), id, user.Username)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "change.not_found", "变更不存在")
	case err != nil:
		httpapi.Fail(slog.Default(), w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusOK, detail)
	}
}

func (m *Module) closeHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_id", "变更编号无效")
		return
	}
	var in Close
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	switch in.Outcome {
	case OutcomeSuccess, OutcomeFailed, OutcomePartial:
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_outcome", "结果必须为 success、failed 或 partial")
		return
	}
	if strings.ContainsRune(in.Note, 0) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_text", "文本不能包含空字符")
		return
	}
	record, err := m.CloseRecord(r.Context(), id, user.ID, user.Username, user.Can("admin"), in)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "change.not_found", "变更不存在")
	case errors.Is(err, errOwner):
		httpapi.WriteErrorCode(w, http.StatusForbidden, "change.close_forbidden", "只有创建者或管理员可以收尾")
	case errors.Is(err, ErrClosed):
		httpapi.WriteErrorCode(w, http.StatusConflict, "change.closed", "变更已关闭")
	case err != nil:
		httpapi.Fail(slog.Default(), w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusOK, record)
	}
}
