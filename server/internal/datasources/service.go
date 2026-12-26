// Package datasources lets administrators say where Prometheus, Loki, Tempo, Alertmanager and
// Grafana are and how to authenticate to them. Modules ask Reader instead of reading the
// configuration file, so a change takes effect without a restart.
package datasources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/secrets"
)

// Reader is how every module learns where a data source is and how to authenticate to it.
// The answer follows what an administrator last saved; no restart is needed.
type Reader interface {
	Source(name string) config.Component // name is the display name, such as "Prometheus"
}

// kinds fixes the supported sources and their order.
var kinds = []struct{ kind, name string }{
	{"prometheus", "Prometheus"},
	{"loki", "Loki"},
	{"tempo", "Tempo"},
	{"alertmanager", "Alertmanager"},
	{"grafana", "Grafana"},
	{"elasticsearch", "Elasticsearch"},
	{"opensearch", "OpenSearch"},
}

func nameOf(kind string) (string, bool) {
	for _, k := range kinds {
		if k.kind == kind {
			return k.name, true
		}
	}
	return "", false
}

// saved is a row of the datasources table.
type saved struct {
	URL, PublicURL, AuthType, Username   string
	Secret                               []byte // sealed
	GrafanaUID, GrafanaName, GrafanaType string
	GrafanaOrgID                         int64
	Extra                                json.RawMessage
	UpdatedAt                            time.Time
	UpdatedBy                            string
}

type Service struct {
	pool        *pgxpool.Pool
	box         *secrets.Box
	cfg         config.Config
	log         *slog.Logger
	probeClient *http.Client

	reloadMu sync.Mutex
	current  atomic.Pointer[[]config.Component] // configuration-file defaults overridden by saved rows
	onChange []func()

	exploreMu sync.Mutex
	explore   prometheusExploreCache
}

func New(pool *pgxpool.Pool, box *secrets.Box, cfg config.Config, log *slog.Logger) *Service {
	s := &Service{pool: pool, box: box, cfg: cfg, log: log, probeClient: httpapi.NewSafeClient(15 * time.Second)}
	list := s.build(nil)
	s.current.Store(&list)
	return s
}

// Load reads the saved settings; call it once at startup.
func (s *Service) Load(ctx context.Context) error { return s.reload(ctx) }

// OnChange registers a callback for Prometheus or Grafana changes. Call it at startup.
func (s *Service) OnChange(f func()) { s.onChange = append(s.onChange, f) }

// Source returns the current setting of the named source; it reads memory only.
func (s *Service) Source(name string) config.Component {
	return sourceNamed(*s.current.Load(), name)
}

func sourceNamed(components []config.Component, name string) config.Component {
	for _, c := range components {
		if c.Name == name {
			return c
		}
	}
	return config.Component{}
}

// Components lists the five sources in a fixed order. The slice is a copy.
func (s *Service) Components() []config.Component { return slices.Clone(*s.current.Load()) }

func (s *Service) rows(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (map[string]saved, error) {
	rows, err := q.Query(ctx, `SELECT kind, url, public_url, auth_type, username, secret,
		grafana_uid, grafana_name, grafana_type, grafana_org_id, extra, updated_at, updated_by FROM datasources`)
	if err != nil {
		return nil, fmt.Errorf("list datasources: %w", err)
	}
	defer rows.Close()
	out := map[string]saved{}
	for rows.Next() {
		var kind string
		var r saved
		if err := rows.Scan(&kind, &r.URL, &r.PublicURL, &r.AuthType, &r.Username, &r.Secret,
			&r.GrafanaUID, &r.GrafanaName, &r.GrafanaType, &r.GrafanaOrgID, &r.Extra, &r.UpdatedAt, &r.UpdatedBy); err != nil {
			return nil, err
		}
		out[kind] = r
	}
	return out, rows.Err()
}

func (s *Service) reload(ctx context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	var list []config.Component
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, mutationLockSQL); err != nil {
			return fmt.Errorf("lock datasources: %w", err)
		}
		rows, err := s.rows(ctx, tx)
		if err != nil {
			return err
		}
		list = s.build(rows)
		return s.restoreDiscovery(ctx, tx, list)
	}); err != nil {
		return err
	}
	s.current.Store(&list)
	return nil
}

