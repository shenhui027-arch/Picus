package changeskill

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/config"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/skills"
	"picus/internal/store"
)

// fakeModels uses the shared restart fixture's prose as the scripted model's response.
type fakeModels struct{ plan Plan }

func (f fakeModels) Default(context.Context, string) (llm.Client, llm.Model, error) {
	data, _ := json.Marshal(PlanText{Name: f.plan.Name, Title: f.plan.Title, Description: f.plan.Description, Summary: f.plan.Summary})
	return llmtest.NewScripted(llmtest.Tools(llmtest.Call("", ProposeTool, string(data)))), llm.Model{Name: "fake"}, nil
}

type brokenProposal struct{ reply llmtest.Step }

func (m brokenProposal) Default(context.Context, string) (llm.Client, llm.Model, error) {
	return llmtest.NewScripted(m.reply), llm.Model{Name: "fake"}, nil
}

type noModels struct{}

func (noModels) Default(context.Context, string) (llm.Client, llm.Model, error) {
	return nil, llm.Model{}, llm.ErrNoModel
}

// fakeLibrary records installs; taken names are refused like a skill not from a change.
type fakeLibrary struct {
	mu        sync.Mutex
	installed map[string]map[string][]byte
	taken     map[string]bool
}

func (l *fakeLibrary) CheckPackage(string, map[string][]byte) []skills.Finding { return nil }

func (l *fakeLibrary) InstallFromChange(_ context.Context, _ auth.User, name string, files map[string][]byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.taken[name] {
		return ErrNameTaken
	}
	if l.installed == nil {
		l.installed = map[string]map[string][]byte{}
	}
	l.installed[name] = files
	return nil
}

type fixture struct {
	ctx                     context.Context
	pool                    *pgxpool.Pool
	changes                 *changes.Module
	library                 *fakeLibrary
	author, admin, operator auth.User
	changeID, openChangeID  int64
}

// newFixture creates a database with three users, a closed NGINX change with the timeline() events
// and an open one. Skips without PICUS_TEST_DATABASE_URL.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	in, _ := timeline()
	return newFixtureWithEvidence(t, in)
}

