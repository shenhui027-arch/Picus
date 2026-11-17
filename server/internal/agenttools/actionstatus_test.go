package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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

// RecentForIncident reads as the store does: newest first, no terminal windows, no output.
func (f fakeActionReader) RecentForIncident(_ context.Context, incidentID int64, limit int) ([]actions.Request, error) {
	var out []actions.Request
	for _, r := range f.items {
		if r.IncidentID != nil && *r.IncidentID == incidentID && r.Action != actions.ActionTerminal {
			r.Output = ""
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(x, y actions.Request) int { return y.CreatedAt.Compare(x.CreatedAt) })
	return out[:min(len(out), limit)], nil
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

// An investigation runs as a stand-in user whose steps any viewer may read, and it reads what others
// filed for its incident: it gets status, reason and exit code, never output or error text, of its
// own requests or of anyone else's, however it asks.
func TestActionStatusGivesAnInvestigationNoOutput(t *testing.T) {
	at := func(m int) time.Time { return testNow.Add(time.Duration(m) * time.Minute) }
	incident := ptr(int64(30))
	reader := fakeActionReader{items: []actions.Request{
		{ID: 1, Action: "diag.collect", OriginKind: actions.OriginInvestigation, OriginID: ptr(int64(7)), IncidentID: incident,
			Status: actions.StatusSucceeded, ExitCode: ptr(0), Output: "own-run-output", CreatedAt: at(1)},
		{ID: 2, Action: "service.restart", OriginKind: actions.OriginConversation, OriginID: ptr(int64(41)), IncidentID: incident,
			Status: actions.StatusFailed, ErrorCode: "exit_nonzero", ExitCode: ptr(3), Output: "someone-elses-output", ErrorText: "someone-elses-error", CreatedAt: at(2)},
	}}
	// However high the user it runs as.
	for _, user := range []auth.User{{Username: "investigator", Role: "viewer"}, {Username: "admin", Role: "admin"}} {
		tool := ActionStatus(reader, actions.Origin{Kind: actions.OriginInvestigation, ID: 7}, 30)
		if strings.Contains(tool.Description, "输出的末尾") {
			t.Errorf("the description promises output: %s", tool.Description)
		}
		for _, args := range []string{`{"action_id":1}`, `{"action_id":2}`, `{}`} {
			res, err := tool.Run(context.Background(), user, json.RawMessage(args))
			if err != nil {
				t.Fatalf("%s %s: %v", user.Role, args, err)
			}
			if strings.Contains(res.Content, "-output") || strings.Contains(res.Content, "-error") || strings.Contains(res.Content, `"output_cut"`) {
				t.Errorf("%s %s: output read: %s", user.Role, args, res.Content)
			}
		}
		got, _ := tool.Run(context.Background(), user, json.RawMessage(`{"action_id":2}`))
		if !strings.Contains(got.Content, `"exit_code":3`) || !strings.Contains(got.Content, "非零退出码") {
			t.Errorf("status lost with the output: %s", got.Content)
		}
	}
}

// The incident's latest requests are the ones listed, however many it has.
func TestActionStatusListsTheLatestOfABusyIncident(t *testing.T) {
	var items []actions.Request
	for i := 1; i <= 150; i++ {
		items = append(items, actions.Request{ID: int64(i), Action: "diag.collect", IncidentID: ptr(int64(30)),
			Status: actions.StatusSucceeded, CreatedAt: testNow.Add(time.Duration(i) * time.Minute)})
	}
	tool := ActionStatus(fakeActionReader{items: items}, actions.Origin{Kind: actions.OriginInvestigation, ID: 7}, 30)
	res, err := tool.Run(context.Background(), auth.User{Role: "operator"}, json.RawMessage(`{"limit":3}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{150, 149, 148} {
		if !strings.Contains(res.Content, fmt.Sprintf(`"id":%d,`, id)) {
			t.Errorf("#%d missing: %s", id, res.Content)
		}
	}
	if strings.Count(res.Content, `"id":`) != 3 {
		t.Errorf("listed: %s", res.Content)
	}
}