func (s *Service) restoreDiscovery(ctx context.Context, tx pgx.Tx, list []config.Component) error {
	rows, err := tx.Query(ctx, `SELECT kind, endpoint_hash FROM datasource_discovery`)
	if err != nil {
		return fmt.Errorf("list discovered datasources: %w", err)
	}
	defer rows.Close()

	var stale []string
	for rows.Next() {
		var kind string
		var storedHash []byte
		if err := rows.Scan(&kind, &storedHash); err != nil {
			return fmt.Errorf("read discovered datasource: %w", err)
		}
		name, known := nameOf(kind)
		i := slices.IndexFunc(list, func(c config.Component) bool { return c.Name == name })
		if known && i >= 0 {
			hash := endpointHash(list[i])
			if hash != nil && bytes.Equal(hash, storedHash) {
				list[i].Discovered = true
				continue
			}
		}
		stale = append(stale, kind)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list discovered datasources: %w", err)
	}
	if len(stale) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM datasource_discovery WHERE kind = ANY($1)`, stale); err != nil {
			return fmt.Errorf("remove stale datasource discovery: %w", err)
		}
	}
	return nil
}

func endpointHash(c config.Component) []byte {
	if !c.AutoDiscover || c.URL == "" {
		return nil
	}
	u, err := url.Parse(c.URL)
	if err != nil {
		return nil
	}
	u.User = nil
	u.RawQuery, u.ForceQuery = "", false
	u.Fragment, u.RawFragment = "", ""
	hash := sha256.Sum256([]byte(u.String()))
	return hash[:]
}

// ConfirmDiscovery records the first successful probe of a still-current implicit source.
func (s *Service) ConfirmDiscovery(ctx context.Context, c config.Component) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	list := s.Components()
	i := slices.IndexFunc(list, func(item config.Component) bool { return item.Name == c.Name })
	if i < 0 {
		return nil
	}
	current := list[i]
	if current.URL != c.URL || current.Revision != c.Revision || current.Discovered {
		return nil
	}
	hash := endpointHash(current)
	if hash == nil {
		return nil
	}
	if s.pool != nil {
		kind := kinds[i].kind
		var overridden bool
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, mutationLockSQL); err != nil {
				return fmt.Errorf("lock datasources: %w", err)
			}
			// Another replica may have saved an override while this probe was in flight.
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM datasources WHERE kind = $1)`, kind).Scan(&overridden); err != nil || overridden {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO datasource_discovery (kind, endpoint_hash)
				VALUES ($1, $2)
				ON CONFLICT (kind) DO UPDATE SET
					endpoint_hash = EXCLUDED.endpoint_hash, first_seen_at = EXCLUDED.first_seen_at
				WHERE datasource_discovery.endpoint_hash <> EXCLUDED.endpoint_hash`, kind, hash)
			return err
		})
		if err != nil || overridden {
			return err
		}
	}
	list[i].Discovered = true
	s.current.Store(&list)
	return nil
}

// build lays saved rows over the configuration-file defaults.
func (s *Service) build(rows map[string]saved) []config.Component {
	list := make([]config.Component, 0, len(kinds))
	var grafana config.Component
	for _, k := range kinds {
		c := s.cfg.Component(k.name)
		c.Name = k.name
		if isLogStoreKind(k.kind) {
			if c.Role == "" {
				c.Role = "日志"
			}
			if c.ProbePath == "" {
				c.ProbePath = "/"
			}
			c.LogSource = cloneLogSource(c.LogSource, k.kind)
		}
		if r, ok := rows[k.kind]; ok {
			c.URL, c.PublicURL = r.URL, r.PublicURL
			c.AutoDiscover = false
			c.Disabled = r.URL == "" && r.GrafanaUID == ""
			var secret []byte
			if r.Secret != nil {
				var err error
				// A key that cannot open it leaves the source without credentials; the status list then shows it failing.
				if secret, err = s.box.Open("datasources/"+k.kind, r.Secret); err != nil {
					s.log.Error("cannot open data source credentials; save them again", "kind", k.kind)
				}
			}
			c.AuthHeader = authHeader(r.AuthType, r.Username, secret)
			if isLogStoreKind(k.kind) {
				extra := parseLogSourceExtra(k.kind, r.Extra)
				c.LogSource = &extra
			}
		}
		if u, err := url.Parse(c.URL); err == nil {
			c.Label = u.Host
		}
		if k.kind == "grafana" {
			if c.AuthHeader != "" {
				c.ProbePath = "/api/datasources"
			}
			grafana = c
		}
		list = append(list, c)
	}
	_, grafanaSaved := rows["grafana"]
	for i, k := range kinds {
		switch k.kind {
		case "prometheus", "loki", "tempo":
		default:
			continue
		}
		r, exists := rows[k.kind]
		list[i].Explore = nil
		if r.GrafanaUID != "" {
			list[i] = viaGrafana(list[i], grafana, r.GrafanaUID)
			list[i].Label = "Grafana · " + r.GrafanaName
			list[i].Explore = &config.ExploreRef{UID: r.GrafanaUID, Type: r.GrafanaType, OrgID: r.GrafanaOrgID}
		} else if s.cfg.Deploy.Observability.Bundled && !exists && !grafanaSaved {
			list[i].Explore = &config.ExploreRef{UID: k.kind, Type: k.kind, OrgID: 1}
		}
	}
	return list
}

func authHeader(authType, username string, secret []byte) string {
	switch {
	case len(secret) == 0:
		return ""
	case authType == "basic":
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+string(secret)))
	case authType == "bearer":
		return "Bearer " + string(secret)
	case authType == "api_key":
		raw := string(secret)
		if strings.Contains(raw, ":") {
			return "ApiKey " + base64.StdEncoding.EncodeToString(secret)
		}
		return "ApiKey " + raw
	}
	return ""
}

// Draft is what the settings form sends. An empty Secret may keep the saved one.
type Draft struct {
	URL         string                 `json:"url"`
	PublicURL   string                 `json:"public_url"`
	AuthType    string                 `json:"auth_type"`
	Username    string                 `json:"username"`
	Secret      string                 `json:"secret"`
	GrafanaUID  string                 `json:"grafana_uid"`
	Engine      string                 `json:"engine,omitempty"`
	Environment string                 `json:"environment,omitempty"`
	Indices     []string               `json:"indices,omitempty"`
	Fields      *config.LogFieldConfig `json:"fields,omitempty"`
}

var (
	errSecretRequired   = errors.New("a password or token is required")
	errSecretUnreadable = errors.New("the saved password or token cannot be opened")
)

// keptSecret returns the saved sealed secret when the draft may go on using it: same kind of
// sign-in and same origin. A secret belongs to the scheme and host it was entered for, so a draft
// that points somewhere else, or drops from https to http, must bring its own.
func keptSecret(row saved, exists bool, d Draft) (sealed []byte, ok bool) {
	if exists && row.Secret != nil && row.AuthType == d.AuthType && sameOrigin(row.URL, d.URL) {
		return row.Secret, true
	}
	return nil, false
}

func sameOrigin(first, second string) bool {
	a, err := url.Parse(first)
	if err != nil {
		return false
	}
	b, err := url.Parse(second)
	if err != nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

type unboundSource struct {
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	GrafanaName  string `json:"grafana_name"`
	FallbackURL  string `json:"fallback_url"`
	ConfirmToken string `json:"confirm_token"`
}

var errUnbindChanged = errors.New("Grafana bindings changed after preview")

// grafanaBindings plans the unbinding from one database snapshot. Removing a binding
// restores the configuration-file default for its data source.
func (s *Service) grafanaBindings(rows map[string]saved, kind, address string) []unboundSource {
	items := []unboundSource{}
	if kind != "grafana" {
		return items
	}
	current := s.cfg.Component("Grafana").URL
	if row, ok := rows["grafana"]; ok {
		current = row.URL
	}
	if address == current {
		return items
	}
	for kind, row := range rows {
		if row.GrafanaUID == "" {
			continue
		}
		name, _ := nameOf(kind)
		items = append(items, unboundSource{
			Kind: kind, Name: name, GrafanaName: row.GrafanaName,
			FallbackURL:  redactURL(s.cfg.Component(name).URL),
			ConfirmToken: fmt.Sprintf("%s:%d", kind, row.UpdatedAt.UnixMicro()),
		})
	}
	slices.SortFunc(items, func(a, b unboundSource) int { return strings.Compare(a.Kind, b.Kind) })
	return items
}

func (s *Service) previewUnbind(ctx context.Context, kind, address string) ([]unboundSource, error) {
	if kind != "grafana" {
		return []unboundSource{}, nil
	}
	rows, err := s.rows(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	return s.grafanaBindings(rows, kind, address), nil
}

const mutationLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('picus.datasources', 0))`

// mutate keeps the binding decision, write and audit in one transaction. The database lock
// serializes both changing Grafana and validating a binding against its current catalog.
func (s *Service) mutate(ctx context.Context, kind, address string, confirmed *string, write func(pgx.Tx, map[string]saved) error) (Source, error) {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Source{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, mutationLockSQL); err != nil {
		return Source{}, fmt.Errorf("lock datasources: %w", err)
	}
	before, err := s.rows(ctx, tx)
	if err != nil {
		return Source{}, err
	}
	unbound := s.grafanaBindings(before, kind, address)
	if len(unbound) != 0 || confirmed != nil {
		tokens := make([]string, 0, len(unbound))
		for _, item := range unbound {
			tokens = append(tokens, item.ConfirmToken)
		}
		if confirmed == nil || strings.Join(tokens, ",") != *confirmed {
			return Source{}, errUnbindChanged
		}
	}
	if len(unbound) != 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM datasources WHERE grafana_uid <> ''`); err != nil {
			return Source{}, fmt.Errorf("remove Grafana bindings: %w", err)
		}
	}
	if err := write(tx, before); err != nil {
		return Source{}, err
	}
	rows, err := s.rows(ctx, tx)
	if err != nil {
		return Source{}, err
	}
	list := s.build(rows)
	for i, k := range kinds {
		list[i].Revision = s.Source(k.name).Revision
		if k.kind == kind || slices.ContainsFunc(unbound, func(item unboundSource) bool { return item.Kind == k.kind }) {
			list[i].Revision++
		}
	}
	if err := s.restoreDiscovery(ctx, tx, list); err != nil {
		return Source{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Source{}, err
	}
	s.current.Store(&list)
	if kind == "prometheus" || kind == "grafana" {
		for _, f := range s.onChange {
			f()
		}
	}
	source := s.view(kind, rows)
	source.Unbound = unbound
	return source, nil
}

// save stores the normalized draft and returns the bindings removed by the committed save.
func (s *Service) save(ctx context.Context, actor auth.User, kind string, d Draft, confirmed *string) (Source, error) {
	return s.mutate(ctx, kind, d.URL, confirmed, func(tx pgx.Tx, before map[string]saved) error {
		var selected CatalogEntry
		if d.GrafanaUID != "" {
			entries, err := s.catalog(ctx, before)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.UID == d.GrafanaUID && entry.Kind == kind {
					selected = entry
					break
				}
			}
			if selected.UID == "" {
				return errGrafanaUnknownSource
			}
		}
		var sealed []byte
		switch {
		case d.AuthType == "none":
			sealed = nil
		case d.Secret != "":
			var err error
			if sealed, err = s.box.Seal("datasources/"+kind, []byte(d.Secret)); err != nil {
				return fmt.Errorf("seal secret: %w", err)
			}
		default:
			row, exists := before[kind]
			var ok bool
			sealed, ok = keptSecret(row, exists, d)
			if !ok {
				return errSecretRequired
			}
			if _, err := s.box.Open("datasources/"+kind, sealed); err != nil {
				return errSecretUnreadable
			}
		}
		var extraCfg *config.LogSourceConfig
		if isLogStoreKind(kind) && d.URL != "" {
			fields := config.LogFieldConfig{}
			if d.Fields != nil {
				fields = *d.Fields
			}
			extraCfg = &config.LogSourceConfig{
				Engine:      d.Engine,
				Environment: d.Environment,
				Indices:     slices.Clone(d.Indices),
				Fields:      fields,
			}
		}
		extraJSON, err := marshalLogSourceExtra(kind, extraCfg)
		if err != nil {
			return fmt.Errorf("encode extra: %w", err)
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO datasources (kind, url, public_url, auth_type, username, secret, updated_at, updated_by,
				grafana_uid, grafana_name, grafana_type, grafana_org_id, extra)
			 VALUES ($1, $2, $3, $4, $5, $6, clock_timestamp(), $7, $8, $9, $10, $11, $12)
			 ON CONFLICT (kind) DO UPDATE SET url = $2, public_url = $3, auth_type = $4, username = $5, secret = $6,
				updated_at = EXCLUDED.updated_at, updated_by = $7, grafana_uid = $8, grafana_name = $9, grafana_type = $10, grafana_org_id = $11, extra = $12`,
			kind, d.URL, d.PublicURL, d.AuthType, d.Username, sealed, actor.Username,
			selected.UID, selected.Name, selected.Type, selected.OrgID, extraJSON)
		if err != nil {
			return fmt.Errorf("save source: %w", err)
		}
		name, _ := nameOf(kind)
		detail := map[string]any{
			"url": d.URL, "auth_type": d.AuthType, "grafana_uid": selected.UID,
		}
		if extraCfg != nil {
			detail["engine"] = extraCfg.Engine
			detail["environment"] = extraCfg.Environment
			detail["indices"] = extraCfg.Indices
		}
		if err := auth.AuditDetailIn(ctx, tx, actor.Username, "datasource.update", name, detail); err != nil {
			return fmt.Errorf("audit: %w", err)
		}
		return nil
	})
}

// reset drops the saved setting so the configuration-file default applies again.
func (s *Service) reset(ctx context.Context, actor auth.User, kind string, confirmed *string) (Source, error) {
	name, _ := nameOf(kind)
	def := s.cfg.Component(name)
	return s.mutate(ctx, kind, def.URL, confirmed, func(tx pgx.Tx, _ map[string]saved) error {
		if _, err := tx.Exec(ctx, `DELETE FROM datasources WHERE kind = $1`, kind); err != nil {
			return fmt.Errorf("delete source: %w", err)
		}
		if err := auth.AuditDetailIn(ctx, tx, actor.Username, "datasource.reset", name, map[string]any{
			"url": redactURL(def.URL), "auth_type": "none",
		}); err != nil {
			return fmt.Errorf("audit: %w", err)
		}
		return nil
	})
}

// An address from the configuration file may carry user:password; it must not reach the page or the audit log.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}
