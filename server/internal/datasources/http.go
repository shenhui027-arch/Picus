package datasources

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

const (
	testTimeout       = 5 * time.Second
	maxURLLength      = 2048
	maxUsernameLength = 256
	maxSecretLength   = 4096
	maxGrafanaUID     = 256
)

// Source is a data source as the settings page shows it. It never carries the secret.
type Source struct {
	Kind             string                 `json:"kind"`
	Name             string                 `json:"name"`
	URL              string                 `json:"url"`
	PublicURL        string                 `json:"public_url"`
	AuthType         string                 `json:"auth_type"`
	Username         string                 `json:"username"`
	HasSecret        bool                   `json:"has_secret"`
	SecretUnreadable bool                   `json:"secret_unreadable"`
	GrafanaUID       string                 `json:"grafana_uid"`
	GrafanaName      string                 `json:"grafana_name"`
	GrafanaType      string                 `json:"grafana_type"`
	Engine           string                 `json:"engine,omitempty"`
	Environment      string                 `json:"environment,omitempty"`
	Indices          []string               `json:"indices,omitempty"`
	Fields           *config.LogFieldConfig `json:"fields,omitempty"`
	Origin           string                 `json:"origin"` // "default" (configuration file) or "saved"
	UpdatedAt        *time.Time             `json:"updated_at"`
	UpdatedBy        string                 `json:"updated_by"`
	Unbound          []unboundSource        `json:"unbound,omitempty"`
}

func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/datasources", "admin", s.list)
	r.Handle("GET /api/v1/datasources/grafana/catalog", "admin", s.grafanaCatalog)
	r.Handle("PUT /api/v1/datasources/{kind}", "admin", s.put)
	r.Handle("DELETE /api/v1/datasources/{kind}", "admin", s.deleteSaved)
	r.Handle("POST /api/v1/datasources/{kind}/test", "admin", s.test)
	r.Handle("POST /api/v1/datasources/{kind}/inspect", "admin", s.inspect)
	r.Handle("POST /api/v1/datasources/{kind}/infer-fields", "admin", s.inferFields)
}

func (src *Source) setLogConfig(extra config.LogSourceConfig) {
	fields := extra.EffectiveFields()
	// Omitting the mapping permits both ECS and OTel. Saving the displayed ECS
	// default as an explicit mapping would silently discard OTel-only records.
	fields.Environment = extra.Fields.Environment
	src.Engine = extra.Engine
	src.Environment = extra.Environment
	src.Indices = slices.Clone(extra.Indices)
	src.Fields = &fields
}

// view describes one source from its saved row, or from the configuration-file default when there is none.
func (s *Service) view(kind string, rows map[string]saved) Source {
	name, _ := nameOf(kind)
	if r, ok := rows[kind]; ok {
		at := r.UpdatedAt
		secretUnreadable := false
		if r.Secret != nil {
			_, err := s.box.Open("datasources/"+kind, r.Secret)
			secretUnreadable = err != nil
		}
		src := Source{Kind: kind, Name: name, URL: r.URL, PublicURL: r.PublicURL, AuthType: r.AuthType, Username: r.Username,
			HasSecret: r.Secret != nil, SecretUnreadable: secretUnreadable,
			GrafanaUID: r.GrafanaUID, GrafanaName: r.GrafanaName, GrafanaType: r.GrafanaType,
			Origin: "saved", UpdatedAt: &at, UpdatedBy: r.UpdatedBy}
		if isLogStoreKind(kind) {
			src.setLogConfig(parseLogSourceExtra(kind, r.Extra))
		}
		return src
	}
	def := s.cfg.Component(name)
	src := Source{Kind: kind, Name: name, URL: redactURL(def.URL), PublicURL: redactURL(def.PublicURL), AuthType: "none", Origin: "default"}
	if isLogStoreKind(kind) {
		src.setLogConfig(*cloneLogSource(def.LogSource, kind))
	}
	return src
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := s.rows(r.Context(), s.pool)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	items := make([]Source, 0, len(kinds))
	for _, k := range kinds {
		items = append(items, s.view(k.kind, rows))
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Service) grafanaCatalog(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := s.rows(r.Context(), s.pool)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	items, err := s.catalog(r.Context(), rows)
	switch {
	case errors.Is(err, errGrafanaNotConfigured):
		httpapi.WriteErrorCode(w, http.StatusConflict, "datasources.grafana_not_configured", errGrafanaNotConfigured.Error())
	case errors.Is(err, errGrafanaAuth):
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "datasources.grafana_auth", errGrafanaAuth.Error())
	case errors.Is(err, errGrafanaUnreachable):
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "datasources.grafana_unreachable", err.Error())
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}
}

