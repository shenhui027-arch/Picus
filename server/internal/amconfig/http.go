package amconfig

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/httpapi"
)

const api = "/api/v1/alertmanager-config"

func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET "+api, "viewer", s.status)
	r.HandlePublic("GET "+api+"/runtime", s.runtimeStatus)
	r.Handle("GET "+api+"/file", "admin", s.download)
	r.Handle("POST "+api+"/import/preview", "admin", s.previewImport)
	r.Handle("POST "+api+"/import", "admin", s.applyImport)
	r.Handle("GET "+api+"/imports", "viewer", s.listImports)
	r.Handle("POST "+api+"/imports/{id}/rollback", "admin", s.applyRollback)
	r.Handle("POST "+api+"/imports/{id}/resolve", "admin", s.applyResolve)
}

func (s *Service) answer(w http.ResponseWriter, value any, err error) {
	var failure *catalog.PublishError
	switch {
	case err == nil:
		httpapi.WriteJSON(w, http.StatusOK, value)
	case errors.As(err, &failure):
		if failure.Params != nil {
			httpapi.WriteErrorParams(w, failure.Status, failure.Code, failure.Message, failure.Params)
		} else {
			httpapi.WriteErrorCode(w, failure.Status, failure.Code, failure.Message)
		}
	case catalog.IsPublishFailure(err):
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "catalog.publish_failed", err.Error())
	default:
		s.log.Error("处理 Alertmanager 配置请求失败", "error", err)
		httpapi.WriteErrorCode(w, http.StatusInternalServerError, "internal", "处理 Alertmanager 配置请求失败")
	}
}

func (s *Service) status(w http.ResponseWriter, r *http.Request, _ auth.User) {
	mode := s.mode()
	drift, check := s.inspect(r.Context(), mode)
	managed := drift.managed == nil || *drift.managed
	var legacyDrift any = drift
	if mode == "none" {
		legacyDrift = map[string]string{"state": drift.State}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"mode": mode, "managed": managed, "public_url_set": s.cfg.Server.PublicURL != "", "last_publish": s.lastPublish.Load(),
		"drift": legacyDrift, "runtime": check, "startup": s.startup.Load(),
	})
}

func (s *Service) runtimeStatus(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Security.AlertWebhookToken == "" {
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, codePrefix+"runtime_token_missing", "未配置 Alertmanager 运行状态核对密钥")
		return
	}
	// Hashing first makes the comparison constant-time in the token's length too.
	got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	want := sha256.Sum256([]byte("Bearer " + s.cfg.Security.AlertWebhookToken))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, codePrefix+"runtime_token_invalid", "Alertmanager 运行状态核对密钥不正确")
		return
	}
	_, check := s.inspect(r.Context(), s.mode())
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"runtime": check, "startup": s.startup.Load()})
}

func (s *Service) download(w http.ResponseWriter, r *http.Request, user auth.User) {
	ctx := r.Context()
	mode := s.mode()
	in, err := s.generateInput(ctx, mode, nil)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	content, err := Generate(in)
	if err != nil {
		s.answer(w, nil, problem(http.StatusUnprocessableEntity, "am_config_invalid", err.Error()))
		return
	}
	if err := auth.AuditDetailIn(ctx, s.pool, user.Username, "alertmanager.config.download", "alertmanager.config", map[string]any{"mode": mode}); err != nil {
		s.answer(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="alertmanager.yml"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, content)
}

func readImport(w http.ResponseWriter, r *http.Request, in *importRequest) bool {
	// A byte of YAML can take six bytes when represented as a JSON escape.
	return readConfigRequest(w, r, in, 6*maxConfigSize+(64<<10), "请求体不是合法的导入请求")
}

func readConfigRequest(w http.ResponseWriter, r *http.Request, into any, maxBytes int64, invalid string) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, codePrefix+"invalid_input", "请求体必须是 JSON")
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil || decoder.Decode(new(any)) != io.EOF {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, codePrefix+"invalid_input", invalid)
		return false
	}
	return true
}

func (s *Service) previewImport(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var in importRequest
	if !readImport(w, r, &in) {
		return
	}
	result, digest, err := s.prepareImport(r.Context(), in, false)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	plan, err := s.planImport(result)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"digest": digest, "source": in.Source, "preview": result.Redacted(), "removes": plan.removes, "keeps": plan.keeps,
	})
}

func (s *Service) applyImport(w http.ResponseWriter, r *http.Request, user auth.User) {
	var in importRequest
	if !readImport(w, r, &in) {
		return
	}
	id, err := s.importConfig(r.Context(), in, user.Username)
	s.answer(w, map[string]any{"id": id}, err)
}

func (s *Service) listImports(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := s.store.imports(r.Context())
	s.answer(w, map[string]any{"items": items}, err)
}

func (s *Service) applyRollback(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.answer(w, nil, problem(http.StatusConflict, "not_latest", "只能回滚最近一次已应用且尚未回滚的导入"))
		return
	}
	rollbackID, err := s.rollbackImport(r.Context(), id, user.Username)
	s.answer(w, map[string]any{"id": rollbackID}, err)
}

func (s *Service) applyResolve(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.answer(w, nil, notPending())
		return
	}
	var in struct {
		Accept bool `json:"accept"`
	}
	if !readConfigRequest(w, r, &in, 1<<10, "请求体不是合法的撤回处理请求") {
		return
	}
	err = s.resolveImport(r.Context(), id, in.Accept, user.Username)
	s.answer(w, map[string]string{"status": "failed"}, err)
}
