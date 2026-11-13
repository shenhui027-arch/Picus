package home

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/workflows"
)

type fakeActions struct{ Actions }

func (fakeActions) Executed(context.Context, time.Time, int) ([]actions.Request, error) {
	return nil, errors.New("database is away")
}

type fakeWorkflows struct{}

func (fakeWorkflows) RecentRuns(context.Context, time.Time, int) ([]workflows.Run, error) {
	return []workflows.Run{{ID: 7, WorkflowID: 3, WorkflowName: "重启后验证", Status: "succeeded", CreatedAt: time.Now()}}, nil
}

// fakeAudit holds the whole log and answers the way the real one does: only the actions asked for.
type fakeAudit struct{ log []auth.AuditEntry }

func (f fakeAudit) AuditLog(_ context.Context, filter auth.AuditFilter) ([]auth.AuditEntry, int, error) {
	var out []auth.AuditEntry
	for _, entry := range f.log {
		if slices.Contains(filter.Actions, entry.Action) {
			out = append(out, entry)
		}
	}
	return out, len(out), nil
}

func (fakeAudit) Users(context.Context) ([]auth.UserRow, error) { return nil, nil }

// The audit log is admin-only. The feed may show a caller only the changes whose object their role
// can read elsewhere, and one failing source must not take the others down with it.
func TestChangesAreCutToTheCallersRoleAndSurviveAFailedSource(t *testing.T) {
	now := time.Now()
	m := New(Deps{
		Actions:   fakeActions{},
		Workflows: fakeWorkflows{},
		Audit: fakeAudit{log: []auth.AuditEntry{
			{At: now, Actor: "admin", Action: "datasource.update", Target: "Prometheus", Detail: json.RawMessage(`{"url":"http://secret"}`)},
			{At: now, Actor: "admin", Action: "workflow.enable", Target: "workflow:3"},
			{At: now, Actor: "admin", Action: "login", Target: ""},
		}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	feed := func(role string) (changesResponse, string) {
		w := httptest.NewRecorder()
		m.changes(w, httptest.NewRequest("GET", "/api/v1/home/changes", nil), auth.User{ID: 1, Username: "u", Role: role})
		var body changesResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body, w.Body.String()
	}
	actionsOf := func(body changesResponse) []string {
		var out []string
		for _, item := range body.Items {
			out = append(out, item.Kind+":"+item.Action)
		}
		slices.Sort(out)
		return out
	}

	viewer, raw := feed("viewer")
	if got, want := actionsOf(viewer), []string{"config:workflow.enable", "workflow:"}; !slices.Equal(got, want) {
		t.Errorf("viewer sees %v, want %v", got, want)
	}
	if viewer.Sources[0] != (Source{Name: ChangeAction, State: StateError}) || viewer.Sources[1].State != StateOK || viewer.Sources[2].State != StateOK {
		t.Errorf("sources = %+v, want only the action source failed", viewer.Sources)
	}

	admin, adminRaw := feed("admin")
	if got, want := actionsOf(admin), []string{"config:datasource.update", "config:workflow.enable", "workflow:"}; !slices.Equal(got, want) {
		t.Errorf("admin sees %v, want %v", got, want)
	}
	for _, body := range []string{raw, adminRaw} {
		if strings.Contains(body, "http://secret") {
			t.Errorf("audit detail leaked into the feed: %s", body)
		}
	}
}
