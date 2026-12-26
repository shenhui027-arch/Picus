package pages

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type PersonalTemplate struct {
	Key             string                `json:"key"`
	Name            string                `json:"name"`
	Description     string                `json:"description,omitempty"`
	Category        string                `json:"category,omitempty"`
	Scope           string                `json:"scope,omitempty"`
	Theme           string                `json:"theme,omitempty"`
	TemplateKey     string                `json:"template_key"`
	TemplateVersion int                   `json:"template_version"`
	Bindings        map[string]SlotSource `json:"bindings"`
	CreatedAt       time.Time             `json:"created_at"`
	UpdatedAt       *time.Time            `json:"updated_at,omitempty"`
	layout          *CustomTemplateLayout
}

func IsPersonalTemplate(key string) bool {
	id, ok := strings.CutPrefix(key, "personal:")
	_, valid := positiveID(id)
	return ok && valid
}

func (p PersonalTemplate) AssistantEligible() bool {
	if p.layout != nil {
		return customLayoutAssistantEligible(p.layout.Slots, p.Bindings)
	}
	p.migrateTemplate()
	t, ok := templateVersion(p.TemplateKey, p.TemplateVersion)
	return ok && t.AssistantEligible && !slices.ContainsFunc(t.Slots, func(s TemplateSlot) bool {
		binding, saved := p.Bindings[s.Key]
		return s.Required && saved && binding.Kind == "platform"
	})
}

func (p *PersonalTemplate) migrateTemplate() {
	if p.TemplateKey == "capacity-waterline" {
		// Version 1 of capacity-forecast already has a different layout.
		p.TemplateVersion = 2
	}
	p.TemplateKey = MigrateTemplateKey(p.TemplateKey)
}

// LoadTemplate resolves a library, custom, or personal template key in the caller's scope.
// Custom templates with layout_spec materialize their studio layout directly; legacy personal
// templates fall back cleanly to their base preset and locked slot bindings.
func LoadTemplate(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, ownerID int64, key string) (PageTemplate, bool, error) {
	id, isCustom, isPersonal := parseTemplateRef(key)
	if !isCustom && !isPersonal {
		t, ok := Template(key)
		return t, ok, nil
	}
	if isPersonal && ownerID <= 0 {
		return PageTemplate{}, false, nil
	}
	var name, category, theme string
	var p PersonalTemplate
	var rawSpec []byte
	var err error
	if ownerID <= 0 {
		err = db.QueryRow(ctx, `SELECT template_key, template_version, bindings, name, category, theme, layout_spec
			FROM page_templates WHERE id = $1 AND scope = 'platform'`, id).
			Scan(&p.TemplateKey, &p.TemplateVersion, &p.Bindings, &name, &category, &theme, &rawSpec)
	} else {
		err = db.QueryRow(ctx, `SELECT template_key, template_version, bindings, name, category, theme, layout_spec
			FROM page_templates WHERE (owner_id = $1 OR scope = 'platform') AND id = $2`, ownerID, id).
			Scan(&p.TemplateKey, &p.TemplateVersion, &p.Bindings, &name, &category, &theme, &rawSpec)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return PageTemplate{}, false, nil
	}
	if err != nil {
		return PageTemplate{}, false, err
	}
	var spec *CustomTemplateLayout
	if len(rawSpec) > 0 && string(rawSpec) != "null" {
		var parsed CustomTemplateLayout
		if err := json.Unmarshal(rawSpec, &parsed); err != nil {
			return PageTemplate{}, false, err
		}
		spec = &parsed
	}
	t, ok := customTemplateToPageTemplate(id, name, category, theme, p.TemplateKey, p.TemplateVersion, p.Bindings, spec)
	return t, ok, nil
}

// LayoutBindings retains only registered source types and selectors. References, tool arguments,
// text, and observation payloads belong to publications and never enter a personal template.
func LayoutBindings(t PageTemplate, bindings map[string]TemplateBinding, sources map[string]Source) map[string]SlotSource {
	out := map[string]SlotSource{}
	for _, slot := range t.Slots {
		if choice, ok := bindings[slot.Key]; ok {
			kind := sources[choice.Ref].Kind
			if slices.ContainsFunc(slot.Sources, func(src SlotSource) bool {
				return src.Pick == choice.Pick && (src.Kind == kind || src.Kind == "*")
			}) {
				out[slot.Key] = SlotSource{Kind: kind, Pick: choice.Pick}
			}
		}
	}
	return out
}

