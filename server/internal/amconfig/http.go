package amconfig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"

	"picus/internal/alertmanager"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/httpapi"
)

const api = "/api/v1/alertmanager-config"

func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET "+api, "viewer", s.status)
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
	managed := true
	if mode == "bundled" {
		raw, err := os.ReadFile(s.configPath())
		if err == nil {
			if owned, err := s.managed(r.Context(), raw); err == nil {
				managed = owned
			} else {
				s.log.Warn("无法确认 Alertmanager 配置接管状态", "error", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("无法读取 Alertmanager 配置文件", "error", err)
		}
	}
	drift := map[string]any{"state": "not_configured"}
	if mode != "none" {
		state, message, diffs := s.drift(r.Context(), mode)
		drift = map[string]any{"state": state, "differences": diffs, "message": message}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"mode": mode, "managed": managed, "public_url_set": s.cfg.Server.PublicURL != "", "last_publish": s.lastPublish.Load(), "drift": drift,
	})
}

func (s *Service) drift(ctx context.Context, mode string) (state, message string, differences []string) {
	differences = []string{}
	running, err := s.runningConfig(ctx)
	if err != nil {
		message := "无法读取 Alertmanager 的运行配置"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			message = "读取 Alertmanager 运行配置超时"
		case errors.Is(err, alertmanager.ErrNotConfigured):
			message = "未设置 Alertmanager 数据源"
		}
		return "unreadable", message, differences
	}
	in, err := s.generateInput(ctx, mode, nil)
	if err != nil {
		var failure *catalog.PublishError
		if errors.As(err, &failure) && failure.Code == codePrefix+"public_url_missing" {
			return "generate_failed", "未设置 Picus 公开访问地址", differences
		}
		s.log.Warn("读取生成 Alertmanager 配置所需的数据失败", "error", err)
		return "generate_failed", "生成 Alertmanager 配置失败", differences
	}
	content, err := Generate(in)
	if err != nil {
		s.log.Warn("生成 Alertmanager 配置失败", "error", err)
		return "generate_failed", "生成 Alertmanager 配置失败", differences
	}
	equal, diffs, err := Equivalent(content, running)
	if err != nil {
		return "unreadable", "无法校验 Alertmanager 返回的运行配置", differences
	}
	if equal {
		return "in_sync", "", differences
	}
	return "drifted", "", diffs[:min(len(diffs), 20)]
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
