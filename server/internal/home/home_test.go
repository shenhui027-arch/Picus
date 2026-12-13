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
	"picus/internal/devices"
	"picus/internal/terminal"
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
		if slices.Contains(filter.Actions, entry.Action) && strings.HasPrefix(entry.Target, filter.TargetPrefix) {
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
			{At: now, Actor: "admin", Action: "postmortem.confirm", Target: "postmortem:2 incident:9"},
		}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	feed := func(role string) (ChangeFeed, string) {
		w := httptest.NewRecorder()
		m.changes(w, httptest.NewRequest("GET", "/api/v1/home/changes", nil), auth.User{ID: 1, Username: "u", Role: role})
		var body ChangeFeed
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body, w.Body.String()
	}
	actionsOf := func(body ChangeFeed) []string {
		var out []string
		for _, item := range body.Items {
			out = append(out, item.Kind+":"+item.Action)
		}
		slices.Sort(out)
		return out
	}

	viewer, raw := feed("viewer")
	if got, want := actionsOf(viewer), []string{"config:postmortem.confirm", "config:workflow.enable", "workflow:"}; !slices.Equal(got, want) {
		t.Errorf("viewer sees %v, want %v", got, want)
	}
	if viewer.Sources[0] != (Source{Name: ChangeAction, State: StateError}) || viewer.Sources[1].State != StateOK || viewer.Sources[2].State != StateOK {
		t.Errorf("sources = %+v, want only the action source failed", viewer.Sources)
	}

	for _, item := range viewer.Items {
		if item.Action == "postmortem.confirm" && (item.ID != 9 || item.PostmortemID != 2) {
			t.Errorf("postmortem change opens %+v, want review 2 of incident 9", item)
		}
	}

	admin, adminRaw := feed("admin")
	if got, want := actionsOf(admin), []string{"config:datasource.update", "config:postmortem.confirm", "config:workflow.enable", "workflow:"}; !slices.Equal(got, want) {
		t.Errorf("admin sees %v, want %v", got, want)
	}
	for _, body := range []string{raw, adminRaw} {
		if strings.Contains(body, "http://secret") {
			t.Errorf("audit detail leaked into the feed: %s", body)
		}
	}
}

// deviceEvents has no Edge events; the feed reads only them from devices.
type deviceEvents struct{}

func (deviceEvents) Devices(context.Context) ([]devices.Device, error) { return nil, nil }

func (deviceEvents) Events(context.Context, int64, time.Time, int) ([]devices.Event, error) {
	return nil, nil
}

type deviceActions struct{ Actions }

func (deviceActions) ExecutedOn(_ context.Context, deviceID int64, _ time.Time, _ int) ([]actions.Request, error) {
	at := time.Now()
	return []actions.Request{{ID: 9, Action: "service.restart", Status: "succeeded", DeviceID: deviceID, DeviceName: "db-01", FinishedAt: &at}}, nil
}

// deviceTerminal answers as the terminal module does: it is handed the caller and decides alone.
type deviceTerminal struct{ Terminal }

func (deviceTerminal) WindowsOn(_ context.Context, user auth.User, deviceID int64, _ time.Time, _ int) ([]terminal.Window, error) {
	if !user.Can("admin") {
		return nil, nil
	}
	return []terminal.Window{{ID: 4, DeviceID: deviceID, DeviceName: "db-01", Username: "alice", Status: "ended", StartsAt: time.Now()}}, nil
}

// A device's feed is the overview's feed narrowed: only what happened to that device, no workflow
// runs, and terminal windows exactly as far as the terminal module shows them to the caller.
func TestDeviceChangesAreNarrowedToTheDevice(t *testing.T) {
	now := time.Now()
	m := New(Deps{
		Actions:  deviceActions{},
		Devices:  deviceEvents{},
		Terminal: deviceTerminal{},
		Audit: fakeAudit{log: []auth.AuditEntry{
			{At: now, Actor: "edge:db-01", Action: "device.enroll", Target: "device/5 db-01 from 10.0.0.5, token use 1 of 1"},
			{At: now, Actor: "edge:db-02", Action: "device.enroll", Target: "device/51 db-02 from 10.0.0.6, token use 1 of 1"},
			{At: now, Actor: "admin", Action: "workflow.enable", Target: "workflow:3"},
		}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	kinds := func(role string) []string {
		var out []string
		for _, item := range m.DeviceChanges(context.Background(), auth.User{ID: 1, Username: "u", Role: role}, 5).Items {
			out = append(out, item.Kind+":"+item.Action+":"+item.Subject)
		}
		slices.Sort(out)
		return out
	}
	if got, want := kinds("viewer"), []string{"action:service.restart:db-01", "config:device.enroll:db-01"}; !slices.Equal(got, want) {
		t.Errorf("viewer sees %v, want %v", got, want)
	}
	if got, want := kinds("admin"), []string{"action:service.restart:db-01", "config:device.enroll:db-01", "terminal:terminal.window:db-01"}; !slices.Equal(got, want) {
		t.Errorf("admin sees %v, want %v", got, want)
	}
}
