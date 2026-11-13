package imbot

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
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

func (m *Module) saveConfig(ctx context.Context, tx pgx.Tx, cfg config) error {
	settingsJSON, err := json.Marshal(cfg.settings)
	if err != nil {
		return err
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
	if cfg.AppID == "" || cfg.AppSecret == "" {
		return false
	}
	if cfg.Platform == WeCom {
		return cfg.AgentID != "" && cfg.VerifyToken != "" && len(cfg.EncryptKey) == 43
	}
	return cfg.Platform != Feishu || cfg.Mode != modeCallback || cfg.EncryptKey != ""
}
