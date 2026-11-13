// Package datasources lets administrators say where Prometheus, Loki, Tempo, Alertmanager and
// Grafana are and how to authenticate to them. Modules ask Reader instead of reading the
// environment, so a change takes effect without a restart.
package datasources

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/secrets"
)

// Reader is how every module learns where a data source is and how to authenticate to it.
// The answer follows what an administrator last saved; no restart is needed.
type Reader interface {
	Source(name string) config.Component // name is the display name, such as "Prometheus"
}

// kinds fixes the five sources and their order.
var kinds = []struct{ kind, name string }{
	{"prometheus", "Prometheus"},
	{"loki", "Loki"},
	{"tempo", "Tempo"},
	{"alertmanager", "Alertmanager"},
	{"grafana", "Grafana"},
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
	URL, PublicURL, AuthType, Username string
	Secret                             []byte // sealed
	UpdatedAt                          time.Time
	UpdatedBy                          string
}

type Service struct {
	pool        *pgxpool.Pool
	box         *secrets.Box
	cfg         config.Config
	log         *slog.Logger
	probeClient *http.Client

	current atomic.Pointer[[]config.Component] // environment defaults overridden by saved rows
}

func New(pool *pgxpool.Pool, box *secrets.Box, cfg config.Config, log *slog.Logger) *Service {
	s := &Service{pool: pool, box: box, cfg: cfg, log: log, probeClient: &http.Client{}}
	list := s.build(nil)
	s.current.Store(&list)
	return s
}

// Load reads the saved settings; call it once at startup.
func (s *Service) Load(ctx context.Context) error { return s.reload(ctx) }

// Source returns the current setting of the named source; it reads memory only.
func (s *Service) Source(name string) config.Component {
	for _, c := range *s.current.Load() {
		if c.Name == name {
			return c
		}
	}
	return config.Component{}
}

// Components lists the five sources in a fixed order. The slice is a copy.
func (s *Service) Components() []config.Component { return slices.Clone(*s.current.Load()) }

func (s *Service) rows(ctx context.Context) (map[string]saved, error) {
	rows, err := s.pool.Query(ctx, `SELECT kind, url, public_url, auth_type, username, secret, updated_at, updated_by FROM datasources`)
	if err != nil {
		return nil, fmt.Errorf("list datasources: %w", err)
	}
	defer rows.Close()
	out := map[string]saved{}
	for rows.Next() {
		var kind string
		var r saved
		if err := rows.Scan(&kind, &r.URL, &r.PublicURL, &r.AuthType, &r.Username, &r.Secret, &r.UpdatedAt, &r.UpdatedBy); err != nil {
			return nil, err
		}
		out[kind] = r
	}
	return out, rows.Err()
}

func (s *Service) reload(ctx context.Context) error {
	rows, err := s.rows(ctx)
	if err != nil {
		return err
	}
	list := s.build(rows)
	s.current.Store(&list)
	return nil
}

// build lays saved rows over the environment defaults.
func (s *Service) build(rows map[string]saved) []config.Component {
	list := make([]config.Component, 0, len(kinds))
	for _, k := range kinds {
		c := s.cfg.Component(k.name)
		c.Name = k.name
		if r, ok := rows[k.kind]; ok {
			c.URL, c.PublicURL = r.URL, r.PublicURL
			var secret []byte
			if r.Secret != nil {
				var err error
				// A key that cannot open it leaves the source without credentials; the status list then shows it failing.
				if secret, err = s.box.Open("datasources/"+k.kind, r.Secret); err != nil {
					s.log.Error("cannot open data source credentials; save them again", "kind", k.kind)
				}
			}
			c.AuthHeader = authHeader(r.AuthType, r.Username, secret)
		}
		list = append(list, c)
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
	}
	return ""
}

// Draft is what the settings form sends. An empty Secret keeps the saved one.
type Draft struct {
	URL       string `json:"url"`
	PublicURL string `json:"public_url"`
	AuthType  string `json:"auth_type"`
	Username  string `json:"username"`
	Secret    string `json:"secret"`
}

var errSecretRequired = errors.New("a password or token is required")

// save stores the draft and makes it current. The caller has normalized the draft.
func (s *Service) save(ctx context.Context, actor auth.User, kind string, d Draft) error {
	name, _ := nameOf(kind)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var sealed []byte
	var oldAuthType string
	err = tx.QueryRow(ctx, `SELECT auth_type, secret FROM datasources WHERE kind = $1 FOR UPDATE`, kind).Scan(&oldAuthType, &sealed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load saved source: %w", err)
	}
	switch {
	case d.AuthType == "none":
		sealed = nil
	case d.Secret != "":
		if sealed, err = s.box.Seal("datasources/"+kind, []byte(d.Secret)); err != nil {
			return fmt.Errorf("seal secret: %w", err)
		}
	case oldAuthType != d.AuthType || sealed == nil:
		return errSecretRequired
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO datasources (kind, url, public_url, auth_type, username, secret, updated_at, updated_by)
		 VALUES ($1, $2, $3, $4, $5, $6, now(), $7)
		 ON CONFLICT (kind) DO UPDATE SET url = $2, public_url = $3, auth_type = $4, username = $5, secret = $6, updated_at = now(), updated_by = $7`,
		kind, d.URL, d.PublicURL, d.AuthType, d.Username, sealed, actor.Username)
	if err != nil {
		return fmt.Errorf("save source: %w", err)
	}
	if err := auth.AuditDetailIn(ctx, tx, actor.Username, "datasource.update", name, map[string]any{"url": d.URL, "auth_type": d.AuthType}); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return s.reload(ctx)
}

// reset drops the saved setting so the environment default applies again.
func (s *Service) reset(ctx context.Context, actor auth.User, kind string) error {
	name, _ := nameOf(kind)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM datasources WHERE kind = $1`, kind); err != nil {
		return fmt.Errorf("delete source: %w", err)
	}
	def := s.cfg.Component(name)
	if err := auth.AuditDetailIn(ctx, tx, actor.Username, "datasource.reset", name, map[string]any{"url": def.URL, "auth_type": "none"}); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return s.reload(ctx)
}
