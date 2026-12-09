package actions

import (
	"context"
	"testing"

	"picus/internal/incidents"
)

// A request a conversation files without naming an incident is linked to the incident on its
// device when exactly one fits, so the incident's postmortem shows it.
func TestConversationRequestLinksTheIncidentOnItsDevice(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	ctx := context.Background()
	origin := func(id int64) Origin {
		return Origin{Kind: OriginConversation, ID: id, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
	}
	firing := incidents.Incident{ID: 9, Status: incidents.StatusFiring}
	resolved := incidents.Incident{ID: 8, Status: incidents.StatusResolved}

	e.module.incs = fakeIncidents{onHost: []incidents.Incident{firing, resolved}}
	req, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "磁盘"}, origin(1))
	if err != nil || req.IncidentID == nil || *req.IncidentID != 9 {
		t.Fatalf("the one incident still going on is linked: %+v %v", req.IncidentID, err)
	}

	e.module.incs = fakeIncidents{onHost: []incidents.Incident{resolved}}
	req, _, err = e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "刚恢复"}, origin(2))
	if err != nil || req.IncidentID == nil || *req.IncidentID != 8 {
		t.Fatalf("the one incident that just ended is linked: %+v %v", req.IncidentID, err)
	}

	two := incidents.Incident{ID: 7, Status: incidents.StatusFiring}
	e.module.incs = fakeIncidents{onHost: []incidents.Incident{firing, two}}
	req, _, err = e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "两个"}, origin(3))
	if err != nil || req.IncidentID != nil {
		t.Fatalf("two candidates leave it unlinked: %+v %v", req.IncidentID, err)
	}

	// An investigation names its incident itself; nothing is guessed for it.
	e.module.incs = fakeIncidents{onHost: []incidents.Incident{firing}}
	req, _, err = e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "调查"}, Origin{Kind: OriginInvestigation, ID: 4})
	if err != nil || req.IncidentID != nil {
		t.Fatalf("an investigation's request is not linked by guess: %+v %v", req.IncidentID, err)
	}
}
