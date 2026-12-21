package main

import (
	"context"
	"log/slog"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/knowledge"
	"picus/internal/mcp"
	"picus/internal/redact"
	"picus/internal/sitenotes"
)

// Restrict page selections to the two modules that can re-read their source
// under the caller's permissions. Keep action proposals on a separate path.
func (p *platform) wireAssistant(assistantModule *assistant.Module, siteNotesModule *sitenotes.Module) {
	assistantModule.UseMetrics(p.telemetry)
	assistantModule.UsePageReads(httpapi.ReadOnly(p.telemetry, p.topology))
	assistantModule.UsePages(p.pages)
	assistantModule.SetSiteNotes(siteNotesModule.Section)
	p.auth.OnPasswordReset(assistantModule.StopRepliesOf)
	assistantModule.SetLanguage(p.cfg.Server.ReportLanguage)
	wireTrace(p.knowledge, assistantModule)
}

func (p *platform) wireAssistantActions(assistantModule *assistant.Module, mcpModule *mcp.Module) {
	assistantModule.SetActionProposals(func(ctx context.Context, conversationID int64, user auth.User, ask string) []agent.Tool {
		origin := actions.Origin{Kind: actions.OriginConversation, ID: conversationID,
			OnBehalfOf: user.Username, OnBehalfOfID: user.ID}
		tools := conversationActionTools(p.actions, origin)
		write, err := mcpModule.WriteTools(ctx, origin, ask)
		if err != nil {
			p.log.Warn("load mcp write tools", "conversation", conversationID, "error", err)
		} else {
			tools = append(tools, write...)
		}
		return tools
	})
	wireActionResults(p.actions, assistantModule, p.log)
}

// wireTrace joins version tracing and the assistant's questions: a trace goes on past a batch only on
// the person's stored answer, and the question about a trace cursor is worded by the knowledge
// module, not by the model.
func wireTrace(knowledgeModule *knowledge.Module, assistantModule *assistant.Module) {
	knowledgeModule.UseQuestions(assistantModule)
	assistantModule.UseCursorQuestions(func(ctx context.Context, user auth.User, cursor string) (*assistant.FixedQuestion, error) {
		text, options, params, ok, err := knowledgeModule.TraceQuestion(ctx, user, cursor)
		if !ok || err != nil {
			return nil, err
		}
		fixed := &assistant.FixedQuestion{Template: "trace", Text: text, Params: params}
		for _, option := range options {
			fixed.Options = append(fixed.Options, assistant.QuestionOption{ID: option[0], Label: option[1]})
		}
		return fixed, nil
	})
}

// conversationActionTools are the approval tools of one console reply: propose_action, and
// get_action_status for what became of what this conversation proposed.
func conversationActionTools(actionsModule *actions.Module, origin actions.Origin) []agent.Tool {
	return []agent.Tool{agenttools.ProposeAction(actionsModule, origin, agenttools.MaxActionProposals, 0), agenttools.ActionStatus(actionsModule, origin, 0)}
}

// wireActionResults sends what became of an action back to the conversation that proposed it, as a
// notice the model reads on the next turn; a report reads its actions live (investigate.SetActionReader).
// The notice leaves output and error text out of history; get_action_status reads them under the
// caller's current permissions. It is best effort: a notice lost to a crash or a failed write is not
// sent again; get_action_status and the approvals page tell.
func wireActionResults(actionsModule *actions.Module, assistantModule *assistant.Module, log *slog.Logger) {
	actionsModule.OnResult(func(ctx context.Context, req actions.Request) {
		if req.OriginKind != actions.OriginConversation || req.OriginID == nil {
			return
		}
		req = actions.WithoutOutput(req)
		note := actions.ResultNote(req)
		if req.Action == actions.ActionMCPCall {
			note = actions.NoticePrefix + mcp.ResultNote(req)
			if req.Status == actions.StatusUnknown {
				note += "\n\n" + actions.UnknownAdvice
			}
			note += "\n\n" + actions.OutputHint
		}
		// Output is masked like any tool result before it reaches the model.
		note, _ = redact.String(note)
		if err := assistantModule.PostNotice(ctx, *req.OriginID, note); err != nil {
			log.Warn("post action result to conversation", "request", req.ID, "conversation", *req.OriginID, "error", err)
		}
	})
}
