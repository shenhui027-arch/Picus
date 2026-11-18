package knowledge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	maxFileBytes    = 20 << 20
	maxRequestBytes = 200 << 20
	maxFiles        = 500
	listPageMax     = 100
	searchPageMax   = 50
	maxFieldRunes   = 100
	maxPathRunes    = 500
	maxPage         = 100000 // keeps the offset far from overflowing
)

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("POST /api/v1/knowledge/documents", "operator", m.importDocuments)
	r.Handle("GET /api/v1/knowledge/documents", "viewer", m.listDocuments)
	r.Handle("GET /api/v1/knowledge/documents/{id}", "viewer", m.getDocument)
	r.Handle("GET /api/v1/knowledge/documents/{id}/section", "viewer", m.getDocumentSection)
	r.Handle("PATCH /api/v1/knowledge/documents/{id}", "operator", m.updateDocumentAttrs)
	r.Handle("GET /api/v1/knowledge/facets", "viewer", m.facets)
	r.Handle("GET /api/v1/knowledge/documents/{id}/file", "viewer", m.downloadFile)
	r.Handle("DELETE /api/v1/knowledge/documents/{id}", "admin", m.deleteDocument)
	r.Handle("GET /api/v1/knowledge/search", "viewer", m.searchDocuments)
	r.Handle("GET /api/v1/knowledge/stats", "viewer", m.stats)
	r.Handle("GET /api/v1/knowledge/links/unresolved", "operator", m.unresolvedLinks)
	r.Handle("GET /api/v1/knowledge/index", "viewer", m.getIndex)
	r.Handle("POST /api/v1/knowledge/index/{action}", "admin", m.indexAction)
	m.registerRepos(r)
	m.graphRoutes(r)
	m.registerSymbols(r)
	m.registerPacks(r)
}

func (m *Module) importDocuments(w http.ResponseWriter, r *http.Request, user auth.User) {
	// A multipart form is something any site can make a browser post. The session cookie is
	// SameSite=Lax already; on top of that, refuse what the browser marks as cross-site. Origin
	// against Host is not compared because reverse proxies commonly rewrite Host.
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "knowledge.cross_site_refused", "请求来源与站点地址不一致，已拒绝；请在控制台页面里上传")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpapi.WriteErrorCode(w, http.StatusRequestEntityTooLarge, "knowledge.upload_too_large", "一次上传的内容超过 200 MiB，请分批导入")
			return
		}
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.not_multipart", "请用 multipart/form-data 上传文件")
		return
	}
	defer r.MultipartForm.RemoveAll()

	files := r.MultipartForm.File["files"]
	paths := r.MultipartForm.Value["paths"]
	switch {
	case len(files) == 0:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.no_files", "请选择要导入的文件")
		return
	case len(files) > maxFiles:
		httpapi.WriteErrorCode(w, http.StatusRequestEntityTooLarge, "knowledge.too_many_files", fmt.Sprintf("一次最多导入 %d 个文件，请分批导入", maxFiles))
		return
	case len(paths) > 0 && len(paths) != len(files):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.paths_mismatch", "paths 的个数要与 files 一致，或者不传 paths")
		return
	}
	owner, okOwner := formText(r.FormValue("owner"))
	source, okSource := formText(r.FormValue("source"))
	if !okOwner || !okSource {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_text", fmt.Sprintf("维护人和来源必须是不含控制字符的 UTF-8 文本，且各不超过 %d 个字", maxFieldRunes))
		return
	}
	defaults := importDefaults{owner: owner, source: source}
	if value := r.FormValue("type"); strings.TrimSpace(value) != "" {
		docType, err := parseDocType(value)
		if err != nil {
			code := "knowledge.invalid_type"
			var ue *userError
			if errors.As(err, &ue) && ue.code != "" {
				code = ue.code
			}
			httpapi.WriteErrorCode(w, http.StatusBadRequest, code, err.Error())
			return
		}
		defaults.docType = docType
	}

	// Wait for a slot as long as the client does: an import is a deliberate, rare action, and a
	// request refused for being third in line would only be sent again.
	ctx := r.Context()
	select {
	case m.importSlots <- struct{}{}:
		defer func() { <-m.importSlots }()
	case <-ctx.Done():
		return
	}

	response := struct {
		Items    []importResult `json:"items"`
		Imported int            `json:"imported"`
		Failed   int            `json:"failed"`
	}{Items: []importResult{}}
	for i, header := range files {
		if ctx.Err() != nil { // the client is gone: leave the remaining files
			return
		}
		name := header.Filename
		if len(paths) > 0 && strings.TrimSpace(paths[i]) != "" {
			name = paths[i]
		}
		filePath, problem, problemCode := documentPath(name)
		var result importResult
		if problem != "" {
			result = importResult{File: strings.ToValidUTF8(name, "�"), Error: problem, Code: problemCode}
		} else if header.Size > maxFileBytes {
			result = importResult{File: filePath, Error: "文件超过 20 MiB，请拆分后再导入", Code: "knowledge.file_too_large"}
		} else if data, err := readUpload(header); err != nil {
			m.log.Error("read upload", "path", filePath, "error", err)
			result = importResult{File: filePath, Error: "读取上传的文件失败，请重试", Code: "knowledge.read_failed"}
		} else if result, err = m.importFile(ctx, user, filePath, data, defaults); err != nil {
			return
		}
		if result.OK {
			response.Imported++
		} else {
			response.Failed++
		}
		response.Items = append(response.Items, result)
	}
	httpapi.WriteJSON(w, http.StatusOK, response)
}

