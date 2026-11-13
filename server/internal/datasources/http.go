package datasources

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const testTimeout = 5 * time.Second

// Source is a data source as the settings page shows it. It never carries the secret.
type Source struct {
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	URL       string     `json:"url"`
	PublicURL string     `json:"public_url"`
	AuthType  string     `json:"auth_type"`
	Username  string     `json:"username"`
	HasSecret bool       `json:"has_secret"`
	Origin    string     `json:"origin"` // "default" (environment) or "saved"
	UpdatedAt *time.Time `json:"updated_at"`
	UpdatedBy string     `json:"updated_by"`
}

func (s *Service) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/datasources", "admin", s.list)
	r.Handle("PUT /api/v1/datasources/{kind}", "admin", s.put)
	r.Handle("DELETE /api/v1/datasources/{kind}", "admin", s.deleteSaved)
	r.Handle("POST /api/v1/datasources/{kind}/test", "admin", s.test)
}

// view describes one source from its saved row, or from the environment default when there is none.
func (s *Service) view(kind string, rows map[string]saved) Source {
	name, _ := nameOf(kind)
	if r, ok := rows[kind]; ok {
		at := r.UpdatedAt
		return Source{Kind: kind, Name: name, URL: r.URL, PublicURL: r.PublicURL, AuthType: r.AuthType, Username: r.Username,
			HasSecret: r.Secret != nil, Origin: "saved", UpdatedAt: &at, UpdatedBy: r.UpdatedBy}
	}
	def := s.cfg.Component(name)
	return Source{Kind: kind, Name: name, URL: def.URL, PublicURL: def.PublicURL, AuthType: "none", Origin: "default"}
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := s.rows(r.Context())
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

// kindOf resolves {kind} or answers 404.
func kindOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	kind := r.PathValue("kind")
	if _, ok := nameOf(kind); !ok {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "datasources.unknown_kind", "没有这种数据源")
		return "", false
	}
	return kind, true
}

// draftOf reads and checks the form body, and cleans the addresses.
func draftOf(w http.ResponseWriter, r *http.Request, kind string) (Draft, bool) {
	var d Draft
	if !httpapi.ReadJSON(w, r, &d) {
		return d, false
	}
	var ok bool
	if d.URL, ok = cleanURL(w, d.URL); !ok {
		return d, false
	}
	if kind != "grafana" {
		d.PublicURL = "" // only Grafana is opened by the browser
	} else if d.PublicURL, ok = cleanURL(w, d.PublicURL); !ok {
		return d, false
	}
	switch d.AuthType {
	case "none":
		d.Username, d.Secret = "", ""
	case "basic":
		if d.Username == "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.username_required", "基本认证需要用户名")
			return d, false
		}
	case "bearer":
		d.Username = ""
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "认证方式必须是 none、basic 或 bearer")
		return d, false
	}
	return d, true
}

// cleanURL accepts an empty address (not configured) or a plain http(s) address, and drops a trailing slash.
func cleanURL(w http.ResponseWriter, raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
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
	d, ok := draftOf(w, r, kind)
	if !ok {
		return
	}
	err := s.save(r.Context(), actor, kind, d)
	if errors.Is(err, errSecretRequired) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_required", "请填写密码或令牌")
		return
	}
	s.respond(w, r, kind, err)
}

func (s *Service) deleteSaved(w http.ResponseWriter, r *http.Request, actor auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	s.respond(w, r, kind, s.reset(r.Context(), actor, kind))
}

// respond answers with the source's new state after a change, or the failure.
func (s *Service) respond(w http.ResponseWriter, r *http.Request, kind string, err error) {
	var rows map[string]saved
	if err == nil {
		rows, err = s.rows(r.Context())
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, s.view(kind, rows))
}

// test probes the draft as it stands, without saving it. An empty secret falls back to the saved
// one, as saving would.
func (s *Service) test(w http.ResponseWriter, r *http.Request, _ auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	d, ok := draftOf(w, r, kind)
	if !ok {
		return
	}
	name, _ := nameOf(kind)
	component := s.cfg.Component(name)
	component.Name, component.URL = name, d.URL
	secret := []byte(d.Secret)
	if len(secret) == 0 && d.AuthType != "none" {
		rows, err := s.rows(r.Context())
		if err != nil {
			httpapi.Fail(s.log, w, r, err)
			return
		}
		if row, ok := rows[kind]; ok && row.AuthType == d.AuthType && row.Secret != nil {
			if secret, err = s.box.Open("datasources/"+kind, row.Secret); err != nil {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_required", "已保存的密码或令牌无法解密，请重新填写")
				return
			}
		}
	}
	if len(secret) == 0 && d.AuthType != "none" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_required", "请填写密码或令牌")
		return
	}
	component.AuthHeader = authHeader(d.AuthType, d.Username, secret)
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	httpapi.WriteJSON(w, http.StatusOK, httpapi.Probe(ctx, s.probeClient, component))
}
