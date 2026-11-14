package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const requiredVectorVersion = "0.8.0"

// vectorSupport stays separate from migrations so keyword search works without pgvector.
type vectorSupport struct {
	Available     bool   `json:"available"`
	Reason        string `json:"reason,omitempty"`
	Version       string `json:"version,omitempty"`
	Required      string `json:"required,omitempty"`
	Command       string `json:"command,omitempty"`
	PackageTooOld bool   `json:"package_too_old,omitempty"`
}

func (m *Module) DetectVector(ctx context.Context) vectorSupport {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	support := vectorSupport{Reason: "extension_create_failed", Required: requiredVectorVersion, Command: "CREATE EXTENSION vector;"}
	defer func() { m.vector.Store(&support) }()
	var availableVersion string
	if err := m.store.pool.QueryRow(ctx, `SELECT
		COALESCE((SELECT extversion FROM pg_extension WHERE extname = 'vector'), ''),
		COALESCE((SELECT default_version FROM pg_available_extensions WHERE name = 'vector'), '')`).Scan(&support.Version, &availableVersion); err != nil {
		m.log.Warn("detect pgvector", "error", err)
		return support
	}
	if support.Version == "" {
		if availableVersion == "" {
			support.Reason = "extension_missing"
			return support
		}
		support.Version = availableVersion
		if !vectorVersionAtLeast(support.Version, requiredVectorVersion) {
			support.Reason = "extension_too_old"
			support.Command, support.PackageTooOld = "", true
			return support
		}
		if _, err := m.store.pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector`); err != nil {
			m.log.Warn("create pgvector extension", "error", err)
			return support
		}
		if err := m.store.pool.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&support.Version); err != nil {
			m.log.Warn("read pgvector version", "error", err)
			return support
		}
	}
	if !vectorVersionAtLeast(support.Version, requiredVectorVersion) {
		support.Reason, support.Command = "extension_too_old", "ALTER EXTENSION vector UPDATE;"
		if availableVersion != "" && !vectorVersionAtLeast(availableVersion, requiredVectorVersion) {
			support.Command, support.PackageTooOld = "", true
		}
		return support
	}
	support.Available, support.Reason, support.Command = true, "", ""
	return support
}

func vectorVersionAtLeast(version, required string) bool {
	parts, minimum := strings.Split(version, "."), strings.Split(required, ".")
	comparison := 0
	for i := 0; i < max(len(parts), len(minimum)); i++ {
		var current, want int
		var err error
		if i < len(parts) {
			current, err = strconv.Atoi(parts[i])
			if err != nil || current < 0 {
				return false
			}
		}
		if i < len(minimum) {
			want, err = strconv.Atoi(minimum[i])
			if err != nil || want < 0 {
				return false
			}
		}
		if comparison == 0 && current != want {
			if current < want {
				comparison = -1
			} else {
				comparison = 1
			}
		}
	}
	return comparison >= 0
}

func (m *Module) VectorGuard(context.Context) error {
	support := m.vector.Load()
	if support != nil && support.Available {
		return nil
	}
	if support != nil && support.Reason == "extension_missing" {
		return errors.New("数据库没有 pgvector 扩展，请先安装扩展并重新检测")
	}
	if support != nil && support.Reason == "extension_too_old" {
		if support.Command == "ALTER EXTENSION vector UPDATE;" {
			return fmt.Errorf("数据库的 pgvector 版本为 %s，至少需要 %s；请让数据库管理员执行 %s 后重新检测", support.Version, support.Required, support.Command)
		}
		return fmt.Errorf("数据库的 pgvector 版本为 %s，至少需要 %s；请先升级数据库中的 pgvector 包后重新检测", support.Version, support.Required)
	}
	return errors.New("数据库的 pgvector 扩展尚不可用，请让数据库管理员执行 CREATE EXTENSION vector; 后重新检测")
}