func readUpload(header *multipart.FileHeader) ([]byte, error) {
	f, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// formText checks a form value: UTF-8, no control characters, at most maxFieldRunes.
func formText(value string) (string, bool) {
	value = strings.TrimSpace(value)
	return value, utf8.ValidString(value) && !hasControl(value) && utf8.RuneCountInString(value) <= maxFieldRunes
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// documentPath turns a client-given file name or relative path into the document key. Clients on
// Chinese Windows send names in GB18030 rather than UTF-8, so a name that is not UTF-8 is read
// as GB18030 once, the same way file contents are.
func documentPath(name string) (p, problem, code string) {
	name, ok := toUTF8(name)
	if !ok {
		return "", "文件名的编码无法识别，请改用 UTF-8 或只含英文、数字的文件名后再导入", "knowledge.name_encoding"
	}
	if hasControl(name) {
		return "", "文件名里有控制字符，请重命名后再导入", "knowledge.name_control_chars"
	}
	p = strings.TrimLeft(path.Clean("/"+strings.ReplaceAll(strings.TrimSpace(name), `\`, "/")), "/")
	if lower := strings.ToLower(p); strings.HasPrefix(lower, casePathPrefix) || strings.HasPrefix(lower, confirmedPathPrefix) || strings.HasPrefix(lower, repoPathPrefix) {
		return "", "cases/incident-、cases/investigation- 和 repos/ 开头的路径留给事件复盘、调查结论和代码仓库同步，请换一个路径后再导入", "knowledge.reserved_path"
	}
	if p == "" {
		return "", "文件名是空的，请给文件起个名字后再导入", "knowledge.name_empty"
	}
	if n := utf8.RuneCountInString(p); n > maxPathRunes {
		return "", fmt.Sprintf("文件路径有 %d 个字，超过 %d 个字的上限，请缩短后再导入", n, maxPathRunes), "knowledge.path_too_long"
	}
	return p, "", ""
}

func (m *Module) listDocuments(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	docType, ok := typeFilter(w, query.Get("type"))
	if !ok {
		return
	}
	repoID, ok := documentRepoFilter(w, query)
	if !ok {
		return
	}
	attrs, ok := attrFilters(w, query)
	if !ok {
		return
	}
	page, pageSize, ok := paging(w, query, 20, listPageMax)
	if !ok {
		return
	}
	docs, total, err := m.store.list(r.Context(), docType, strings.TrimSpace(query.Get("q")), repoID, attrs, pageSize, (page-1)*pageSize)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	for i := range docs {
		docs[i] = m.present(docs[i])
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": docs, "total": total})
}

func (m *Module) getDocument(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	m.writeDocument(w, r, id)
}

func (m *Module) getDocumentSection(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	ordinal, err := strconv.Atoi(q.Get("ordinal"))
	if err != nil || ordinal < 0 || ordinal > 1<<31-1 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_ordinal", "ordinal 应为命中片段的编号")
		return
	}
	maxBytes, err := strconv.Atoi(q.Get("max_bytes"))
	if err != nil || maxBytes < 8 || maxBytes > 65536 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_max_bytes", "max_bytes 必须在 8 到 65536 之间")
		return
	}
	var from *int
	offset := 0
	for _, name := range []string{"from", "offset"} {
		if !q.Has(name) {
			continue
		}
		value, err := strconv.Atoi(q.Get(name))
		if err != nil || value < 0 || name == "from" && value > 1<<31-1 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_from", "from 和 offset 应为上一次结果里的 next_from 和 next_offset")
			return
		}
		if name == "from" {
			from = &value
		} else {
			offset = value
		}
	}
	out, err := m.store.readSection(r.Context(), id, ordinal, from, offset, q.Get("version"), maxBytes)
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
	case errors.Is(err, errDocumentChanged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.document_changed", "文档在检索之后更新过")
	case errors.Is(err, errChunkNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.chunk_not_found", "文档中没有这个片段")
	case errors.Is(err, errInvalidFrom):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_from", "from 和 offset 应为本节内片段及其字符起始位置")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		out.Document = m.present(out.Document)
		httpapi.WriteJSON(w, http.StatusOK, out)
	}
}

// writeDocument answers with the document detail: the document, its body, its sections, its
// links and the documents linking to it.
func (m *Module) writeDocument(w http.ResponseWriter, r *http.Request, id int64) {
	doc, body, sections, err := m.store.document(r.Context(), id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	links, backlinks, err := m.store.links(r.Context(), id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		Document
		Body      string         `json:"body"`
		Sections  []Section      `json:"sections"`
		Links     []DocumentLink `json:"links"`
		Backlinks []Backlink     `json:"backlinks"`
	}{m.present(doc), body, sections, links, backlinks})
}

func (m *Module) unresolvedLinks(w http.ResponseWriter, r *http.Request, _ auth.User) {
	page, pageSize, ok := paging(w, r.URL.Query(), 50, 200)
	if !ok {
		return
	}
	items, total, err := m.store.unresolvedLinks(r.Context(), pageSize, (page-1)*pageSize)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

var contentTypes = map[string]string{
	"markdown": "text/markdown; charset=utf-8",
	"text":     "text/plain; charset=utf-8",
	"docx":     "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"pdf":      "application/pdf",
}

func (m *Module) downloadFile(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	data, filePath, format, err := m.store.original(r.Context(), id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.Header().Set("Content-Type", contentTypes[format])
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+encodeRFC5987(path.Base(filePath)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// encodeRFC5987 percent-encodes everything outside RFC 5987's attr-char set.
func encodeRFC5987(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$&+-.^_`|~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (m *Module) deleteDocument(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	err := m.store.remove(r.Context(), id, user.Username)
	if errors.Is(err, errRepoDocument) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.repo_document", "这是代码仓库同步来的文件，请在仓库来源里管理")
		return
	}
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// optionalText is a request field that may be left out, set to null or set to a string.
type optionalText struct {
	set   bool
	value *string
}

func (o *optionalText) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	o.value = &s
	return nil
}

// updateDocumentAttrs changes the attributes named in the body. None of them is part of what is
// cut or embedded, so the chunks and vectors stay as they are.
func (m *Module) updateDocumentAttrs(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	var body struct {
		Type        optionalText `json:"type"`
		Owner       optionalText `json:"owner"`
		Service     optionalText `json:"service"`
		Environment optionalText `json:"environment"`
		VerifiedAt  optionalText `json:"verified_at"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	var p attrsPatch
	if body.Type.set {
		if v := body.Type.value; v == nil || *v == "code" || !isDocType(*v) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_type", "文档类型只能是 sop、runbook、case、manual 之一")
			return
		}
		p.docType, p.fields = body.Type.value, append(p.fields, "type")
	}
	for _, f := range []struct {
		name string
		in   optionalText
		out  **string
	}{{"owner", body.Owner, &p.owner}, {"service", body.Service, &p.service}, {"environment", body.Environment, &p.environment}} {
		if !f.in.set {
			continue
		}
		value := "" // null clears the attribute, as an empty string does
		if f.in.value != nil {
			text, ok := attrText(*f.in.value)
			if utf8.RuneCountInString(text) > maxFieldRunes {
				httpapi.WriteErrorParams(w, http.StatusBadRequest, "knowledge.attr_too_long",
					fmt.Sprintf("%s 最多 %d 个字", f.name, maxFieldRunes), map[string]any{"field": f.name})
				return
			}
			if !ok {
				httpapi.WriteErrorParams(w, http.StatusBadRequest, "knowledge.attr_invalid_text", f.name+" 不能含控制字符", map[string]any{"field": f.name})
				return
			}
			value = text
		}
		*f.out, p.fields = &value, append(p.fields, f.name)
	}
	if body.VerifiedAt.set {
		p.verifiedSet, p.fields = true, append(p.fields, "verified_at")
		if v := body.VerifiedAt.value; v != nil {
			formatted, ok := m.attrVerified(*v)
			if !ok {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_verified", "核实日期必须是不晚于今天的日期，格式 YYYY-MM-DD")
				return
			}
			p.verifiedAt = &formatted
		}
	}
	err := m.store.updateAttrs(r.Context(), id, p, user.Username)
	if errors.Is(err, errAttrsNotEditable) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.attrs_not_editable", "代码仓库同步的文件和事件复盘生成的案例不能在这里修改属性")
		return
	}
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.writeDocument(w, r, id)
}

func (m *Module) facets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	facets, err := m.store.facets(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, facets)
}

// attrFilters reads the attribute filters shared by the document list and search. Values match
// exactly, as stored.
func attrFilters(w http.ResponseWriter, query url.Values) (attrFilter, bool) {
	f := attrFilter{service: query.Get("service"), environment: query.Get("environment"), owner: query.Get("owner")}
	if value := query.Get("verified_after"); value != "" {
		day, err := time.Parse(time.DateOnly, value)
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_verified", "verified_after 必须是 YYYY-MM-DD 格式的日期")
			return attrFilter{}, false
		}
		f.verifiedAfter = day.Format(time.DateOnly)
	}
	return f, true
}

func (m *Module) searchDocuments(w http.ResponseWriter, r *http.Request, _ auth.User) {
	started := time.Now()
	query := r.URL.Query()
	if utf8.RuneCountInString(query.Get("q")) > 1000 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.query_too_long", "查询太长，最多 1000 字")
		return
	}
	q, ok := parseQuery(query.Get("q"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.query_required", "请输入关键词")
		return
	}
	docType, ok := typeFilter(w, query.Get("type"))
	if !ok {
		return
	}
	repoID, ok := documentRepoFilter(w, query)
	if !ok {
		return
	}
	scope, ok := searchSource(w, query, repoID)
	if !ok {
		return
	}
	if scope.attrs, ok = attrFilters(w, query); !ok {
		return
	}
	semantic, waitMS := true, 2000
	if value := query.Get("semantic"); value != "" {
		var err error
		semantic, err = strconv.ParseBool(value)
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_semantic", "semantic 必须是布尔值")
			return
		}
	}
	if value := query.Get("wait_ms"); value != "" {
		var err error
		waitMS, err = strconv.Atoi(value)
		if err != nil || waitMS < 500 || waitMS > 5000 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_wait_ms", "wait_ms 必须是 500 到 5000 之间的整数")
			return
		}
	}
	withNeighbors := false
	if value := query.Get("neighbors"); value != "" {
		var err error
		withNeighbors, err = strconv.ParseBool(value)
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_neighbors", "neighbors 必须是布尔值")
			return
		}
	}
	page, pageSize, ok := paging(w, query, 10, searchPageMax)
	if !ok {
		return
	}
	result, info, err := m.hybridSearch(r.Context(), query.Get("q"), q, docType, scope, semantic, waitMS, pageSize, (page-1)*pageSize)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	// A case can outlive the review or feedback that created it.
	var documentIDs, reportIDs, feedbackIDs []int64
	var rejected []bool
	invalidCases := map[int64]bool{}
	for _, item := range result.Items {
		doc := item.Document
		if doc.Type != "case" || doc.IncidentID == nil || doc.ReportID == 0 ||
			(doc.Source != SourceConfirmed && doc.Source != SourceRejected) {
			continue
		}
		var feedbackID int64
		if rest, ok := strings.CutPrefix(doc.Path, feedbackPathPrefix); ok {
			_, suffix, _ := strings.Cut(rest, "-")
			id, err := strconv.ParseInt(strings.TrimSuffix(suffix, ".md"), 10, 64)
			if err != nil {
				continue
			}
			feedbackID = id
		}
		documentIDs = append(documentIDs, doc.ID)
		reportIDs = append(reportIDs, doc.ReportID)
		feedbackIDs = append(feedbackIDs, feedbackID)
		rejected = append(rejected, doc.Source == SourceRejected)
	}
	if len(documentIDs) > 0 {
		// Only a source that is still there and no longer backs the case rules it out: a report that is
		// gone takes its cases with it when it is purged.
		rows, err := m.store.pool.Query(r.Context(), `
			SELECT hit.document_id, CASE
				WHEN hit.feedback_id <> 0 THEN rep.root_cause || rep.no_fault
				WHEN hit.rejected THEN rep.review_note
			END AS required_text, COALESCE(CASE
				WHEN hit.feedback_id <> 0 THEN NOT f.useful AND f.correction <> '' AND u.role IN ('operator', 'admin')
				WHEN hit.rejected THEN rep.status = 'rejected'
				ELSE rep.id = (SELECT id FROM investigation_reports
					WHERE incident_id = rep.incident_id AND status = 'confirmed'
					ORDER BY reviewed_at DESC, id DESC LIMIT 1)
			END, false) AS backed
			FROM unnest($1::bigint[], $2::bigint[], $3::bigint[], $4::boolean[])
				AS hit(document_id, report_id, feedback_id, rejected)
			JOIN investigation_reports rep ON rep.id = hit.report_id
			LEFT JOIN ai_feedback f ON f.id = hit.feedback_id AND f.report_id = rep.id
			LEFT JOIN users u ON u.id = f.user_id`, documentIDs, reportIDs, feedbackIDs, rejected)
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var requiredText *string
			var backed bool
			if err := rows.Scan(&id, &requiredText, &backed); err != nil {
				httpapi.Fail(m.log, w, r, err)
				return
			}
			if !backed || requiredText != nil && strings.TrimSpace(*requiredText) == "" {
				invalidCases[id] = true
			}
		}
		if err := rows.Err(); err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		result.Items = slices.DeleteFunc(result.Items, func(item SearchHit) bool {
			return invalidCases[item.Document.ID]
		})
	}
	if err := m.withSections(r.Context(), result.Items); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	// A nil pointer leaves the key out, so a search without neighbors answers exactly as before.
	var neighbors *[]Neighbor
	if withNeighbors && page == 1 {
		found, err := m.searchNeighbors(r, result.Items, docType, scope)
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		neighbors = &found
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		SearchResult
		TookMS    int64        `json:"took_ms"`
		Semantic  semanticInfo `json:"semantic"`
		Neighbors *[]Neighbor  `json:"neighbors,omitempty"`
	}{result, time.Since(started).Milliseconds(), info, neighbors})
}

// searchNeighbors finds the one-link neighbours of the page's first hits (the fused order's head,
// on the first page) that are not on the page already. They are not scored and add nothing to
// the results themselves.
func (m *Module) searchNeighbors(r *http.Request, items []SearchHit, docType string, scope sourceScope) ([]Neighbor, error) {
	if len(items) == 0 {
		return []Neighbor{}, nil
	}
	onPage := make([]int64, len(items))
	for i, item := range items {
		onPage[i] = item.Document.ID
	}
	found, err := m.store.neighbors(r.Context(), onPage[:min(neighbourSeeds, len(onPage))], onPage, docType, scope)
	if err != nil {
		return nil, err
	}
	for i := range found {
		found[i].Document = m.present(found[i].Document)
	}
	return found, nil
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	st, err := m.store.stats(r.Context(), m.weekStart(), m.now().Add(-reviewAfter))
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	byType := typeCounts()
	for docType, n := range st.byType {
		byType[docType] = n
	}
	var lastImported *time.Time
	if st.lastImportedAt != nil {
		t := st.lastImportedAt.In(m.loc).Truncate(time.Second)
		lastImported = &t
	}
	status, err := m.cachedStatus(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	semantic := semanticStatus(status)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"documents":        st.documents,
		"by_type":          byType,
		"added_this_week":  st.addedSince,
		"chunks":           st.chunks,
		"needs_review":     st.needsReview,
		"last_imported_at": lastImported,
		"unresolved_links": st.unresolvedLinks,
		"semantic":         map[string]any{"state": semantic.State, "reason": semantic.Reason},
	})
}

func documentID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
		return 0, false
	}
	return id, true
}

func typeFilter(w http.ResponseWriter, value string) (string, bool) {
	if value == "" || isDocType(value) {
		return value, true
	}
	httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_type_filter", "类型筛选只能是 sop、runbook、case、manual、code 之一")
	return "", false
}

func documentRepoFilter(w http.ResponseWriter, query url.Values) (int64, bool) {
	if !query.Has("repo") {
		return 0, true
	}
	id, err := strconv.ParseInt(query.Get("repo"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_repo_filter", "仓库来源筛选必须是正整数")
		return 0, false
	}
	return id, true
}

func searchSource(w http.ResponseWriter, query url.Values, repoID int64) (sourceScope, bool) {
	if query.Has("repo") {
		return sourceScope{kind: "repo", repoID: repoID}, true
	}
	value := query.Get("source")
	if value == "" || value == "imported" || value == "case" {
		return sourceScope{kind: value}, true
	}
	if strings.HasPrefix(value, "repo:") {
		id, err := strconv.ParseInt(strings.TrimPrefix(value, "repo:"), 10, 64)
		if err == nil && id > 0 {
			return sourceScope{kind: "repo", repoID: id}, true
		}
	}
	httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_source", "来源必须是 imported、case 或 repo:仓库编号")
	return sourceScope{}, false
}

// paging reads page (from 1) and page_size, capping the size at limit.
func paging(w http.ResponseWriter, query url.Values, defaultSize, limit int) (page, size int, ok bool) {
	page, size = 1, defaultSize
	var err error
	if v := query.Get("page"); v != "" {
		if page, err = strconv.Atoi(v); err != nil || page < 1 || page > maxPage {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_page", "page 必须是从 1 开始的整数")
			return 0, 0, false
		}
	}
	if v := query.Get("page_size"); v != "" {
		if size, err = strconv.Atoi(v); err != nil || size < 1 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_page_size", "page_size 必须是正整数")
			return 0, 0, false
		}
	}
	return page, min(size, limit), true
}
