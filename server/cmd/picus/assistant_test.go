package main

import (
	"context"
	"encoding/json"
	"testing"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agenttools"
	"picus/internal/auth"
)

type recordingProposer struct {
	proposals []actions.Proposal
	origins   []actions.Origin
}

func (r *recordingProposer) Catalog() []actioncatalog.Action { return actioncatalog.List() }

func (r *recordingProposer) ProposeFromAI(_ context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	r.proposals = append(r.proposals, p)
	r.origins = append(r.origins, o)
	return actions.Request{ID: 101, Status: actions.StatusPending}, false, nil
}

func TestIncidentIDFromPageContext(t *testing.T) {
	for _, tc := range []struct {
		kind, id string
		want     int64
	}{
		{"incident", "42", 42},
		{"incident", " #42 ", 42},
		{"Incident", "7", 7},
		{"service", "42", 0},
		{"device", "42", 0},
		{"incident", "", 0},
		{"incident", "0", 0},
		{"incident", "-3", 0},
		{"incident", "abc", 0},
	} {
		if got := incidentIDFromPageContext(tc.kind, tc.id); got != tc.want {
			t.Errorf("incidentIDFromPageContext(%q, %q) = %d, want %d", tc.kind, tc.id, got, tc.want)
		}
	}
}

func TestAssistantDrawerIncidentPropagatesToProposal(t *testing.T) {
	incidentID := incidentIDFromPageContext("incident", "42")
	origin := actions.Origin{Kind: actions.OriginConversation, ID: 9, OnBehalfOf: "lina", OnBehalfOfID: 2, IncidentID: incidentID}
	proposer := &recordingProposer{}
	tool := agenttools.ProposeAction(proposer, origin, agenttools.MaxActionProposals, origin.IncidentID)
	op := auth.User{ID: 2, Username: "lina", Role: "operator"}
	raw := json.RawMessage(`{"action":"diag.collect","device_id":3,"reason":"检查事件现场"}`)
	if _, err := tool.Run(context.Background(), op, raw); err != nil {
		t.Fatalf("propose_action failed: %v", err)
	}
	if len(proposer.proposals) != 1 || proposer.proposals[0].IncidentID != 42 {
		t.Fatalf("proposals = %+v, want IncidentID 42", proposer.proposals)
	}
	if proposer.origins[0].IncidentID != 42 {
		t.Fatalf("origin = %+v, want IncidentID 42", proposer.origins[0])
	}
}
