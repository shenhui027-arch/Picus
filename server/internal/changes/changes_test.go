package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/store"
)

func TestChangeLifecycle(t *testing.T) {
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
	defer adminConn.Close(ctx)
	name := "picus_test_changes_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := adminConn.Exec(ctx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	}()
	link.Path = "/" + name
	pool, err := store.Open(ctx, link.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	m := New(pool, Options{})
	owner := auth.User{Username: "owner", DisplayName: "Owner", Role: "operator"}
	other := auth.User{Username: "other", Role: "operator"}
	admin := auth.User{Username: "admin", Role: "admin"}
	for _, user := range []*auth.User{&owner, &other, &admin} {
		err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, role, password_hash)
			VALUES ($1, $2, $3, 'unused') RETURNING id`, user.Username, user.DisplayName, user.Role).Scan(&user.ID)
		if err != nil {
			t.Fatal(err)
		}
	}

	call := func(handler func(http.ResponseWriter, *http.Request, auth.User), user auth.User,
		method, path, body string, id int64, want int, result any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("id", strconv.FormatInt(id, 10))
		w := httptest.NewRecorder()
		handler(w, r, user)
		if w.Code != want {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body.String(), want)
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}

	const route = "/api/v1/changes"
	var created Record
	call(m.createHTTP, owner, "POST", route, `{"title":" upgrade ","component":"nginx","from_version":"1","to_version":"2"}`,
		0, http.StatusCreated, &created)
	if created.Status != StatusOpen || created.Title != "upgrade" || created.CreatedBy != owner.DisplayName {
		t.Fatalf("created: %+v", created)
	}
	id := created.ID
	if err := m.CanLink(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := m.CanLink(ctx, id+1); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("missing change: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO terminal_windows
		(request_id, device_id, device_name, username, user_id, starts_at, expires_at, change_id)
		VALUES (101, 3, 'edge', $1, $2, now(), now() + interval '1 hour', $3),
			(102, 3, 'edge', $1, $2, now(), now() + interval '1 hour', $3)`, owner.Username, owner.ID, id); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	status := 1
	events := make([]Event, MaxEventsPerSession+2)
	for i := range events {
		events[i] = Event{Seq: i + 1, Kind: KindCommand, StartedAt: now.Add(time.Duration(i) * time.Second), Command: "test"}
	}
	events[0].ExitCode = &status
	for _, batch := range [][]Event{events[:100], events[100:], events[len(events)-2:]} {
		if err := m.Append(ctx, id, 101, 1, 3, batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Append(ctx, id, 102, 2, 3, []Event{{Seq: 1, Kind: KindGap, Gap: GapHookUnavailable, StartedAt: now.Add(-time.Second)}}); err != nil {
		t.Fatal(err)
	}
	var list struct{ Items []Record }
	call(m.listHTTP, other, "GET", route+"?status=open", "", 0, http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].WindowCount != 2 || list.Items[0].HostCount != 1 ||
		list.Items[0].CommandCount != MaxEventsPerSession || list.Items[0].FailedCount != 1 || list.Items[0].GapCount != 2 {
		t.Fatalf("list: %+v", list.Items)
	}
	detailPath := fmt.Sprintf("%s/%d", route, id)
	var detail Detail
	call(m.getHTTP, other, "GET", detailPath, "", id, http.StatusOK, &detail)
	if len(detail.Windows) != 2 || detail.Windows[0].Sessions == nil || len(detail.Events) != MaxEventsPerSession+2 ||
		detail.Events[0].Gap != GapHookUnavailable || detail.Events[1].Seq != 1 ||
		detail.Events[len(detail.Events)-1].Gap != GapCaptureLimit {
		t.Fatal("incorrect windows, timeline order, or capture limit")
	}
	for i, reason := range []string{GapWriteFailed, GapFlushTimeout} {
		sessionID := int64(i + 3)
		marker := Event{Seq: MaxEventsPerSession + 1, Kind: KindGap, Gap: reason, StartedAt: now, EndedAt: &now}
		if err := m.Append(ctx, id, 101, sessionID, 3, []Event{marker}); err != nil {
			t.Fatal(err)
		}
		var stored string
		err := pool.QueryRow(ctx, `SELECT gap FROM change_events WHERE session_id = $1 AND seq = $2`, sessionID, marker.Seq).Scan(&stored)
		if err != nil || stored != reason {
			t.Fatalf("storage gap at the capture limit = %q, want %q: %v", stored, reason, err)
		}
	}

	const label = `{"outcome":"partial","note":"restarted one node"}`
	call(m.closeHTTP, other, "POST", detailPath+"/close", label, id, http.StatusForbidden, nil)
	var closed Record
	call(m.closeHTTP, admin, "POST", detailPath+"/close", label, id, http.StatusOK, &closed)
	if closed.Outcome != OutcomePartial || closed.ClosedBy != admin.Username || closed.ClosedAt == nil {
		t.Fatalf("closed: %+v", closed)
	}
	call(m.closeHTTP, owner, "POST", detailPath+"/close", label, id, http.StatusConflict, nil)
	if err := m.CanLink(ctx, id); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed change was linkable: %v", err)
	}
	owned, err := m.Create(ctx, owner.ID, owner.Username, NewRecord{Title: "second change"})
	if err != nil {
		t.Fatal(err)
	}
	call(m.closeHTTP, owner, "POST", route+"/close", label, owned.ID, http.StatusOK, nil)
	var audit int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE detail->>'change_id' = $1`,
		strconv.FormatInt(id, 10)).Scan(&audit); err != nil || audit != 3 {
		t.Fatalf("change audit count: %d, %v", audit, err)
	}
	if err := m.Purge(ctx, closed.ClosedAt.AddDate(0, 0, 89)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, id, owner.Username); err != nil {
		t.Fatalf("purged too early: %v", err)
	}
	if err := m.Purge(ctx, closed.ClosedAt.AddDate(0, 0, 91)); err != nil {
		t.Fatal(err)
	}
	var records, remainingEvents, links int
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM change_records WHERE id = $1),
		(SELECT count(*) FROM change_events WHERE change_id = $1),
		(SELECT count(*) FROM terminal_windows WHERE change_id = $1)`, id).Scan(&records, &remainingEvents, &links)
	if err != nil || records != 0 || remainingEvents != 0 || links != 0 {
		t.Fatalf("purge left records=%d events=%d links=%d: %v", records, remainingEvents, links, err)
	}
}
