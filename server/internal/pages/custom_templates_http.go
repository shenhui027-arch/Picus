package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const customTemplateColumns = `id, owner_id, name, description, category, scope, theme, template_key, template_version, bindings, layout_spec, created_at, updated_at`

func scanCustomTemplate(row pgx.Row, u auth.User) (CustomTemplate, error) {
	var ct CustomTemplate
	var rawSpec []byte
	err := row.Scan(
		&ct.ID, &ct.OwnerID, &ct.Name, &ct.Description, &ct.Category, &ct.Scope, &ct.Theme,
		&ct.TemplateKey, &ct.TemplateVersion, &ct.Bindings, &rawSpec, &ct.CreatedAt, &ct.UpdatedAt,
	)
	if err != nil {
		return ct, err
	}
	if len(rawSpec) > 0 && string(rawSpec) != "null" {
		var spec CustomTemplateLayout
		if err := json.Unmarshal(rawSpec, &spec); err != nil {
			return ct, err
		}
		ct.LayoutSpec = &spec
	}
	ct.finalize(u)
	return ct, nil
}

func (s *Service) listCustomTemplates(w http.ResponseWriter, r *http.Request, u auth.User) {
	q := r.URL.Query()
	scopeFilter := strings.TrimSpace(q.Get("scope"))
	if scopeFilter != "" && !ValidTemplateScope(scopeFilter) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板范围必须是 personal 或 platform")
		return
	}
	categoryFilter := strings.TrimSpace(q.Get("category"))
	if categoryFilter != "" && !ValidTemplateCategory(categoryFilter) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板分类无效")
		return
	}
	rows, err := s.pool.Query(r.Context(), `SELECT `+customTemplateColumns+` FROM page_templates
		WHERE ((scope = 'personal' AND owner_id = $1) OR scope = 'platform')
		  AND ($2 = '' OR scope = $2)
		  AND ($3 = '' OR category = $3)
		ORDER BY updated_at DESC, id DESC`, u.ID, scopeFilter, categoryFilter)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	defer rows.Close()
	items := []CustomTemplate{}
	for rows.Next() {
		ct, err := scanCustomTemplate(rows, u)
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if q.Get("entrypoint") == "assistant" && !ct.AssistantEligible {
			continue
		}
		items = append(items, ct)
	}
	if err := rows.Err(); err != nil {
		s.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Service) getCustomTemplate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	ct, err := scanCustomTemplate(s.pool.QueryRow(r.Context(), `SELECT `+customTemplateColumns+` FROM page_templates
		WHERE id = $1 AND ((scope = 'personal' AND owner_id = $2) OR scope = 'platform')`, id, u.ID), u)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, ct)
}

func resolveBaseTemplate(ctx context.Context, q pageQuerier, u auth.User, key string) (PageTemplate, map[string]SlotSource, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return PageTemplate{}, nil, false, nil
	}
	if id, isCustom, isPersonal := parseTemplateRef(key); isCustom || isPersonal {
		ct, err := scanCustomTemplate(q.QueryRow(ctx, `SELECT `+customTemplateColumns+` FROM page_templates
			WHERE id = $1 AND ((scope = 'personal' AND owner_id = $2) OR scope = 'platform')`, id, u.ID), u)
		if errors.Is(err, pgx.ErrNoRows) {
			return PageTemplate{}, nil, false, nil
		}
		if err != nil {
			return PageTemplate{}, nil, false, err
		}
		t, ok := customTemplateToPageTemplate(ct.ID, ct.Name, ct.Category, ct.Theme, ct.TemplateKey, ct.TemplateVersion, ct.Bindings, ct.LayoutSpec)
		if !ok {
			return PageTemplate{}, nil, false, nil
		}
		t.Key = ct.TemplateKey
		t.Version = ct.TemplateVersion
		return t, ct.Bindings, true, nil
	}
	t, ok := Template(key)
	return t, nil, ok, nil
}

