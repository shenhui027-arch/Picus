package knowledge

import (
	"context"
	"errors"
	"time"
)

// vectorSupport stays separate from migrations so keyword search works without pgvector.
type vectorSupport struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Version   string `json:"version,omitempty"`
	Command   string `json:"command,omitempty"`
}

func (m *Module) DetectVector(ctx context.Context) vectorSupport {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	support := vectorSupport{Reason: "extension_create_failed", Command: "CREATE EXTENSION vector;"}
	defer func() { m.vector.Store(&support) }()
	var available bool
	if err := m.store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'vector')`).Scan(&available); err != nil {
		m.log.Warn("detect pgvector", "error", err)
		return support
	}
	if !available {
		support.Reason = "extension_missing"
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
	support.Available, support.Reason, support.Command = true, "", ""
	return support
}

func (m *Module) VectorGuard(context.Context) error {
	support := m.vector.Load()
	if support != nil && support.Available {
		return nil
	}
	if support != nil && support.Reason == "extension_missing" {
		return errors.New("数据库没有 pgvector 扩展，请先安装扩展并重新检测")
	}
	return errors.New("数据库的 pgvector 扩展尚不可用，请让数据库管理员执行 CREATE EXTENSION vector; 后重新检测")
}
