package imbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (m *Module) loadConfigs(ctx context.Context) (map[string]config, map[string]bool, error) {
	configs := make(map[string]config, len(platforms))
	credentialsOK := make(map[string]bool, len(platforms))
	for _, platform := range platforms {
		mode := modeStream
		if platform == WeCom {
			mode = modeCallback
		}
		configs[platform] = config{Platform: platform, Mode: mode, settings: settings{Language: "zh-CN"}}
		credentialsOK[platform] = true
	}
	rows, err := m.pool.Query(ctx, `SELECT platform, enabled, mode, app_id, settings, credentials FROM imbot_platforms`)
	if err != nil {
		return nil, nil, fmt.Errorf("load IM platforms: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cfg config
		var settingsJSON, sealed []byte
		if err := rows.Scan(&cfg.Platform, &cfg.Enabled, &cfg.Mode, &cfg.AppID, &settingsJSON, &sealed); err != nil {
			return nil, nil, err
		}
		cfg.Language = "zh-CN"
		if err := json.Unmarshal(settingsJSON, &cfg.settings); err != nil {
			return nil, nil, fmt.Errorf("decode IM platform settings: %w", err)
		}
		if cfg.Language == "" {
			cfg.Language = "zh-CN"
		}
		opened, err := m.box.Open(secretPurpose, sealed)
		var creds credentials
		ok := err == nil && json.Unmarshal(opened, &creds) == nil
		if ok {
			cfg.credentials = creds
		}
		configs[cfg.Platform], credentialsOK[cfg.Platform] = cfg, ok
	}
	return configs, credentialsOK, rows.Err()
}

func (m *Module) saveConfig(ctx context.Context, tx pgx.Tx, cfg config, keepCredentials bool) error {
	settingsJSON, err := json.Marshal(cfg.settings)
	if err != nil {
		return err
	}
	if keepCredentials {
		tag, err := tx.Exec(ctx, `UPDATE imbot_platforms
			SET enabled = $2, mode = $3, app_id = $4, settings = $5, updated_at = now()
			WHERE platform = $1`, cfg.Platform, cfg.Enabled, cfg.Mode, cfg.AppID, settingsJSON)
		if err != nil || tag.RowsAffected() != 0 {
			return err
		}
	}
	credentialsJSON, err := json.Marshal(cfg.credentials)
	if err != nil {
		return err
	}
	sealed, err := m.box.Seal(secretPurpose, credentialsJSON)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO imbot_platforms (platform, enabled, mode, app_id, settings, credentials)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (platform) DO UPDATE
		SET enabled = EXCLUDED.enabled, mode = EXCLUDED.mode, app_id = EXCLUDED.app_id,
		settings = EXCLUDED.settings, credentials = EXCLUDED.credentials, updated_at = now()`,
		cfg.Platform, cfg.Enabled, cfg.Mode, cfg.AppID, settingsJSON, sealed)
	return err
}

func completeConfig(cfg config) bool {
	return cfg.AppID != "" && (cfg.Platform != WeCom || cfg.AgentID != "") && completeCredentials(cfg)
}

// streamAllowed reports whether cfg may use the long connection. The Feishu SDK reads frames
// without a size limit we can set, so that channel only goes to the official platform; a
// private deployment uses callback mode. allowHTTP is the local-check switch (tools/fakeim).
func streamAllowed(cfg config, allowHTTP bool) bool {
	if cfg.Platform != Feishu || cfg.Mode != modeStream || cfg.BaseURL == "" || allowHTTP {
		return true
	}
	u, err := url.Parse(cfg.BaseURL)
	return err == nil && u.Scheme == "https" &&
		(u.Hostname() == "open.feishu.cn" || u.Hostname() == "open.larksuite.com") &&
		(u.Port() == "" || u.Port() == "443")
}

func completeCredentials(cfg config) bool {
	if cfg.AppSecret == "" {
		return false
	}
	if cfg.Platform == WeCom {
		return cfg.VerifyToken != "" && len(cfg.EncryptKey) == 43
	}
	return cfg.Platform != Feishu || cfg.Mode != modeCallback || cfg.EncryptKey != ""
}

func clearPlatformBindings(ctx context.Context, tx pgx.Tx, platform, actor string) error {
	rows, err := tx.Query(ctx, `DELETE FROM imbot_bindings WHERE platform = $1 RETURNING id`, platform)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := auth.AuditDetailIn(ctx, tx, actor, "imbot.binding.delete", fmt.Sprintf("imbot_binding:%d", id),
			map[string]any{"platform": platform, "reason": "app_changed"}); err != nil {
			return err
		}
	}
	for _, query := range []string{
		`DELETE FROM imbot_bind_codes WHERE platform = $1`,
		`DELETE FROM imbot_chats WHERE platform = $1`,
		`UPDATE imbot_cards SET final = true, tried_at = now() WHERE platform = $1`,
	} {
		if _, err := tx.Exec(ctx, query, platform); err != nil {
			return err
		}
	}
	return nil
}
