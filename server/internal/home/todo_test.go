package home

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/inspections"
	"picus/internal/terminal"
)

type todoFixture struct {
	Actions
	Incidents
	Inspections
	Terminal
	waiting int
	items   []actions.Request
}

func (f todoFixture) Awaiting(context.Context, auth.User, int) ([]actions.Request, int, error) {
	return f.items, f.waiting, nil
}

func (f todoFixture) Executed(context.Context, time.Time, int) ([]actions.Request, error) {
	return f.items, nil
}

func (todoFixture) Turned(context.Context, auth.User, time.Time, int) ([]actions.Request, error) {
	return []actions.Request{{ID: 1, Status: TodoRejected}, {ID: 2, Status: TodoExpired}}, nil
}

func (todoFixture) Search(context.Context, incidents.Query, int) ([]incidents.Incident, int, error) {
	return nil, 0, nil
}

func (todoFixture) Failing(context.Context, int) ([]inspections.Task, int, error) {
	return nil, 0, nil
}

func (todoFixture) OpenWindows(context.Context, auth.User) ([]terminal.Window, error) {
	return nil, nil
}

func TestTodoCountsTurnedRequestsAsNotifications(t *testing.T) {
	for _, waiting := range []int{0, 9} {
		fixture := todoFixture{waiting: waiting}
		m := New(Deps{Actions: fixture, Incidents: fixture, Inspections: fixture, Terminal: fixture},
			slog.New(slog.NewTextHandler(io.Discard, nil)))
		w := httptest.NewRecorder()
		m.todo(w, httptest.NewRequest(http.MethodGet, "/api/v1/home/todo", nil), auth.User{ID: 1, Username: "u", Role: "operator"})

		var got todoResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || got.ActionableTotal != waiting || got.NotificationTotal != 2 ||
			len(got.Items) != 2 || got.Items[0].Kind != TodoRejected || got.Items[1].Kind != TodoExpired {
			t.Fatalf("with %d approvals: status %d, response %+v", waiting, w.Code, got)
		}
	}
}

func TestManagedApprovalInHomePanels(t *testing.T) {
	user := auth.User{ID: 1, Username: "operator", Role: "operator"}
	now := time.Now().UTC().Truncate(time.Second)
	req := actions.Request{ID: 7, Source: actions.SourceManaged, Action: "managed.alertmanager", DeviceName: "monitor-01", CreatedAt: now}
	fixture := todoFixture{waiting: 1, items: []actions.Request{req}}
	m := New(Deps{Actions: fixture, Incidents: fixture, Inspections: fixture, Terminal: fixture, Audit: fakeAudit{}, Workflows: fakeWorkflows{}},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	w := httptest.NewRecorder()
	m.todo(w, httptest.NewRequest(http.MethodGet, "/api/v1/home/todo", nil), user)
	var got todoResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ActionableTotal != 1 || len(got.Items) == 0 || got.Items[0].ID != req.ID || got.Items[0].Until != nil {
		t.Fatalf("managed approval to-do: %+v", got)
	}
	// An applied delivery still appears as an approval at the time it was decided.
	fixture.items[0].Status, fixture.items[0].DecidedBy, fixture.items[0].DecidedAt = actions.StatusSucceeded, user.Username, &now
	for _, c := range m.feed(t.Context(), user, 0).Items {
		if c.Kind == ChangeAction && c.ID == req.ID && c.Status == actions.StatusApproved && c.Actor == user.Username && c.At.Equal(now) {
			return
		}
	}
	t.Fatal("managed approval decision missing from recent changes")
}