func newFixtureWithEvidence(t *testing.T, in DenoiseInput) *fixture {
	t.Helper()
	dsn := os.Getenv("PICUS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	link, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	adminConn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { adminConn.Close(ctx) })
	name := "picus_test_changeskill_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = adminConn.Exec(ctx, "DROP DATABASE "+quoted+" WITH (FORCE)") })
	link.Path = "/" + name
	pool, err := store.Open(ctx, link.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := &fixture{ctx: ctx, pool: pool, changes: changes.New(pool, changes.Options{}), library: &fakeLibrary{},
		author: auth.User{Username: "author", Role: "admin"}, admin: auth.User{Username: "reviewer", Role: "admin"},
		operator: auth.User{Username: "operator", Role: "operator"}}
	for _, u := range []*auth.User{&f.author, &f.admin, &f.operator} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, role, password_hash)
			VALUES ($1, $1, $2, 'unused') RETURNING id`, u.Username, u.Role).Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
	}
	t0 := in.SessionStarts[101]
	rec, err := f.changes.Create(ctx, f.author.ID, f.author.Username,
		changes.NewRecord{Title: "NGINX 升级", Component: "nginx", FromVersion: "1.26.2", ToVersion: "1.26.3"})
	if err != nil {
		t.Fatal(err)
	}
	f.changeID = rec.ID
	if _, err := pool.Exec(ctx, `INSERT INTO terminal_windows
		(request_id, device_id, device_name, username, user_id, starts_at, expires_at, change_id)
		VALUES (1, 11, 'edge-one', $1, $2, $3, $3::timestamptz + interval '1 hour', $4),
			(2, 12, 'edge-two', $1, $2, $3, $3::timestamptz + interval '1 hour', $4)`, f.author.Username, f.author.ID, t0, rec.ID); err != nil {
		t.Fatal(err)
	}
	for id, window := range map[int64]int64{101: 1, 201: 2, 202: 2} {
		if _, err := pool.Exec(ctx, `INSERT INTO terminal_sessions
			(id, request_id, device_id, username, user_id, cols, rows, max_seconds, status, started_at)
			OVERRIDING SYSTEM VALUE VALUES ($1, $2, $3, $4, $5, 80, 24, 3600, 'ended', $6)`,
			id, window, 10+window, f.author.Username, f.author.ID, in.SessionStarts[id]); err != nil {
			t.Fatal(err)
		}
	}
	// One Append per session, in timeline order, so the event ids are those of timeline().
	for _, session := range []int64{101, 201, 202} {
		var batch []changes.Event
		var window, device int64
		for _, e := range in.Events {
			if e.SessionID == session {
				batch, window, device = append(batch, e), e.WindowID, e.DeviceID
			}
		}
		if err := f.changes.Append(ctx, rec.ID, window, session, device, batch); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := pool.Query(ctx, `SELECT id, command FROM change_events WHERE change_id = $1 ORDER BY id`, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID      int64
		Command string
	}])
	if err != nil || len(stored) != len(in.Events) {
		t.Fatalf("stored %d events, %v", len(stored), err)
	}
	for i, e := range in.Events {
		if stored[i].ID != e.ID || stored[i].Command != e.Command {
			t.Fatalf("event %d stored as %+v", e.ID, stored[i])
		}
	}
	if _, err := f.changes.CloseRecord(ctx, rec.ID, f.author.ID, f.author.Username, false,
		changes.Close{Outcome: changes.OutcomeSuccess, Note: "升级完成"}); err != nil {
		t.Fatal(err)
	}
	open, err := f.changes.Create(ctx, f.author.ID, f.author.Username, changes.NewRecord{Title: "仍在进行", Component: "nginx"})
	if err != nil {
		t.Fatal(err)
	}
	f.openChangeID = open.ID
	return f
}

func (f *fixture) module(models Models, opts Options) *Module {
	return New(f.pool, f.changes, models, f.library, opts)
}

func TestExtract(t *testing.T) {
	f := newFixture(t)
	m := f.module(fakeModels{restartPlan()}, Options{})
	draft, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if draft.Status != StatusDraft || draft.Revision != 1 || draft.SkillName != "nginx-restart" || !draft.Executable ||
		draft.ContentDigest == "" || draft.Model != "fake" || len(draft.Evidence.Steps) == 0 || len(draft.Files) != 4 {
		t.Fatalf("draft %+v", draft.Summary)
	}
	if draft.ExpiresAt == nil || draft.ExpiresAt.Sub(draft.UpdatedAt) != 30*24*time.Hour {
		t.Errorf("expires %v", draft.ExpiresAt)
	}
	// A second extraction of the same name is the next revision.
	again, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if err != nil || again.Revision != 2 {
		t.Fatalf("revision %d, %v", again.Revision, err)
	}
	if _, err := m.Extract(f.ctx, f.author, f.openChangeID, ExtractRequest{}); !errors.Is(err, ErrChangeOpen) {
		t.Errorf("open change: %v", err)
	}
	if _, err := m.Extract(f.ctx, f.author, f.changeID+1000, ExtractRequest{}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("missing change: %v", err)
	}
	if _, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{Component: "oracle"}); !errors.Is(err, ErrNoComponent) {
		t.Errorf("unknown component: %v", err)
	}
}

func TestExtractFallsBackWhenModelFails(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name   string
		models Models
	}{
		{"no model", noModels{}},
		{"model service error", brokenProposal{llmtest.Fail(errors.New("model unavailable"))}},
		{"invalid proposal", brokenProposal{llmtest.Text("无法生成说明")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := f.module(tc.models, Options{})
			draft, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if draft.Status != StatusDraft || draft.SkillName != "nginx-upgrade" || !draft.Executable ||
				draft.ContentDigest == "" || !slices.ContainsFunc(draft.Plan.OpenQuestions, func(q string) bool {
				return strings.Contains(q, "模型未给出说明文字")
			}) {
				t.Fatalf("fallback draft: %+v, questions %v", draft.Summary, draft.Plan.OpenQuestions)
			}
			stored, err := m.Get(f.ctx, f.author, draft.ID)
			if err != nil || stored.ContentDigest != draft.ContentDigest || !slices.Equal(stored.Plan.OpenQuestions, draft.Plan.OpenQuestions) {
				t.Fatalf("stored draft: %+v, %v", stored.Summary, err)
			}
		})
	}
}

func TestReviewerSuppliesConfigEdits(t *testing.T) {
	in, _ := timeline()
	in.Events[11].Command = "sed -i 's/^worker_processes .*/worker_processes 4;/' /etc/nginx/nginx.conf"
	f := newFixtureWithEvidence(t, in)
	m := f.module(fakeModels{restartPlan()}, Options{})
	draft, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if err != nil || draft.Executable || len(draft.Plan.ConfigEdits) != 0 {
		t.Fatalf("unreviewed configuration draft: %v %v", draft.Executable, err)
	}
	i := slices.IndexFunc(draft.Plan.Steps, func(s PlanStep) bool { return s.Action == "config.apply" })
	if i < 0 {
		t.Fatal("configuration edit missing from the draft")
	}
	id := draft.Plan.Steps[i].ID
	candidate := draft.Plan
	// Each role repeats the edit: the reviewer supplies it for every config.apply step.
	candidate.ConfigEdits = map[string]ConfigEdit{}
	for _, s := range draft.Plan.Steps {
		if s.Action == "config.apply" {
			candidate.ConfigEdits[s.ID] = ConfigEdit{File: "nginx.conf", Format: "nginx", Fields: `{"worker_processes":"4"}`}
		}
	}
	for _, user := range []auth.User{f.author, f.operator} {
		if _, err := m.Update(f.ctx, user, draft.ID, candidate, nil); !errors.Is(err, ErrNotEditor) {
			t.Fatalf("configuration edit by %s: %v", user.Username, err)
		}
	}
	broaderEdit := candidate
	broaderEdit.Description = "不同的描述"
	if _, err := m.Update(f.ctx, f.admin, draft.ID, broaderEdit, nil); !errors.Is(err, ErrNotEditor) {
		t.Fatalf("reviewer edited the rest of the plan: %v", err)
	}
	reviewed, err := m.Update(f.ctx, f.admin, draft.ID, candidate, nil)
	if err != nil || !reviewed.Executable || reviewed.ContentDigest == draft.ContentDigest {
		t.Fatalf("accepted review did not freeze the edit: %+v, %v", reviewed.Findings, err)
	}
	if _, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: draft.ContentDigest}); !errors.Is(err, ErrDigestChanged) {
		t.Fatalf("publication with stale digest: %v", err)
	}
	published, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: reviewed.ContentDigest})
	if err != nil || !published.Executable || published.Plan.ConfigEdits[id] != candidate.ConfigEdits[id] {
		t.Fatalf("published configuration edit: %+v, %v", published.Plan.ConfigEdits, err)
	}
}

// Only an admin other than the author publishes; publishing freezes the content by its digest.
func TestPublishByAnotherAdmin(t *testing.T) {
	f := newFixture(t)
	m := f.module(fakeModels{restartPlan()}, Options{})
	draft, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// The author is an admin too, and still cannot publish their own draft.
	if _, err := m.Publish(f.ctx, f.author, draft.ID, PublishRequest{Digest: draft.ContentDigest}); !errors.Is(err, ErrSelfPublish) {
		t.Fatalf("self publish: %v", err)
	}
	view, err := m.Get(f.ctx, f.author, draft.ID)
	if err != nil || view.CanPublish || !view.CanEdit {
		t.Fatalf("author view: publish %v edit %v %v", view.CanPublish, view.CanEdit, err)
	}
	if view, _ := m.Get(f.ctx, f.admin, draft.ID); !view.CanPublish || view.CanEdit {
		t.Fatalf("reviewer view: publish %v edit %v", view.CanPublish, view.CanEdit)
	}
	// The reviewer approves what they saw: a stale digest is refused.
	if _, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: "sha256:" + strings.Repeat("0", 64)}); !errors.Is(err, ErrDigestChanged) {
		t.Fatalf("stale digest: %v", err)
	}
	edited := draft.Plan
	edited.Summary = "改过的说明"
	updated, err := m.Update(f.ctx, f.author, draft.ID, edited, nil)
	if err != nil || updated.ContentDigest == draft.ContentDigest {
		t.Fatalf("update: %v, digest unchanged %v", err, updated.ContentDigest == draft.ContentDigest)
	}
	if _, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: draft.ContentDigest}); !errors.Is(err, ErrDigestChanged) {
		t.Fatalf("digest from before the edit: %v", err)
	}
	if _, err := m.Update(f.ctx, f.admin, draft.ID, edited, nil); !errors.Is(err, ErrNotEditor) {
		t.Fatalf("reviewer edit: %v", err)
	}
	published, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: updated.ContentDigest})
	if err != nil {
		t.Fatal(err)
	}
	if published.Status != StatusPublished || published.Reviewer == "" || published.PublishedAt == nil ||
		published.ContentDigest != updated.ContentDigest || published.ExpiresAt != nil {
		t.Fatalf("published %+v", published.Summary)
	}
	files := f.library.installed["nginx-restart"]
	if files == nil || Digest(files) != published.ContentDigest {
		t.Fatalf("installed package digest %q, want %q", Digest(files), published.ContentDigest)
	}
	// Frozen: no edit, no second publish, and the database refuses a direct change too.
	if _, err := m.Update(f.ctx, f.author, draft.ID, edited, nil); !errors.Is(err, ErrNotDraft) {
		t.Errorf("edit after publish: %v", err)
	}
	if _, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: published.ContentDigest}); !errors.Is(err, ErrNotDraft) {
		t.Errorf("publish twice: %v", err)
	}
	for _, statement := range []string{
		`UPDATE change_skill_revisions SET files = '{}' WHERE id = $1`,
		`UPDATE change_skill_revisions SET plan = '{}' WHERE id = $1`,
		`UPDATE change_skill_revisions SET content_digest = 'sha256:x' WHERE id = $1`,
		`UPDATE change_skill_revisions SET executable = NOT executable WHERE id = $1`,
		`UPDATE change_skill_revisions SET reviewer_id = author_id WHERE id = $1`,
	} {
		if _, err := f.pool.Exec(f.ctx, statement, draft.ID); err == nil {
			t.Errorf("%s: accepted", statement)
		}
	}
	// A published row without a reviewer, or reviewed by its author, cannot exist.
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO change_skill_revisions (skill_name, revision, component, source_outcome,
		source_closed_at, status, evidence, plan, content_digest, author_id, reviewer_id, published_at)
		VALUES ('x', 1, 'nginx', 'success', now(), 'published', '{}', '{}', 'sha256:x', $1, $1, now())`, f.author.ID); err == nil {
		t.Error("self-reviewed published row accepted")
	}
}

