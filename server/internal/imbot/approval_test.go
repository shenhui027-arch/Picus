package imbot

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/secrets"
	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

// runTests gives this package its own database so packages can test in parallel.
func runTests(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // tests that need it skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_imbot"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

type oneDevice struct{}

func (oneDevice) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{{ID: 3, Name: "host-3"}}, nil
}
func (oneDevice) Call(context.Context, int64, string, any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

type noIncidents struct{}

func (noIncidents) Incident(context.Context, int64) (incidents.Incident, error) {
	return incidents.Incident{}, incidents.ErrNotFound
}
func (noIncidents) Act(context.Context, int64, string, auth.User) error { return incidents.ErrNotFound }

// The person a request was filed for cannot approve it from IM either: the bot goes through the
// approval gate of the actions module, as whoever the platform says pressed the button.
func TestRequesterCannotApproveFromIM(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var linaID, wangID int64
	for name, id := range map[string]*int64{"lina": &linaID, "wang": &wangID} {
		if err := testPool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', 'operator') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
		if _, err := testPool.Exec(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, user_id) VALUES ('feishu', $1, $2)`, "ou_"+name, *id); err != nil {
			t.Fatal(err)
		}
	}
	approvals := actions.New(testPool, jobs.New(testPool, log), oneDevice{}, noIncidents{}, log)
	box, err := secrets.New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	bot := New(testPool, box, Deps{Users: auth.NewService(testPool), Incidents: noIncidents{}, Approvals: approvals}, log)
	req, _, err := approvals.ProposeFromAI(ctx, actions.Proposal{Action: "diag.collect", DeviceID: 3, Reason: "check"},
		actions.Origin{Kind: actions.OriginConversation, ID: 1, OnBehalfOf: "lina", OnBehalfOfID: linaID})
	if err != nil {
		t.Fatal(err)
	}
	press := func(imUser string) string {
		bot.action(ctx, inAction{Platform: Feishu, UserID: imUser, Token: "approval:" + itoa(req.ID) + ":approve"})
		got, err := approvals.Request(ctx, req.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status
	}
	if status := press("ou_stranger"); status != actions.StatusPending {
		t.Fatalf("an unbound person changed the request to %q", status)
	}
	if status := press("ou_lina"); status != actions.StatusPending {
		t.Fatalf("the requester changed her own request to %q", status)
	}
	if status := press("ou_wang"); status != actions.StatusApproved {
		t.Fatalf("another operator's approval left the request %q", status)
	}
	var source string
	if err := testPool.QueryRow(ctx, `SELECT source FROM audit_log WHERE action = 'action.approve'`).Scan(&source); err != nil || source != "im:feishu:ou_wang" {
		t.Fatalf("audit source %q, %v", source, err)
	}
}

func itoa(n int64) string {
	data, _ := json.Marshal(n)
	return string(data)
}

// An account whose password an administrator reset is refused in IM just as in the console, until
// its owner changes the password there: card buttons do nothing and it is sent no more cards.
func TestResetAccountCannotApproveFromIM(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ids := map[string]int64{}
	for _, name := range []string{"qian", "zhao", "boss"} {
		role := "operator"
		if name == "boss" {
			role = "admin"
		}
		var id int64
		if err := testPool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ($1, 'x', $2) RETURNING id`, name, role).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
		if _, err := testPool.Exec(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, user_id) VALUES ('feishu', $1, $2)`, "ou_"+name, id); err != nil {
			t.Fatal(err)
		}
	}
	users := auth.NewService(testPool)
	if err := users.ResetPassword(ctx, auth.User{ID: ids["boss"], Username: "boss", Role: "admin"}, ids["zhao"], "set-by-admin"); err != nil {
		t.Fatal(err)
	}
	approvals := actions.New(testPool, jobs.New(testPool, log), oneDevice{}, noIncidents{}, log)
	box, err := secrets.New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	bot := New(testPool, box, Deps{Users: users, Incidents: noIncidents{}, Approvals: approvals}, log)
	req, _, err := approvals.ProposeFromAI(ctx, actions.Proposal{Action: "diag.collect", DeviceID: 3, Reason: "check"},
		actions.Origin{Kind: actions.OriginConversation, ID: 2, OnBehalfOf: "qian", OnBehalfOfID: ids["qian"]})
	if err != nil {
		t.Fatal(err)
	}
	result := bot.action(ctx, inAction{Platform: Feishu, UserID: "ou_zhao", Token: "approval:" + itoa(req.ID) + ":approve"})
	if want := text(bot.language(Feishu), "password_change_required"); result.Toast != want {
		t.Fatalf("toast %q, want %q", result.Toast, want)
	}
	if got, err := approvals.Request(ctx, req.ID); err != nil || got.Status != actions.StatusPending {
		t.Fatalf("request after a reset account pressed approve: %+v, %v", got, err)
	}
	// Cards only go to platforms that are switched on; no message is sent here.
	bot.mu.Lock()
	bot.running[Feishu] = &running{cfg: config{Platform: Feishu, Enabled: true}}
	bot.mu.Unlock()
	bindings, err := bot.validBindings(ctx, Feishu)
	bot.mu.Lock()
	delete(bot.running, Feishu)
	bot.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	recipients := map[int64]bool{}
	for _, b := range bindings {
		recipients[b.user.ID] = true
	}
	if recipients[ids["zhao"]] || !recipients[ids["qian"]] {
		t.Fatalf("card recipients %v, want qian and not zhao", recipients)
	}

	// Once the owner picks a password, the bot answers to them again.
	token, user, err := users.Login(ctx, "zhao", "set-by-admin", "10.0.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if err := users.ChangePassword(ctx, user, token, "set-by-admin", "chosen-by-zhao"); err != nil {
		t.Fatal(err)
	}
	bot.action(ctx, inAction{Platform: Feishu, UserID: "ou_zhao", Token: "approval:" + itoa(req.ID) + ":approve"})
	if got, err := approvals.Request(ctx, req.ID); err != nil || got.Status != actions.StatusApproved {
		t.Fatalf("request after the password change: %+v, %v", got, err)
	}
}