// kindOf resolves {kind} or answers 404.
func kindOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	kind := r.PathValue("kind")
	if _, ok := nameOf(kind); !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "datasources.unknown_kind", "没有这种数据源")
		return "", false
	}
	return kind, true
}

// draftOf reads and checks the form body, and cleans the addresses: the address first, then the
// sign-in, so an error names the first thing to fix. Saving an empty address disables the source,
// unless needURL (a test has nothing to probe without one). A body without auth_type means no sign-in.
func draftOf(w http.ResponseWriter, r *http.Request, kind string, needURL bool) (Draft, bool) {
	var d Draft
	if !httpapi.ReadJSON(w, r, &d) {
		return d, false
	}
	d.GrafanaUID = strings.TrimSpace(d.GrafanaUID)
	if d.GrafanaUID != "" {
		switch kind {
		case "prometheus", "loki", "tempo":
		default:
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.grafana_kind", "只有 Prometheus、Loki、Tempo 能经 Grafana 访问")
			return d, false
		}
		if len(d.GrafanaUID) > maxGrafanaUID {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_grafana_uid", "Grafana 数据源 UID 太长")
			return d, false
		}
		return Draft{GrafanaUID: d.GrafanaUID, AuthType: "none"}, true
	}
	var ok bool
	if d.URL, ok = cleanURL(w, d.URL); !ok {
		return d, false
	}
	if needURL && d.URL == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.url_required", "请填写地址")
		return d, false
	}
	if d.URL == "" {
		return Draft{AuthType: "none"}, true
	}
	if kind != "grafana" {
		d.PublicURL = "" // only Grafana is opened by the browser
	} else if d.PublicURL, ok = cleanURL(w, d.PublicURL); !ok {
		return d, false
	}
	if len(d.Username) > maxUsernameLength || len(d.Secret) > maxSecretLength {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "用户名或密钥太长")
		return d, false
	}
	switch d.AuthType {
	case "", "none":
		d.AuthType = "none"
		d.Username, d.Secret = "", ""
	case "basic":
		if d.Username == "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.username_required", "基本认证需要用户名")
			return d, false
		}
	case "bearer":
		d.Username = ""
	case "api_key":
		if !isLogStoreKind(kind) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "认证方式必须是 none、basic 或 bearer")
			return d, false
		}
		d.Username = ""
	default:
		if isLogStoreKind(kind) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "认证方式必须是 none、basic、bearer 或 api_key")
		} else {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "认证方式必须是 none、basic 或 bearer")
		}
		return d, false
	}
	if isLogStoreKind(kind) {
		if !validateLogStoreDraft(w, kind, &d, !needURL) {
			return d, false
		}
	} else {
		d.Engine, d.Environment, d.Indices, d.Fields = "", "", nil, nil
	}
	return d, true
}

func validateLogStoreDraft(w http.ResponseWriter, kind string, d *Draft, requireIndices bool) bool {
	d.Engine = strings.TrimSpace(strings.ToLower(d.Engine))
	if d.Engine == "" {
		d.Engine = kind
	}
	if d.Engine != "elasticsearch" && d.Engine != "opensearch" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_engine", "日志引擎必须是 elasticsearch 或 opensearch")
		return false
	}
	d.Environment = strings.TrimSpace(d.Environment)
	if !config.ValidLogEnvironment(d.Environment) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_environment", "环境名称格式不正确")
		return false
	}
	cleaned := make([]string, 0, len(d.Indices))
	seen := make(map[string]bool, len(d.Indices))
	for _, raw := range d.Indices {
		idx := strings.TrimSpace(raw)
		if idx == "" {
			continue
		}
		if !config.ValidLogIndexPattern(idx) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_index", "索引模式不合法（禁止裸通配符 * 或 _all）")
			return false
		}
		if !seen[idx] {
			seen[idx] = true
			cleaned = append(cleaned, idx)
		}
	}
	if len(cleaned) > maxESIndices {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.too_many_indices", "允许的索引模式数量不能超过 32 个")
		return false
	}
	if requireIndices && len(cleaned) == 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.indices_required", "请至少配置一个允许查询的索引模式或数据流")
		return false
	}
	d.Indices = cleaned
	if d.Fields != nil {
		for _, ptr := range []*string{
			&d.Fields.Timestamp, &d.Fields.Service, &d.Fields.Level,
			&d.Fields.TraceID, &d.Fields.Message, &d.Fields.Host, &d.Fields.Environment,
		} {
			*ptr = strings.TrimSpace(*ptr)
			if *ptr != "" && !config.ValidLogFieldName(*ptr) {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_field", "字段映射名称不合法")
				return false
			}
		}
	}
	return true
}