// Publishing a newer revision of the same skill archives the older; a name not from a change is refused.
func TestPublishSupersedesAndNameTaken(t *testing.T) {
	f := newFixture(t)
	m := f.module(fakeModels{restartPlan()}, Options{})
	first, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	second, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if _, err := m.Publish(f.ctx, f.admin, first.ID, PublishRequest{Digest: first.ContentDigest}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Publish(f.ctx, f.admin, second.ID, PublishRequest{Digest: second.ContentDigest}); err != nil {
		t.Fatal(err)
	}
	if old, _ := m.Get(f.ctx, f.admin, first.ID); old.Status != StatusArchived || old.ArchivedAt == nil {
		t.Errorf("older revision %+v", old.Summary)
	}
	f.library.taken = map[string]bool{"nginx-restart": true}
	third, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if _, err := m.Publish(f.ctx, f.admin, third.ID, PublishRequest{Digest: third.ContentDigest}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("name taken: %v", err)
	}
	if still, _ := m.Get(f.ctx, f.admin, third.ID); still.Status != StatusDraft {
		t.Errorf("failed publish left status %s", still.Status)
	}
}

func TestArchive(t *testing.T) {
	f := newFixture(t)
	m := f.module(fakeModels{restartPlan()}, Options{})
	draft, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if _, err := m.Archive(f.ctx, f.operator, draft.ID, ArchiveRequest{}); !errors.Is(err, ErrNotArchiver) {
		t.Fatalf("other operator: %v", err)
	}
	archived, err := m.Archive(f.ctx, f.author, draft.ID, ArchiveRequest{Note: "证据不全"})
	if err != nil || archived.Status != StatusArchived || archived.ArchiveNote != "证据不全" {
		t.Fatalf("%+v %v", archived.Summary, err)
	}
	if _, err := m.Archive(f.ctx, f.admin, draft.ID, ArchiveRequest{}); !errors.Is(err, ErrNotDraft) {
		t.Errorf("archive twice: %v", err)
	}
	if _, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: draft.ContentDigest}); !errors.Is(err, ErrNotDraft) {
		t.Errorf("publish archived: %v", err)
	}
}

