// Package mcp connects Picus to external MCP servers (over HTTP or as a local process), offers
// their read-only tools to the agent, and serves Picus's own read-only tools as an MCP server.
//
// Two rules hold throughout: a tool marked "write" is never callable (it is left out of the agent's
// tools and refused again at call time), and the credentials of a server never leave this package
// except to the server they belong to.
package mcp

import (
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/secrets"
)

// Options is what the deployment configures.
type Options struct {
	AllowStdio bool   // cfg.MCPAllowStdio: whether servers that run as a local process may be created and connected
	PublicURL  string // cfg.PublicURL, may be empty; builds the address of Picus's own MCP server
}

const (
	secretPurpose  = "mcp/credentials"
	connectTimeout = 15 * time.Second
	callTimeout    = 60 * time.Second

	stdioOffMessage = "本机进程方式默认关闭：它会在平台服务器上启动你填写的命令。确实需要时在部署配置里设置 PICUS_MCP_ALLOW_STDIO=true 后重启"
)

// Module implements httpapi.Module, httpapi.Stopper and agent.Source.
type Module struct {
	pool    *pgxpool.Pool
	box     *secrets.Box
	exposed []agent.Tool
	opts    Options
	log     *slog.Logger

	mu       sync.Mutex
	sessions map[int64]*entry
	stopped  bool

	touchMu sync.Mutex
	touched map[int64]time.Time // token id -> last time last_used_at was written
}

// New builds the module. exposed are the tools Picus offers as an MCP server (the built-in read-only ones).
func New(pool *pgxpool.Pool, box *secrets.Box, exposed []agent.Tool, opts Options, log *slog.Logger) *Module {
	return &Module{pool: pool, box: box, exposed: exposed, opts: opts, log: log,
		sessions: map[int64]*entry{}, touched: map[int64]time.Time{}}
}
