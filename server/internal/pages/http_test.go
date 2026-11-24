package pages

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/store"
)

func TestFilterSnapshotHidesDerivedData(t *testing.T) {
	s := Snapshot{
		Header: ResolvedHeader{Title: "private finding", Refs: []string{"E2"}, Badges: []ResolvedField{
			{Ref: "E1", Value: 5}, {Ref: "E1", OfRef: "E2", Value: 50},
		}},
		Blocks: []ResolvedBlock{
			{Key: "public", Refs: []string{"E1"}, Data: 5},
			{Key: "restricted", Refs: []string{"E1", "E2"}, Data: 42},
		},
		Sources:  []Source{{Ref: "E1"}, {Ref: "E2"}},
		Warnings: []Issue{{Code: "number_unverified", Hint: "private finding"}},
	}
	out, showHeader, partial := filterSnapshot(s, []string{"E1"})
	if showHeader || !partial || out.Header.Title != "" || len(out.Header.Badges) != 1 ||
		len(out.Blocks) != 1 || out.Blocks[0].Key != "public" || len(out.Sources) != 1 || len(out.Warnings) != 0 {
		t.Fatalf("unsafe filtered snapshot: %+v", out)
	}
	if len(s.Blocks) != 2 || len(s.Header.Badges) != 2 {
		t.Fatal("filter altered the frozen snapshot")
	}
}

func TestGalleryLifecycle(t *testing.T) {
	dsn := os.Getenv("PICUS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	location, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	const database = "picus_test_pages"
	for _, query := range []string{"DROP DATABASE IF EXISTS " + database + " WITH (FORCE)", "CREATE DATABASE " + database} {
		if _, err := conn.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	location.Path = "/" + database
	pool, err := store.Open(ctx, location.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), 180, 1)

	admin := auth.User{Username: "admin", Role: "admin"}
	owner := auth.User{Username: "owner", Role: "viewer"}
	viewer := auth.User{Username: "viewer", Role: "viewer"}
	for _, u := range []*auth.User{&admin, &owner, &viewer} {
		if err := pool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role)
			VALUES ($1, 'unused', $2) RETURNING id`, u.Username, u.Role).Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
	}
	var conversationID, incidentID int64
	if err := pool.QueryRow(ctx, `INSERT INTO assistant_conversations(user_id) VALUES ($1) RETURNING id`, owner.ID).
		Scan(&conversationID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO incidents(group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('pages', 'incident', 'P2', 'firing', now(), now()) RETURNING id`).Scan(&incidentID); err != nil {
		t.Fatal(err)
	}
	source := "incident:" + strconv.FormatInt(incidentID, 10)
	sources := map[string]Source{source: {Ref: source, SourceID: incidentID,
		SourceType: "incident", Kind: "incident", MinRole: "viewer"}}
	doc := Document{Header: Header{Title: "first", Refs: []string{source}}, Blocks: []Block{
		{Type: "callout", Key: "public", Title: "visible data", Refs: []string{source}},
	}}
	snapshot, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Header.Title = "secret summary"
	snapshot.Header.Refs = []string{"E2"}
	snapshot.Sources = append(snapshot.Sources, Source{Ref: "E2", Kind: "query_promql", MinRole: "admin", SourceType: "incident", SourceID: incidentID})
	snapshot.Blocks = append(snapshot.Blocks, ResolvedBlock{Key: "secret", Type: "callout", State: "ok", Refs: []string{"E2"}, Data: "secret finding"})
	in := Publication{Kind: "conversation", SourceType: "conversation", SourceID: conversationID,
		OwnerID: &owner.ID, CreatedBy: &owner.ID, Actor: owner.Username, Language: "en",
		PublishKey: "first", Document: doc, Snapshot: snapshot, Object: "secret object"}
	publish := func() {
		t.Helper()
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return s.Publish(ctx, tx, in) }); err != nil {
			t.Fatal(err)
		}
	}
	publish()
	publish()
	if err := pool.QueryRow(ctx, `SELECT id FROM pages WHERE source_type = 'conversation' AND source_id = $1`, conversationID).
		Scan(&in.PageID); err != nil {
		t.Fatal(err)
	}
	call := func(want int, method, target, body string, user auth.User,
		handler func(http.ResponseWriter, *http.Request, auth.User)) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.SetPathValue("id", strconv.FormatInt(in.PageID, 10))
		if _, version, found := strings.Cut(target, "/versions/"); found {
			r.SetPathValue("version", version)
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler(w, r, user)
		if w.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, target, w.Code, want, w.Body)
		}
		return w
	}
	detail := "/api/v1/pages/" + strconv.FormatInt(in.PageID, 10)
	call(404, "GET", detail, "", viewer, s.detail)
	call(200, "PATCH", detail+"/visibility", `{"visibility":"platform"}`, owner, s.visibility)
	call(403, "PATCH", detail+"/visibility", `{"visibility":"private"}`, viewer, s.visibility)

	read := call(200, "GET", detail, "", viewer, s.detail)
	var got pageDetail
	if err := json.Unmarshal(read.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CurrentVersion != 1 || got.Version != 1 || !got.Partial || len(got.Snapshot.Blocks) != 1 ||
		len(got.Cover) != 1 || strings.Contains(read.Body.String(), "secret") {
		t.Fatalf("detail/version/permissions: %s", read.Body)
	}
	search := call(200, "GET", "/api/v1/pages?q=secret", "", viewer, s.gallery)
	var list galleryResult
	if err := json.Unmarshal(search.Body.Bytes(), &list); err != nil || list.Total != 0 || list.Counts["conversation"] != 0 {
		t.Fatalf("secret was searchable: %s (%v)", search.Body, err)
	}
	search = call(200, "GET", "/api/v1/pages?q=secret", "", admin, s.gallery)
	if err := json.Unmarshal(search.Body.Bytes(), &list); err != nil || list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("admin search failed: %s (%v)", search.Body, err)
	}

	in.PublishKey = "second"
	publish()
	if err := s.clean(ctx); err != nil {
		t.Fatal(err)
	}
	call(404, "GET", detail+"/versions/1", "", owner, s.detail)
	in.PublishKey = "first"
	publish()
	read = call(200, "GET", detail+"/versions/2", "", owner, s.detail)
	if err := json.Unmarshal(read.Body.Bytes(), &got); err != nil || got.CurrentVersion != 2 {
		t.Fatalf("a pruned publish retry created another version: %s (%v)", read.Body, err)
	}
	call(204, "DELETE", detail, "", owner, s.remove)
	call(404, "GET", detail, "", admin, s.detail)
	call(204, "POST", detail+"/restore", "", admin, s.restore)
	call(200, "GET", detail, "", viewer, s.detail)
	call(204, "DELETE", detail, "", owner, s.remove)
	if _, err := pool.Exec(ctx, `UPDATE pages SET deleted_at = now() - interval '8 days' WHERE id = $1`, in.PageID); err != nil {
		t.Fatal(err)
	}
	if err := s.clean(ctx); err != nil {
		t.Fatal(err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pages WHERE id = $1)`, in.PageID).
		Scan(&exists); err != nil || exists {
		t.Fatalf("expired page still exists: %t (%v)", exists, err)
	}
}
