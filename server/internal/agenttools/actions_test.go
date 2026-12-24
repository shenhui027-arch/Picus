package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

type fakeProposer struct {
	got      []actions.Origin
	proposed []actions.Proposal
	refusal  error
}

func (f *fakeProposer) Catalog() []actioncatalog.Action { return actioncatalog.List() }

func (f *fakeProposer) ProposeFromAI(_ context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	if f.refusal != nil {
		return actions.Request{}, false, f.refusal
	}
	f.proposed = append(f.proposed, p)
	f.got = append(f.got, o)
	return actions.Request{ID: 7, Status: "pending"}, len(f.got) > 1, nil
}

func TestProposeActionOnlyFilesARequest(t *testing.T) {
	args := json.RawMessage(`{"action":"service.restart","params":{"unit":"nginx"},"device_id":3,"reason":"内存持续上涨","incident_id":9}`)
	lina := auth.User{ID: 2, Username: "lina", Role: "operator"}
	origin := actions.Origin{Kind: actions.OriginConversation, ID: 41, OnBehalfOf: "lina", OnBehalfOfID: 2}
	var userErr *agent.UserError

	// A viewer cannot start actions through the AI.
	p := &fakeProposer{}
	viewerTool := ProposeAction(p, actions.Origin{Kind: actions.OriginConversation, ID: 1, OnBehalfOf: "guest", OnBehalfOfID: 5}, 3, 0)
	if _, err := viewerTool.Run(context.Background(), auth.User{ID: 5, Username: "guest", Role: "viewer"}, args); !errors.As(err, &userErr) || len(p.got) != 0 {
		t.Fatalf("viewer: %v %+v", err, p.got)
	}

	// A refusal reaches the model as something it can read, and does not count.
	p.refusal = &actions.Error{Status: http.StatusBadRequest, Code: "not_allowed_on_device", Message: "这台设备不允许执行这个动作", Reason: "unit_not_allowed"}
	tool := ProposeAction(p, origin, 2, 0)
	if !tool.FilesApproval {
		t.Fatal("propose_action is not marked as filing approval requests")
	}
	if _, err := tool.Run(context.Background(), lina, args); !errors.As(err, &userErr) || userErr.Message != "这台设备不允许执行这个动作（actions.not_allowed_on_device，原因 unit_not_allowed）" {
		t.Fatalf("refusal: %v", err)
	}
	p.refusal = nil

	// The tool carries its origin and stops after the limit of its run.
	for i := range 2 {
		if _, err := tool.Run(context.Background(), lina, args); err != nil {
			t.Fatalf("proposal %d: %v", i, err)
		}
	}
	if _, err := tool.Run(context.Background(), lina, args); !errors.As(err, &userErr) {
		t.Fatalf("over the limit: %v", err)
	}
	if len(p.got) != 2 || p.got[0] != origin {
		t.Fatalf("proposals: %+v", p.got)
	}

	// An investigation runs as a synthetic viewer, so the tool must stay open to viewers and not
	// look at the run's role there; the person who started it is only the requester.
	if tool.MinRole != "viewer" {
		t.Fatalf("MinRole %q would hide the tool from investigations", tool.MinRole)
	}
	invOrigin := actions.Origin{Kind: actions.OriginInvestigation, ID: 8, OnBehalfOf: "lina"}
	// An investigation files for the incident it is about, whatever the model wrote.
	investigation := ProposeAction(p, invOrigin, 3, 42)
	if _, err := investigation.Run(context.Background(), auth.User{Username: "picus-investigator", Role: "viewer"}, args); err != nil {
		t.Fatalf("investigation: %v", err)
	}
	if last := p.got[len(p.got)-1]; last != invOrigin {
		t.Fatalf("investigation origin %+v", last)
	}
	if last := p.proposed[len(p.proposed)-1]; last.IncidentID != 42 {
		t.Fatalf("investigation filed for incident %d", last.IncidentID)
	}
}