// cleanURL accepts an empty address (not configured) or a plain http(s) address, and drops a trailing slash.
func cleanURL(w http.ResponseWriter, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	u, err := url.Parse(raw)
	if len(raw) > maxURLLength || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_url", "地址需要是 http:// 或 https:// 开头的完整地址，不能带用户名、参数或锚点")
		return "", false
	}
	return strings.TrimRight(raw, "/"), true
}

func (s *Service) put(w http.ResponseWriter, r *http.Request, actor auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	d, ok := draftOf(w, r, kind, false)
	if !ok {
		return
	}
	if s.writeUnbindPreview(w, r, kind, d.URL) {
		return
	}
	source, err := s.save(r.Context(), actor, kind, d, unbindConfirmation(r))
	s.respond(w, r, source, err)
}

func (s *Service) respond(w http.ResponseWriter, r *http.Request, source Source, err error) {
	switch {
	case errors.Is(err, errUnbindChanged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "datasources.unbind_changed", "Grafana 绑定已变化，请重新预估并确认")
	case errors.Is(err, errSecretRequired):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_required", "请填写密码或令牌")
	case errors.Is(err, errSecretUnreadable):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_unreadable", "已保存的密码或令牌无法解密，请重新填写")
	case errors.Is(err, errGrafanaUnknownSource):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.grafana_unknown_source", errGrafanaUnknownSource.Error())
	case errors.Is(err, errGrafanaNotConfigured):
		httpapi.WriteErrorCode(w, http.StatusConflict, "datasources.grafana_not_configured", errGrafanaNotConfigured.Error())
	case errors.Is(err, errGrafanaAuth):
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "datasources.grafana_auth", errGrafanaAuth.Error())
	case errors.Is(err, errGrafanaUnreachable):
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "datasources.grafana_unreachable", err.Error())
	case err != nil:
		httpapi.Fail(s.log, w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusOK, source)
	}
}

func (s *Service) deleteSaved(w http.ResponseWriter, r *http.Request, actor auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	name, _ := nameOf(kind)
	if s.writeUnbindPreview(w, r, kind, s.cfg.Component(name).URL) {
		return
	}
	source, err := s.reset(r.Context(), actor, kind, unbindConfirmation(r))
	s.respond(w, r, source, err)
}

func (s *Service) writeUnbindPreview(w http.ResponseWriter, r *http.Request, kind, address string) bool {
	if r.URL.Query().Get("dry_run") != "1" {
		return false
	}
	items, err := s.previewUnbind(r.Context(), kind, address)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
	} else {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	}
	return true
}

func unbindConfirmation(r *http.Request) *string {
	query := r.URL.Query()
	if !query.Has("confirm_unbind") {
		return nil
	}
	value := query.Get("confirm_unbind")
	return &value
}

// test probes the draft as it stands, without saving it. An empty secret falls back to the saved
// one, as saving would.
func (s *Service) test(w http.ResponseWriter, r *http.Request, _ auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	d, ok := draftOf(w, r, kind, true)
	if !ok {
		return
	}
	name, _ := nameOf(kind)
	component := s.cfg.Component(name)
	component.Name, component.URL = name, d.URL
	if d.GrafanaUID != "" {
		grafana := s.Source("Grafana")
		if grafana.URL == "" || grafana.AuthHeader == "" {
			httpapi.WriteErrorCode(w, http.StatusConflict, "datasources.grafana_not_configured", errGrafanaNotConfigured.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
		defer cancel()
		httpapi.WriteJSON(w, http.StatusOK, httpapi.Probe(ctx, s.probeClient, viaGrafana(component, grafana, d.GrafanaUID)))
		return
	}
	secret := []byte(d.Secret)
	if len(secret) == 0 && d.AuthType != "none" {
		rows, err := s.rows(r.Context(), s.pool)
		if err != nil {
			httpapi.Fail(s.log, w, r, err)
			return
		}
		row, exists := rows[kind]
		sealed, ok := keptSecret(row, exists, d)
		if !ok {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_required", "请填写密码或令牌")
			return
		}
		if secret, err = s.box.Open("datasources/"+kind, sealed); err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_unreadable", "已保存的密码或令牌无法解密，请重新填写")
			return
		}
	}
	component.AuthHeader = authHeader(d.AuthType, d.Username, secret)
	if kind == "grafana" && component.AuthHeader != "" {
		component.ProbePath = "/api/datasources"
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	if isLogStoreKind(kind) {
		cfg := config.LogSourceConfig{Engine: d.Engine, Environment: d.Environment, Indices: d.Indices}
		if d.Fields != nil {
			cfg.Fields = *d.Fields
		}
		httpapi.WriteJSON(w, http.StatusOK, probeLogStore(ctx, s.probeClient, component, cfg))
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, httpapi.Probe(ctx, s.probeClient, component))
}
