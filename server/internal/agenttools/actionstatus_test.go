package agenttools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"picus/internal/actions"
	"picus/internal/auth"
)

type fakeActionReader struct{ items []actions.Request }

func (f fakeActionReader) Request(_ context.Context, id int64) (actions.Request, error) {
	for _, r := range f.items {
		if r.ID == id {
			return r, nil
		}
	}
	return actions.Request{}, actions.ErrNotFound
}

func (f fakeActionReader) ForOrigin(_ context.Context, kind string, id int64, limit int) ([]actions.Request, error) {
	var out []actions.Request
	for _, r := range f.items {
		if r.OriginKind == kind && r.OriginID != nil && *r.OriginID == id && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f fakeActionReader) ForIncident(_ context.Context, incidentID int64) ([]actions.Request, error) {
	var out []actions.Request
	for _, r := range f.items {
		if r.IncidentID != nil && *r.IncidentID == incidentID {
			out = append(out, r)
		}
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

// The model can read what became of the actions proposed where it runs, each outcome told apart, and
// nothing of other conversations; output is cut to its end.
func TestActionStatusTool(t *testing.T) {
	at := func(m int) time.Time { return testNow.Add(time.Duration(m) * time.Minute) }
	conv := func(id int64) *int64 { return ptr(id) }
	reader := fakeActionReader{items: []actions.Request{
		{ID: 1, Action: "service.restart", DeviceName: "web-1", OriginKind: actions.OriginConversation, OriginID: conv(41), Status: actions.StatusSucceeded,
			ExitCode: ptr(0), Output: strings.Repeat("x", 5000) + "restarted ok", CreatedAt: at(1)},
		{ID: 2, Action: "files.cleanup", DeviceName: "web-1", OriginKind: actions.OriginConversation, OriginID: conv(41), Status: actions.StatusFailed,
			ErrorCode: "timeout", ExitCode: ptr(-1), CreatedAt: at(2)},
		{ID: 3, Action: "diag.collect", DeviceName: "db-1", OriginKind: actions.OriginConversation, OriginID: conv(41), Status: actions.StatusFailed,
			ErrorCode: "device_offline", CreatedAt: at(3)},
		{ID: 4, Action: "diag.collect", OriginKind: actions.OriginConversation, OriginID: conv(99), Status: actions.StatusSucceeded, CreatedAt: at(4)},
		{ID: 5, Action: "service.restart", OriginKind: actions.OriginInvestigation, OriginID: conv(7), IncidentID: ptr(int64(30)), Status: actions.StatusPending, CreatedAt: at(5)},
		{ID: 6, Action: "files.cleanup", IncidentID: ptr(int64(30)), Status: actions.StatusRunning, CreatedAt: at(6)},
	}}
	operator := auth.User{Username: "op", Role: "operator"}
	run := func(origin actions.Origin, incident int64, user auth.User, args string) (string, string, error) {
		tool := ActionStatus(reader, origin, incident)
		if !tool.ReadOnly {
			t.Fatal("get_action_status is not read-only")
		}
		res, err := tool.Run(context.Background(), user, json.RawMessage(args))
		return res.Content, res.Summary, err
	}
	chat := actions.Origin{Kind: actions.OriginConversation, ID: 41}

	one, summary, err := run(chat, 0, operator, `{"action_id":1}`)
	if err != nil || !strings.Contains(one, "restarted ok") || strings.Contains(one, strings.Repeat("x", 3000)) || !strings.Contains(one, `"output_cut":true`) || summary != "#1 执行成功" {
		t.Fatalf("one: %s %q %v", one, summary, err)
	}
	for id, want := range map[string]string{"2": "执行超时", "3": "设备离线，没有执行"} {
		got, _, err := run(chat, 0, operator, `{"action_id":`+id+`}`)
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("#%s: %s %v", id, got, err)
		}
	}
	if _, _, err := run(chat, 0, operator, `{"action_id":4}`); err == nil || !strings.Contains(err.Error(), "不是本对话提出的") {
		t.Errorf("another conversation's action was read: %v", err)
	}
	if _, _, err := run(chat, 0, operator, `{"action_id":404}`); err == nil {
		t.Error("a missing action was read")
	}
	list, summary, err := run(chat, 0, operator, `{"limit":2}`)
	if err != nil || strings.Count(list, `"id":`) != 2 || !strings.HasPrefix(summary, "2 张审批单") {
		t.Fatalf("list: %s %q %v", list, summary, err)
	}
	// Below operator, no output.
	if got, _, _ := run(chat, 0, auth.User{Username: "v", Role: "viewer"}, `{"action_id":1}`); strings.Contains(got, "restarted ok") {
		t.Errorf("a viewer read the output: %s", got)
	}
	// An investigation sees its own and its incident's, newest first.
	got, _, err := run(actions.Origin{Kind: actions.OriginInvestigation, ID: 7}, 30, operator, `{}`)
	if err != nil || !strings.Contains(got, `"id":6`) || !strings.Contains(got, `"id":5`) || strings.Index(got, `"id":6`) > strings.Index(got, `"id":5`) || strings.Contains(got, `"id":1,`) {
		t.Fatalf("investigation: %s %v", got, err)
	}
	if empty, summary, _ := run(actions.Origin{Kind: actions.OriginConversation, ID: 5}, 0, operator, `{}`); summary != "没有处置动作" || !strings.Contains(empty, "还没有提出过") {
		t.Errorf("none: %s %q", empty, summary)
	}
}