func TestProposeActionAutoBindsConversationIncidentFallback(t *testing.T) {
	p := &fakeProposer{}
	op := auth.User{ID: 2, Username: "lina", Role: "operator"}
	origin := actions.Origin{Kind: actions.OriginConversation, ID: 55, OnBehalfOf: "lina", OnBehalfOfID: 2, IncidentID: 42}
	tool := ProposeAction(p, origin, 3, 42)
	if !strings.Contains(string(tool.Schema), `"incident_id"`) || !strings.Contains(string(tool.Schema), "#42") {
		t.Fatalf("conversation tool schema should expose incident_id with default hint #42: %s", tool.Schema)
	}
	// Omitting incident_id falls back to the active incident drawer context (#42).
	omitted := json.RawMessage(`{"action":"service.restart","params":{"unit":"nginx"},"device_id":3,"reason":"重启恢复"}`)
	if _, err := tool.Run(context.Background(), op, omitted); err != nil {
		t.Fatalf("propose with omitted incident_id: %v", err)
	}
	if got := p.proposed[0].IncidentID; got != 42 {
		t.Fatalf("fallback incident_id = %d, want 42", got)
	}
	// Explicitly supplying another incident_id overrides the drawer default in a conversation.
	explicit := json.RawMessage(`{"action":"service.restart","params":{"unit":"nginx"},"device_id":3,"reason":"处理另一事件","incident_id":99}`)
	if _, err := tool.Run(context.Background(), op, explicit); err != nil {
		t.Fatalf("propose with explicit incident_id: %v", err)
	}
	if got := p.proposed[1].IncidentID; got != 99 {
		t.Fatalf("explicit incident_id = %d, want 99", got)
	}
}

type fixedProposer struct{ req actions.Request }

func (f fixedProposer) Catalog() []actioncatalog.Action { return actioncatalog.List() }

func (f fixedProposer) ProposeFromAI(context.Context, actions.Proposal, actions.Origin) (actions.Request, bool, error) {
	return f.req, false, nil
}

// The model is told plainly when nobody can approve what it filed, and when its reason was shortened;
// the description says when to propose, that it can, and where the reason's limit is.
func TestProposeActionTellsWhatTheRequestNeeds(t *testing.T) {
	args := json.RawMessage(`{"action":"files.cleanup","params":{"dir":"/data/archive","older_than_days":"7"},"device_id":3,"reason":"用户要求清理"}`)
	op := auth.User{ID: 2, Username: "lina", Role: "operator"}
	origin := actions.Origin{Kind: actions.OriginConversation, ID: 41, OnBehalfOf: "lina", OnBehalfOfID: 2}

	tool := ProposeAction(fixedProposer{actions.Request{ID: 5, Status: "pending"}}, origin, 3, 0)
	for _, want := range []string{"不要说自己没有这个能力", "优先用它提出", "不要先用 ask_user", "当前没有可用的审批人"} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("the description lacks %q", want)
		}
	}
	if !strings.Contains(tool.Brief, "用户要求处置") || !strings.Contains(string(tool.Schema), `"maxLength": 500`) {
		t.Errorf("brief %q / schema %s", tool.Brief, tool.Schema)
	}
	res, err := tool.Run(context.Background(), op, args)
	if err != nil || !strings.Contains(res.Content, `"approver_available":true`) || strings.Contains(res.Content, "没有可用的审批人") || strings.Contains(res.Content, "reason_shortened") {
		t.Fatalf("an ordinary proposal: %s %v", res.Content, err)
	}

	alone := ProposeAction(fixedProposer{actions.Request{ID: 6, Status: "pending", NoApprover: true, ReasonFull: "很长的原因"}}, origin, 3, 0)
	res, err = alone.Run(context.Background(), op, args)
	if err != nil || !strings.Contains(res.Content, `"approver_available":false`) || !strings.Contains(res.Content, "当前没有可用的审批人") ||
		!strings.Contains(res.Summary, "当前没有可用的审批人") || !strings.Contains(res.Content, `"reason_shortened":true`) {
		t.Fatalf("nobody to approve: %s / %s %v", res.Content, res.Summary, err)
	}
	if strings.Contains(res.Content, "reason_full_cut") {
		t.Errorf("a reason within the whole-reason limit is marked cut: %s", res.Content)
	}

	// A reason past what the details keep is not called whole there.
	long, _ := json.Marshal(map[string]any{"action": "files.cleanup", "device_id": 3, "reason": strings.Repeat("长", actions.MaxReasonFull+1)})
	res, err = alone.Run(context.Background(), op, long)
	if err != nil || !strings.Contains(res.Content, `"reason_full_cut":true`) || strings.Contains(res.Content, "全文附在") {
		t.Fatalf("a reason cut in the details too: %s %v", res.Content, err)
	}
}
