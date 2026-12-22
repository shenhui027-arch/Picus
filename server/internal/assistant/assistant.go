// Package assistant is the chat page of the console: conversations and messages per user, and the
// streaming endpoint that turns one user message into one agent run.
package assistant

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/pages"
	"picus/internal/telemetry"
)

// Models is the part of llm.Service this package uses; tests pass a fake.
type Models interface {
	Client(ctx context.Context, id int64) (llm.Client, llm.Model, error)
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
	// Model and DefaultID read a model without opening its key, for showing the usage.
	Model(ctx context.Context, id int64) (llm.Model, error)
	DefaultID(ctx context.Context, purpose string) (int64, error)
}

// Runner is the part of agent.Engine this package uses.
type Runner interface {
	Run(ctx context.Context, req agent.Request) (agent.Result, error)
	Summaries(ctx context.Context, runIDs []int64) ([]agent.Step, error)
	Step(ctx context.Context, id int64) (agent.Step, error)
	RunThinking(ctx context.Context, runID, stepID int64) (agent.Thinking, error)
	DeleteRuns(ctx context.Context, db agent.Execer, runIDs []int64) error
	Usage(ctx context.Context, runIDs []int64) (agent.Usage, error)
	Prefix(req *agent.Request) (system string, specs []llm.ToolSpec)
	Loaded(ctx context.Context, runIDs []int64) ([]string, error)
}

// Module serves /api/v1/assistant.
type Module struct {
	pool    *pgxpool.Pool
	models  Models
	runner  Runner
	toolbox agent.Toolbox
	pages   *pages.Service
	metrics *telemetry.Module
	// pageReads is the in-process, permission-checked router for console selections.
	pageReads http.Handler
	// proposals builds one reply's approval tools; nil leaves them out.
	proposals func(ctx context.Context, conversationID int64, user auth.User, ask string) []agent.Tool
	// siteNotes gives the section of the site notes for the system prompt; nil gives none.
	siteNotes func(context.Context) string
	// cursorQuestions words the questions asked about cursors; nil leaves them to the model.
	cursorQuestions CursorQuestions
	log             *slog.Logger
	replies         replies // replies being generated, for the concurrency limits and to stop them

	// pingEvery is how often an idle stream gets a comment line, so proxies keep it open.
	pingEvery time.Duration
	language  string // of replies whose request names none: the deployment's report language
}

var (
	_ httpapi.Module  = (*Module)(nil)
	_ httpapi.Stopper = (*Module)(nil)
)

// Stop implements httpapi.Stopper: it cancels every reply being generated and waits until each has
// stored how it ended, or until ctx is done.
func (m *Module) Stop(ctx context.Context) {
	m.replies.stopAll(ctx)
}

func New(pool *pgxpool.Pool, models Models, runner Runner, toolbox agent.Toolbox, log *slog.Logger) *Module {
	return &Module{pool: pool, models: models, runner: runner, toolbox: toolbox, log: log, pingEvery: 15 * time.Second, language: agent.DefaultLanguage}
}

// SetLanguage sets the language of replies whose request named none.
func (m *Module) SetLanguage(language string) { m.language = language }

// UseMetrics connects show_ui to the same read-only source as the metrics page.
func (m *Module) UseMetrics(metrics *telemetry.Module) { m.metrics = metrics }

// SetActionProposals gives replies to operators approval tools built for the conversation, person
// and current message. They are not in the shared toolbox: each reply gets its own set, carrying
// where its requests come from and counting them.
func (m *Module) SetActionProposals(build func(ctx context.Context, conversationID int64, user auth.User, ask string) []agent.Tool) {
	m.proposals = build
}

// Register adds the routes; everything is open to every signed-in user and scoped to their own data.
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/assistant/conversations", "viewer", m.list)
	r.Handle("POST /api/v1/assistant/conversations", "viewer", m.create)
	r.Handle("GET /api/v1/assistant/conversations/{id}", "viewer", m.detail)
	r.Handle("PATCH /api/v1/assistant/conversations/{id}", "viewer", m.rename)
	r.Handle("DELETE /api/v1/assistant/conversations/{id}", "viewer", m.remove)
	r.Handle("POST /api/v1/assistant/conversations/{id}/messages", "viewer", m.send)
	r.Handle("POST /api/v1/assistant/conversations/{id}/retry", "viewer", m.retry)
	r.Handle("POST /api/v1/assistant/conversations/{id}/answer", "viewer", m.answer)
	r.Handle("POST /api/v1/assistant/conversations/{id}/stop", "viewer", m.stop)
	r.Handle("POST /api/v1/assistant/conversations/{id}/steer", "viewer", m.steer)
	r.Handle("POST /api/v1/assistant/conversations/{id}/compact", "viewer", m.compactByHand)
	if m.pages != nil {
		r.Handle("POST /api/v1/assistant/conversations/{id}/report", "viewer", m.convertPage)
	}
	r.Handle("GET /api/v1/assistant/tools", "viewer", m.tools)
	r.Handle("GET /api/v1/assistant/steps/{id}", "viewer", m.step)
	r.Handle("GET /api/v1/assistant/steps/{id}/thinking", "viewer", m.stepThinking)
}

// SetSiteNotes sets where the site notes come from (sitenotes.Module.Section). Call it before serving.
func (m *Module) SetSiteNotes(section func(context.Context) string) { m.siteNotes = section }

func (m *Module) notesSection(ctx context.Context) string {
	if m.siteNotes == nil {
		return ""
	}
	return m.siteNotes(ctx)
}

// instructionsFor is the system prompt instructions of a run of the assistant, the same for every
// entry (the console, the IM bot's Ask, the compaction of a conversation): the site notes at their
// fixed place, then base (what the tool sources add), then the answer language.
func (m *Module) instructionsFor(ctx context.Context, base, language string) string {
	return strings.TrimSpace(m.notesSection(ctx) + "\n\n" + base + "\n\n" + agent.AnswerLanguage(language))
}