func (s *Service) createCustomTemplate(w http.ResponseWriter, r *http.Request, u auth.User) {
	var req customTemplateInput
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	req.Scope = cmp.Or(strings.TrimSpace(req.Scope), "personal")
	req.Category = strings.TrimSpace(req.Category)
	req.Theme = strings.TrimSpace(req.Theme)
	req.BaseTemplateKey = strings.TrimSpace(req.BaseTemplateKey)

	if !validStudioString(req.Name, 80, false) || !validStudioString(req.Description, 400, true) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板名称（1-80字）或描述（不超过400字）格式无效")
		return
	}
	if !ValidTemplateScope(req.Scope) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板范围必须是 personal 或 platform")
		return
	}
	if req.Scope == "platform" && !u.Can("admin") {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "pages.forbidden", "仅管理员可创建平台共享模板")
		return
	}
	if req.Category != "" && !ValidTemplateCategory(req.Category) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板分类无效")
		return
	}
	if req.Theme != "" && !ValidTemplateTheme(req.Theme) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板主题无效")
		return
	}
	if req.BaseTemplateKey == "" && req.LayoutSpec == nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "请提供 layout_spec 或指定 base_template_key")
		return
	}

	var created CustomTemplate
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		ctx := r.Context()
		baseKey, baseVersion := GeneralAnalysisKey, 1
		bindings := map[string]SlotSource{}
		if req.BaseTemplateKey != "" {
			base, baseBindings, ok, err := resolveBaseTemplate(ctx, tx, u, req.BaseTemplateKey)
			if err != nil {
				return err
			}
			if !ok {
				return Issue{At: "base_template_key", Code: "template_not_found", Hint: "基础模板不存在或无权访问"}
			}
			baseKey, baseVersion = MigrateTemplateKey(base.Key), max(1, base.Version)
			if req.Category == "" {
				req.Category = cmp.Or(base.Category, TemplateCategoryAnalysis)
			}
			if req.Theme == "" {
				req.Theme = cmp.Or(base.Theme, "auto")
			}
			if req.LayoutSpec == nil {
				req.LayoutSpec = layoutFromPageTemplate(base)
			}
			if len(baseBindings) > 0 {
				bindings = baseBindings
			}
		}
		if req.Bindings != nil {
			validated, err := validateCustomBindings(req.Bindings)
			if err != nil {
				return err
			}
			bindings = validated
		}
		if err := normalizeAndValidateLayout(req.LayoutSpec); err != nil {
			return err
		}
		category := cmp.Or(req.Category, TemplateCategoryAnalysis)
		theme := cmp.Or(req.Theme, "auto")
		specJSON, err := json.Marshal(req.LayoutSpec)
		if err != nil {
			return err
		}
		created, err = scanCustomTemplate(tx.QueryRow(ctx, `INSERT INTO page_templates
			(owner_id, name, description, category, scope, theme, template_key, template_version, bindings, layout_spec, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now())
			RETURNING `+customTemplateColumns,
			u.ID, req.Name, req.Description, category, req.Scope, theme, baseKey, baseVersion, bindings, specJSON), u)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, u.Username, "pages.template.create", created.Key, map[string]any{
			"scope": created.Scope, "category": created.Category, "base_template_key": baseKey,
		})
	})
	var issue Issue
	switch {
	case errors.As(err, &issue):
		httpapi.WriteErrorCode(w, http.StatusUnprocessableEntity, "pages."+issue.Code, issue.Hint)
	case err != nil:
		s.writeError(w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusCreated, created)
	}
}

var (
	errTemplateVersionRequired = errors.New("template version required")
	errTemplateConflict        = errors.New("template version conflict")
)

