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
