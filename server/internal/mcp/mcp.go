// Package mcp connects Picus to external MCP servers (over HTTP or as a local process), offers
// their tools to the agent, and serves Picus's own read-only tools as an MCP server.
//
// A tool is read-only only when its server declares readOnlyHint: true or an administrator marks
// it read; everything else is write. Administrators may enable write tools: an agent calling one
// only files a request for approval, and the platform executes it once after approval. Server
// credentials never leave this package except to the server they belong to.
package mcp

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/secrets"
)

// Options is what the deployment configures.
type Options struct {
	AllowStdio bool   // features.mcp_allow_stdio: whether servers that run as a local process may be created and connected
	PublicURL  string // server.public_url, may be empty; builds the address of Picus's own MCP server
	Version    string // the platform's release version, reported to MCP peers
	// SerialReads (agent.mcp_concurrent_reads: false) runs every call of an external tool alone: its
	// read-only tools are not marked agent.Tool.ReadOnly, so a turn that calls one runs in order.
	SerialReads bool
}

const (
	secretPurpose  = "mcp/credentials"
	connectTimeout = 15 * time.Second

	stdioOffMessage = "本机进程方式默认关闭：开启后等同允许管理员在平台进程所在的容器里执行任意命令。确实需要时在 application.yaml 里设置 features.mcp_allow_stdio: true，再执行 install.sh apply"
)

// Module implements httpapi.Module, httpapi.Stopper and agent.Source.
type Module struct {
	approvals     Approvals
	pool          *pgxpool.Pool
	box           *secrets.Box
	exposed       []agent.Tool
	proposalTools []agent.Tool
	opts          Options
	log           *slog.Logger

	mu            sync.Mutex
	sessions      map[int64]*entry
	stopped       bool
	statsLocation *time.Location
}

// AddReadTools appends additional read-only tools offered over Picus's MCP server.
// Call before serving requests.
func (m *Module) AddReadTools(tools ...agent.Tool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exposed = append(m.exposed, tools...)
}

// AddProposalTools appends controlled proposal tools that are ONLY exposed to MCP tokens
// carrying the "propose_rules" scope. These tools only create pending config_proposals and
// never directly mutate production state.
func (m *Module) AddProposalTools(tools ...agent.Tool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proposalTools = append(m.proposalTools, tools...)
}

// SetStatsLocation sets the calendar for dashboard queries before serving.
func (m *Module) SetStatsLocation(loc *time.Location) { m.statsLocation = loc }

// Approvals files a write call for approval; *actions.Module satisfies it.
type Approvals interface {
	ProposeMCPCall(ctx context.Context, p actions.MCPProposal, o actions.Origin) (actions.Request, bool, error)
}

// UseApprovals sets the approval gate at startup.
func (m *Module) UseApprovals(a Approvals) { m.approvals = a }

// New builds the module. exposed are the tools Picus offers as an MCP server (the built-in read-only ones).
func New(pool *pgxpool.Pool, box *secrets.Box, exposed []agent.Tool, opts Options, log *slog.Logger) *Module {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	return &Module{pool: pool, box: box, exposed: exposed, opts: opts, log: log,
		sessions: map[int64]*entry{}}
}