func (s *Service) updateCustomTemplate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	var req struct {
		ExpectedUpdatedAt time.Time             `json:"expected_updated_at"`
		Name              *string               `json:"name,omitempty"`
		Description       *string               `json:"description,omitempty"`
		Category          *string               `json:"category,omitempty"`
		Scope             *string               `json:"scope,omitempty"`
		Theme             *string               `json:"theme,omitempty"`
		LayoutSpec        *CustomTemplateLayout `json:"layout_spec,omitempty"`
		Bindings          map[string]SlotSource `json:"bindings,omitempty"`
	}
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}

	var updated, latest CustomTemplate
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		ctx := r.Context()
		existing, err := scanCustomTemplate(tx.QueryRow(ctx, `SELECT `+customTemplateColumns+` FROM page_templates
			WHERE id = $1 FOR UPDATE`, id), u)
		if err != nil {
			return err
		}
		if existing.Scope == "platform" {
			if !u.Can("admin") {
				return errForbidden
			}
		} else if existing.OwnerID != u.ID {
			return errNotFound
		}
		if req.ExpectedUpdatedAt.IsZero() {
			return errTemplateVersionRequired
		}
		if !req.ExpectedUpdatedAt.Equal(existing.UpdatedAt) {
			latest = existing
			return errTemplateConflict
		}

		name := existing.Name
		if req.Name != nil {
			name = strings.TrimSpace(*req.Name)
			if !validStudioString(name, 80, false) {
				return Issue{At: "name", Code: "schema_invalid", Hint: "模板名称需为 1-80 字的安全文本"}
			}
		}
		description := existing.Description
		if req.Description != nil {
			description = strings.TrimSpace(*req.Description)
			if !validStudioString(description, 400, true) {
				return Issue{At: "description", Code: "schema_invalid", Hint: "模板描述需不超过 400 字的安全文本"}
			}
		}
		category := existing.Category
		if req.Category != nil {
			category = strings.TrimSpace(*req.Category)
			if !ValidTemplateCategory(category) {
				return Issue{At: "category", Code: "schema_invalid", Hint: "模板分类无效"}
			}
		}
		scope := existing.Scope
		if req.Scope != nil {
			scope = strings.TrimSpace(*req.Scope)
			if !ValidTemplateScope(scope) {
				return Issue{At: "scope", Code: "schema_invalid", Hint: "模板范围必须是 personal 或 platform"}
			}
			if scope == "platform" && !u.Can("admin") {
				return errForbidden
			}
		}
		theme := existing.Theme
		if req.Theme != nil {
			theme = strings.TrimSpace(*req.Theme)
			if !ValidTemplateTheme(theme) {
				return Issue{At: "theme", Code: "schema_invalid", Hint: "模板主题无效"}
			}
		}
		bindings := existing.Bindings
		if req.Bindings != nil {
			validated, err := validateCustomBindings(req.Bindings)
			if err != nil {
				return err
			}
			bindings = validated
		}
		spec := existing.LayoutSpec
		if req.LayoutSpec != nil {
			if err := normalizeAndValidateLayout(req.LayoutSpec); err != nil {
				return err
			}
			spec = req.LayoutSpec
		}
		var specParam any
		if spec != nil {
			raw, err := json.Marshal(spec)
			if err != nil {
				return err
			}
			specParam = raw
		}
		// updated_at is the edit token. It must advance even if the clock stalls or moves back.
		updated, err = scanCustomTemplate(tx.QueryRow(ctx, `UPDATE page_templates
			SET name = $2, description = $3, category = $4, scope = $5, theme = $6,
			    bindings = $7, layout_spec = $8, updated_at = greatest(clock_timestamp(), updated_at + interval '1 microsecond')
			WHERE id = $1
			RETURNING `+customTemplateColumns,
			id, name, description, category, scope, theme, bindings, specParam), u)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, u.Username, "pages.template.update", updated.Key, map[string]any{
			"scope": updated.Scope, "category": updated.Category, "base_updated_at": existing.UpdatedAt, "updated_at": updated.UpdatedAt,
		})
	})
	var issue Issue
	switch {
	case errors.Is(err, errTemplateVersionRequired):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.template_version_required", "请先读取模板，再携带原版本保存")
	case errors.Is(err, errTemplateConflict):
		httpapi.WriteErrorParams(w, http.StatusConflict, "pages.template_conflict", "模板已更新，请核对最新版本", map[string]any{"latest": latest})
	case errors.As(err, &issue):
		httpapi.WriteErrorCode(w, http.StatusUnprocessableEntity, "pages."+issue.Code, issue.Hint)
	case err != nil:
		s.writeError(w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusOK, updated)
	}
}

