package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
)

// ActionMCPCall is a request to call an external write tool. Like ActionTerminal it is outside
// actioncatalog and has no device (device_id 0).
const ActionMCPCall = "mcp.call"

// MCPCall is what an approver sees. Only the external server's own credentials are scrubbed.
type MCPCall struct {
	ServerID       int64           `json:"server_id"`
	Server         string          `json:"server"`
	Tool           string          `json:"tool"`
	Description    string          `json:"description"`
	Arguments      json.RawMessage `json:"arguments"`
	DefinitionHash string          `json:"definition_hash"`
	Connection     string          `json:"connection"`
}

// MCPProposal keeps the display separate from the exact arguments sent on approval. Context is
// the person's current turn, stored as the reason with at most maxReason characters (empty: "—").
type MCPProposal struct {
	Call         MCPCall
	RawArguments json.RawMessage
	Context      string
}

// MCPOutcome is a succeeded, failed or unknown approved call.
type MCPOutcome struct {
	Status string
	Code   string
	Text   string // error text
	Output string // what the server returned
}

// MCPExecutor makes an approved call exactly once; *mcp.Module satisfies it.
type MCPExecutor interface {
	ExecuteApproved(ctx context.Context, call MCPCall, rawArguments json.RawMessage) MCPOutcome
}

// UseMCP sets the executor at startup.
func (m *Module) UseMCP(x MCPExecutor) { m.mcp = x }

// OnResult sets, at startup, the hook told of every request that comes to an end (succeeded, failed,
// unknown, or never run: rejected, expired, cancelled), an external call or an action run by an Edge;
// a terminal window is not one. It is called after the outcome is committed.
func (m *Module) OnResult(hook func(ctx context.Context, req Request)) { m.onResult = hook }

// ProposeMCPCall files a pending request, reusing the same call for the same requester; a
// conversation's call reuses only one filed from that conversation (see findPending).
func (m *Module) ProposeMCPCall(ctx context.Context, p MCPProposal, o Origin) (Request, bool, error) {
	if o.Kind != OriginConversation && o.Kind != OriginWorkflow {
		return Request{}, false, fmt.Errorf("unknown mcp proposal origin %q", o.Kind)
	}
	reason := strings.TrimSpace(p.Context)
	if reason == "" {
		reason = "—"
	}
	if r := []rune(reason); len(r) > maxReason {
		reason = string(r[:maxReason])
	}
	n := newRequest{
		action: ActionMCPCall, risk: actioncatalog.RiskHigh, params: map[string]string{}, steps: []actioncatalog.Step{},
		reason: reason, source: "ai", requestedBy: actorAI, originKind: o.Kind,
		external: &p.Call, externalArguments: p.RawArguments,
	}
	if o.OnBehalfOf != "" {
		n.requestedBy = o.OnBehalfOf
	}
	if o.OnBehalfOfID != 0 {
		n.requestedByID = &o.OnBehalfOfID
	}
	if o.ID != 0 {
		n.originID = &o.ID
	}
	if o.Kind == OriginWorkflow {
		n.originAuthor = o.Author
		if o.AuthorID != 0 {
			n.originAuthorID = &o.AuthorID
		}
	}
	var req Request
	var existing bool
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		key := "action_requests:mcp:" + strconv.FormatInt(p.Call.ServerID, 10) + ":" + p.Call.Tool
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
			return fmt.Errorf("lock mcp proposals: %w", err)
		}
		var err error
		req, err = scanRequest(tx.QueryRow(ctx, `SELECT `+selectColumns(true)+` FROM action_requests
			WHERE status = 'pending' AND expires_at > now() AND action = $1
			AND external->>'server_id' = $2 AND external->>'tool' = $3
			AND external_arguments = $4::jsonb AND requested_by = $5 AND external->>'connection' = $6
			AND ($7::text = 'workflow' OR origin_kind = $7 AND origin_id IS NOT DISTINCT FROM $8::bigint)
			AND external->>'definition_hash' = $9
			ORDER BY id LIMIT 1 FOR UPDATE`, ActionMCPCall, strconv.FormatInt(p.Call.ServerID, 10), p.Call.Tool,
			p.RawArguments, n.requestedBy, p.Call.Connection, o.Kind, n.originID, p.Call.DefinitionHash))
		if err == nil {
			existing = true
			return nil
		}
		if !errors.Is(err, errNotFound) {
			return fmt.Errorf("find pending mcp call: %w", err)
		}
		if req, err = insertRequest(ctx, tx, n); err != nil {
			return err
		}
		detail := auditDetail(req, map[string]any{"source": req.Source, "origin_kind": req.OriginKind})
		if req.OriginID != nil {
			detail["origin_id"] = *req.OriginID
		}
		if o.Kind == OriginWorkflow {
			detail["origin_author"] = req.OriginAuthor
		}
		return auth.AuditDetailIn(ctx, tx, req.RequestedBy, "action.request", target(req.ID), detail)
	})
	return req, existing, err
}

var credentialKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[\s_-]*key|authorization|credential|private[\s_-]*key|cookie)`)

// maskArguments masks credential fields at any depth for audit records only.
func maskArguments(args json.RawMessage) json.RawMessage {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.UseNumber()
	_ = decoder.Decode(&value)
	var mask func(any) any
	mask = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			for k, child := range v {
				if credentialKey.MatchString(k) {
					v[k] = "***"
				} else {
					v[k] = mask(child)
				}
			}
		case []any:
			for i, child := range v {
				v[i] = mask(child)
			}
		}
		return v
	}
	raw, _ := json.Marshal(mask(value))
	return raw
}

// ConsoleOnly reports whether the full request must be reviewed at the console.
func ConsoleOnly(r Request) bool {
	return r.Action == ActionTerminal || r.Action == ActionMCPCall || r.Source == SourceChangeRun
}