func (s *Service) listPersonalTemplates(w http.ResponseWriter, r *http.Request, u auth.User) {
	items, err := s.PersonalTemplates(r.Context(), u.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if r.URL.Query().Get("entrypoint") == "assistant" {
		items = slices.DeleteFunc(items, func(p PersonalTemplate) bool { return !p.AssistantEligible() })
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Service) PersonalTemplates(ctx context.Context, ownerID int64) ([]PersonalTemplate, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, description, category, scope, theme, template_key, template_version, bindings, created_at, updated_at, layout_spec
		FROM page_templates
		WHERE owner_id = $1 OR scope = 'platform'
		ORDER BY updated_at DESC, id DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PersonalTemplate{}
	for rows.Next() {
		var p PersonalTemplate
		var id int64
		var updatedAt time.Time
		if err := rows.Scan(&id, &p.Name, &p.Description, &p.Category, &p.Scope, &p.Theme, &p.TemplateKey, &p.TemplateVersion, &p.Bindings, &p.CreatedAt, &updatedAt, &p.layout); err != nil {
			return nil, err
		}
		p.Key = "personal:" + strconv.FormatInt(id, 10)
		p.UpdatedAt = &updatedAt
		p.migrateTemplate()
		items = append(items, p)
	}
	return items, rows.Err()
}

func (s *Service) savePersonalTemplate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	var req struct {
		Name    string `json:"name"`
		Version int    `json:"version,omitempty"`
	}
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 80 || req.Version < 0 || req.Version > 2147483647 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_personal_template", "请填写不超过 80 字的模板名称，并选择有效版本")
		return
	}
	out := PersonalTemplate{Name: req.Name}
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		ctx := r.Context()
		var doc, resolved, bindings []byte
		var allowed []string
		err := tx.QueryRow(ctx, `SELECT v.template_key, v.template_version, v.doc, v.resolved, v.layout_bindings,
			`+allowedSourceRefs("v.resolved::jsonb->'sources'")+`
			FROM pages p `+sourceJoins+` JOIN page_versions v ON v.page_id = p.id
			AND v.version = COALESCE(NULLIF($5::integer, 0), p.current_version)
			WHERE p.id = $4 AND p.deleted_at IS NULL AND v.min_role = ANY($1::text[]) AND `+pageScope,
			rolesOf(u), u.ID, u.Can("admin"), id, req.Version).
			Scan(&out.TemplateKey, &out.TemplateVersion, &doc, &resolved, &bindings, &allowed)
		if err != nil {
			return err
		}
		var snapshot Snapshot
		if err := json.Unmarshal(resolved, &snapshot); err != nil {
			return err
		}
		shown, _, partial := filterSnapshot(snapshot, allowed)
		if len(shown.Blocks) == 0 {
			return errNotFound
		}
		if partial {
			return errForbidden
		}
		t, ok := templateVersion(out.TemplateKey, out.TemplateVersion)
		if !ok {
			return Issue{At: "template_key", Code: "template_not_found", Hint: "此版本没有可复用的模板"}
		}
		if bindings == nil {
			var document Document
			if err := json.Unmarshal(doc, &document); err != nil {
				return err
			}
			out.Bindings = legacyLayoutBindings(t, document, snapshot)
		} else if err := json.Unmarshal(bindings, &out.Bindings); err != nil {
			return err
		}
		out.migrateTemplate()
		var tid int64
		err = tx.QueryRow(ctx, `INSERT INTO page_templates (owner_id, name, template_key, template_version, bindings)
			VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at`, u.ID, out.Name, out.TemplateKey, out.TemplateVersion, out.Bindings).
			Scan(&tid, &out.CreatedAt)
		if err != nil {
			return err
		}
		out.Key = "personal:" + strconv.FormatInt(tid, 10)
		return auth.AuditDetailIn(ctx, tx, u.Username, "pages.template.save", out.Key, map[string]any{"page_id": id})
	})
	var issue Issue
	switch {
	case errors.As(err, &issue):
		httpapi.WriteErrorCode(w, http.StatusUnprocessableEntity, "pages."+issue.Code, issue.Hint)
	case err != nil:
		s.writeError(w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusCreated, out)
	}
}

// Old snapshots lack binding metadata. Restore a choice only when the template and its
// contributing blocks identify one registered option unambiguously.
func legacyLayoutBindings(t PageTemplate, doc Document, snap Snapshot) map[string]SlotSource {
	out := map[string]SlotSource{}
	for _, slot := range t.Slots {
		var choices []SlotSource
		for _, layout := range t.Blocks {
			if !slices.Contains(layout.Slots, slot.Key) && !slices.Contains(layout.OptionalSlots, slot.Key) {
				continue
			}
			for _, b := range doc.Blocks {
				if b.Key != layout.Key {
					continue
				}
				refs := blockRefs(b)
				for _, src := range snap.Sources {
					if !slices.Contains(refs, src.Ref) {
						continue
					}
					for _, pick := range slot.Sources {
						choice := SlotSource{Kind: src.Kind, Pick: pick.Pick}
						if (pick.Kind == src.Kind || pick.Kind == "*") &&
							(b.Pick == "" || len(layout.Slots) > 1 || b.Pick == pick.Pick) && !slices.Contains(choices, choice) {
							choices = append(choices, choice)
						}
					}
				}
			}
		}
		if len(choices) == 1 {
			out[slot.Key] = choices[0]
		}
	}
	return out
}
