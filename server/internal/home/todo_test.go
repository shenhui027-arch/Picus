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
}

func (f todoFixture) Awaiting(context.Context, auth.User, int) ([]actions.Request, int, error) {
	return nil, f.waiting, nil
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