func (s *Service) deleteCustomTemplate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		ctx := r.Context()
		var ownerID int64
		var scope string
		err := tx.QueryRow(ctx, `SELECT owner_id, scope FROM page_templates WHERE id = $1 FOR UPDATE`, id).Scan(&ownerID, &scope)
		if err != nil {
			return err
		}
		if scope == "platform" {
			if !u.Can("admin") {
				return errForbidden
			}
		} else if ownerID != u.ID {
			return errNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM page_templates WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, u.Username, "pages.template.delete", "custom:"+strconv.FormatInt(id, 10), map[string]any{"scope": scope})
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) forkCustomTemplate(w http.ResponseWriter, r *http.Request, u auth.User) {
	rawID := strings.TrimSpace(r.PathValue("id"))
	if rawID == "" {
		s.writeError(w, r, errNotFound)
		return
	}
	var req struct {
		Name        string `json:"name,omitempty"`
		Description string `json:"description,omitempty"`
		Theme       string `json:"theme,omitempty"`
	}
	if r.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxCustomTemplateBytes))
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "无法读取请求内容")
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "请求 JSON 格式无效")
				return
			}
		}
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	req.Theme = strings.TrimSpace(req.Theme)
	if req.Name != "" && !validStudioString(req.Name, 80, false) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板名称格式无效")
		return
	}
	if req.Description != "" && !validStudioString(req.Description, 400, true) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板描述格式无效")
		return
	}
	if req.Theme != "" && !ValidTemplateTheme(req.Theme) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_template", "模板主题无效")
		return
	}

	var forked CustomTemplate
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		ctx := r.Context()
		lookupKey := rawID
		if _, numeric := positiveID(rawID); numeric {
			lookupKey = "custom:" + rawID
		}
		base, baseBindings, ok, err := resolveBaseTemplate(ctx, tx, u, lookupKey)
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound
		}
		name := req.Name
		if name == "" {
			name = forkTemplateName(cmp.Or(base.Title, base.Key))
		}
		description := req.Description
		if description == "" {
			description = strings.TrimSpace(base.Notes)
			if !validStudioString(description, 400, true) {
				description = ""
			}
		}
		theme := cmp.Or(req.Theme, base.Theme, "auto")
		category := cmp.Or(base.Category, TemplateCategoryAnalysis)
		spec := layoutFromPageTemplate(base)
		if err := normalizeAndValidateLayout(spec); err != nil {
			return err
		}
		specJSON, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		if baseBindings == nil {
			baseBindings = map[string]SlotSource{}
		}
		forked, err = scanCustomTemplate(tx.QueryRow(ctx, `INSERT INTO page_templates
			(owner_id, name, description, category, scope, theme, template_key, template_version, bindings, layout_spec, updated_at)
			VALUES ($1,$2,$3,$4,'personal',$5,$6,$7,$8,$9,now())
			RETURNING `+customTemplateColumns,
			u.ID, name, description, category, theme, MigrateTemplateKey(base.Key), max(1, base.Version), baseBindings, specJSON), u)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, u.Username, "pages.template.fork", forked.Key, map[string]any{"source": lookupKey})
	})
	var issue Issue
	switch {
	case errors.As(err, &issue):
		httpapi.WriteErrorCode(w, http.StatusUnprocessableEntity, "pages."+issue.Code, issue.Hint)
	case err != nil:
		s.writeError(w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusCreated, forked)
	}
}

func forkTemplateName(base string) string {
	const suffix = " (副本)"
	base = strings.TrimSpace(base)
	if base == "" {
		return "自定义模板"
	}
	maxBase := 80 - utf8.RuneCountInString(suffix)
	runes := []rune(base)
	if len(runes) > maxBase {
		base = strings.TrimSpace(string(runes[:maxBase]))
	}
	return base + suffix
}
