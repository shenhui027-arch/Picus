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
	got     []actions.Proposal
	refusal error
}

func (f *fakeProposer) Catalog() []actioncatalog.Action { return actioncatalog.List() }

func (f *fakeProposer) ProposeFromAI(_ context.Context, p actions.Proposal) (actions.Request, error) {
	if f.refusal != nil {
		return actions.Request{}, f.refusal
	}
	f.got = append(f.got, p)
	return actions.Request{ID: 7, Status: "pending"}, nil
}

func TestProposeActionOnlyFilesARequest(t *testing.T) {
	args := json.RawMessage(`{"action":"service.restart","params":{"unit":"nginx"},"device_id":3,"reason":"内存持续上涨","incident_id":9}`)
	p := &fakeProposer{}
	tool := ProposeAction(p)

	// An automatic investigation has no person behind it.
	if _, err := tool.Run(context.Background(), auth.User{Username: "picus-investigator", Role: "viewer"}, args); err != nil {
		t.Fatal(err)
	}
	// In a conversation the request belongs to the person who asked, so they cannot approve it themselves.
	if _, err := tool.Run(context.Background(), auth.User{ID: 2, Username: "lina", Role: "operator"}, args); err != nil {
		t.Fatal(err)
	}
	if len(p.got) != 2 || p.got[0].OnBehalfOf != "" || p.got[1].OnBehalfOf != "lina" || p.got[1].DeviceID != 3 || p.got[1].IncidentID != 9 {
		t.Fatalf("proposals: %+v", p.got)
	}

	// A signed-in viewer may not start actions through the AI either.
	var userErr *agent.UserError
	if _, err := tool.Run(context.Background(), auth.User{ID: 5, Username: "guest", Role: "viewer"}, args); !errors.As(err, &userErr) {
		t.Fatalf("viewer: %v", err)
	}
	if len(p.got) != 2 {
		t.Fatalf("viewer's proposal was filed: %+v", p.got)
	}

	// A refusal reaches the model as something it can read.
	p.refusal = &actions.Error{Status: http.StatusBadRequest, Code: "device_not_found", Message: "设备不存在"}
	if _, err := tool.Run(context.Background(), auth.User{ID: 2, Username: "lina", Role: "operator"}, args); !errors.As(err, &userErr) || userErr.Message != "设备不存在" {
		t.Fatalf("refusal: %v", err)
	}
}