// Drafts are deleted after the retention (default 30 days, application.yaml changes.draft_retention_days);
// published and archived revisions stay.
func TestPurgeDrafts(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		days int // Options.DraftRetentionDays; 0 = default
		age  int // days since the draft was last updated
		kept bool
	}{
		{0, 29, true}, {0, 31, false}, {7, 6, true}, {7, 8, false},
	} {
		m := f.module(fakeModels{restartPlan()}, Options{DraftRetentionDays: tc.days})
		draft, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(f.ctx, `UPDATE change_skill_revisions SET updated_at = now() - make_interval(days => $2) WHERE id = $1`,
			draft.ID, tc.age); err != nil {
			t.Fatal(err)
		}
		if err := m.Purge(f.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		_, err = m.Get(f.ctx, f.admin, draft.ID)
		if kept := err == nil; kept != tc.kept {
			t.Errorf("retention %d, age %d: kept %v (%v)", tc.days, tc.age, kept, err)
		}
	}
	m := f.module(fakeModels{restartPlan()}, Options{})
	draft, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	published, err := m.Publish(f.ctx, f.admin, draft.ID, PublishRequest{Digest: draft.ContentDigest})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Purge(f.ctx, time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(f.ctx, f.admin, published.ID); err != nil {
		t.Errorf("published revision purged: %v", err)
	}
	// The change records purge runs the drafts purge too (one job).
	f.changes.AlsoPurge(m.Purge)
	old, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if _, err := f.pool.Exec(f.ctx, `UPDATE change_skill_revisions SET updated_at = now() - interval '40 days' WHERE id = $1`, old.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.changes.Purge(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(f.ctx, f.admin, old.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("draft survived the change purge: %v", err)
	}
}

func TestDraftRetentionConfig(t *testing.T) {
	if got := config.Defaults().Changes.DraftRetentionDays; got != 30 {
		t.Errorf("default draft retention %d, want 30", got)
	}
	if New(nil, nil, nil, nil, Options{}).opts.DraftRetentionDays != 30 {
		t.Error("module default is not 30 days")
	}
	cfg, err := config.Parse([]byte("changes:\n  draft_retention_days: 45\n"))
	if err != nil || cfg.Changes.DraftRetentionDays != 45 {
		t.Errorf("parsed %d, %v", cfg.Changes.DraftRetentionDays, err)
	}
	if _, err := config.Parse([]byte("changes:\n  draft_retention_days: 0\n")); err == nil {
		t.Error("zero retention accepted")
	}
}
