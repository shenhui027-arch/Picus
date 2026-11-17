package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

type fakeProposer struct {
	got     []actions.Origin
	refusal error
}

func (f *fakeProposer) Catalog() []actioncatalog.Action { return actioncatalog.List() }

func (f *fakeProposer) ProposeFromAI(_ context.Context, _ actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	if f.refusal != nil {
		return actions.Request{}, false, f.refusal
	}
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
	viewerTool := ProposeAction(p, actions.Origin{Kind: actions.OriginConversation, ID: 1, OnBehalfOf: "guest", OnBehalfOfID: 5}, 3)
	if _, err := viewerTool.Run(context.Background(), auth.User{ID: 5, Username: "guest", Role: "viewer"}, args); !errors.As(err, &userErr) || len(p.got) != 0 {
		t.Fatalf("viewer: %v %+v", err, p.got)
	}

	// A refusal reaches the model as something it can read, and does not count.
	p.refusal = &actions.Error{Status: http.StatusBadRequest, Code: "not_allowed_on_device", Message: "这台设备不允许执行这个动作", Reason: "unit_not_allowed"}
	tool := ProposeAction(p, origin, 2)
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
	investigation := ProposeAction(p, invOrigin, 3)
	if _, err := investigation.Run(context.Background(), auth.User{Username: "picus-investigator", Role: "viewer"}, args); err != nil {
		t.Fatalf("investigation: %v", err)
	}
	if last := p.got[len(p.got)-1]; last != invOrigin {
		t.Fatalf("investigation origin %+v", last)
	}
}
