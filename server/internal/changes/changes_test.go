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
	"picus/internal/testdb"
)

var testDatabase = testdb.NewTemplate("changes")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

func TestChangeListPageBoundaryWithEqualTimestamps(t *testing.T) {
	ctx := t.Context()
	pool := testDatabase.Pool(t)
	m := New(pool, Options{})
	_, err := pool.Exec(ctx, `WITH owner AS (
		INSERT INTO users (username, display_name, role, password_hash)
		VALUES ('owner', 'Owner', 'operator', 'unused') RETURNING id
	)
	INSERT INTO change_records (title, created_by, created_at)
	SELECT n::text, owner.id, '2026-12-01T00:00:00Z'::timestamptz + make_interval(secs => greatest(n, 2))
	FROM owner CROSS JOIN generate_series(1, 51) n ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	for page, size := range []int{50, 1, 0} {
		var response struct {
			Items []Record `json:"items"`
			Total int      `json:"total"`
		}
		r := httptest.NewRequest("GET", fmt.Sprintf("/api/v1/changes?status=open&page=%d", page+1), nil)
		w := httptest.NewRecorder()
		m.listHTTP(w, r, auth.User{})
		if w.Code != http.StatusOK {
			t.Fatalf("page %d: %d %s", page+1, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Total != 51 || response.Items == nil || len(response.Items) != size {
			t.Fatalf("page %d: total %d, items %v", page+1, response.Total, response.Items)
		}
		for i, record := range response.Items {
			if want := strconv.Itoa(51 - page*50 - i); record.Title != want {
				t.Fatalf("page %d row %d = %q, want %q", page+1, i, record.Title, want)
			}
		}
	}
}

func TestChangeListCursorAfterClosingLatest(t *testing.T) {
	ctx := t.Context()
	pool := testDatabase.Pool(t)
	m := New(pool, Options{})
	owner := auth.User{Username: "owner", Role: "operator"}
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, role, password_hash)
		VALUES ($1, 'Owner', $2, 'unused') RETURNING id`, owner.Username, owner.Role).Scan(&owner.ID); err != nil {
		t.Fatal(err)
	}
	// The last row on the first page and the first row on the next share a timestamp.
	if _, err := pool.Exec(ctx, `INSERT INTO change_records (title, created_by, created_at)
		SELECT n::text, $1, '2026-12-01T00:00:00.123456Z'::timestamptz + make_interval(secs => greatest(n, 2))
		FROM generate_series(1, 201) n ORDER BY n`, owner.ID); err != nil {
		t.Fatal(err)
	}

	type page struct {
		Items      []Record `json:"items"`
		Total      int      `json:"total"`
		NextCursor *string  `json:"next_cursor"`
	}
	readPage := func(cursor string) page {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/changes?status=open&page=ignored&page_size=200&cursor="+url.QueryEscape(cursor), nil)
		w := httptest.NewRecorder()
		m.listHTTP(w, r, owner)
		if w.Code != http.StatusOK {
			t.Fatalf("cursor page: %d %s", w.Code, w.Body)
		}
		var response page
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.NextCursor == nil {
			t.Fatal("missing next_cursor in cursor response")
		}
		return response
	}

	first := readPage("")
	if first.Total != 201 || len(first.Items) != 200 || *first.NextCursor == "" || first.Items[0].Title != "201" {
		t.Fatalf("first page: total %d, items %d, next cursor %q", first.Total, len(first.Items), *first.NextCursor)
	}
	if _, err := m.CloseRecord(ctx, first.Items[0].ID, owner.ID, owner.Username, false, Close{Outcome: OutcomeSuccess}); err != nil {
		t.Fatal(err)
	}
	second := readPage(*first.NextCursor)
	if second.Total != 200 || len(second.Items) != 1 || *second.NextCursor != "" {
		t.Fatalf("second page: total %d, items %d, next cursor %q", second.Total, len(second.Items), *second.NextCursor)
	}
	for i, record := range append(first.Items, second.Items...) {
		if want := strconv.Itoa(201 - i); record.Title != want || record.Status != StatusOpen {
			t.Fatalf("row %d = %q (%s), want %q (open)", i, record.Title, record.Status, want)
		}
	}

	stable := readPage("")
	if stable.Total != 200 || len(stable.Items) != 200 || *stable.NextCursor != "" {
		t.Fatalf("stable page: total %d, items %d, next cursor %q", stable.Total, len(stable.Items), *stable.NextCursor)
	}
	for i, record := range stable.Items {
		if want := strconv.Itoa(200 - i); record.Title != want || record.Status != StatusOpen {
			t.Fatalf("stable row %d = %q (%s), want %q (open)", i, record.Title, record.Status, want)
		}
	}
}

func TestChangeValidationErrorCodes(t *testing.T) {
	var m Module
	const route = "/api/v1/changes"
	for _, tc := range []struct {
		code, method, path, id, body string
		handler                      func(http.ResponseWriter, *http.Request, auth.User)
	}{
		{"title_required", "POST", route, "", `{"title":" "}`, m.createHTTP},
		{"invalid_text", "POST", route, "", `{"title":"bad\u0000title"}`, m.createHTTP},
		{"invalid_status", "GET", route + "?status=unknown", "", "", m.listHTTP},
		{"cursor_invalid", "GET", route + "?cursor=%21", "", "", m.listHTTP},
		{"cursor_invalid", "GET", route + "?cursor=aW52YWxpZA", "", "", m.listHTTP},
		{"page_invalid", "GET", route + "?page=0", "", "", m.listHTTP},
		{"page_size_invalid", "GET", route + "?page_size=-1", "", "", m.listHTTP},
		{"invalid_id", "GET", route + "/bad", "bad", "", m.getHTTP},
		{"invalid_id", "POST", route + "/0/close", "0", `{}`, m.closeHTTP},
		{"invalid_outcome", "POST", route + "/1/close", "1", `{"outcome":"unknown"}`, m.closeHTTP},
		{"invalid_text", "POST", route + "/1/close", "1", `{"outcome":"success","note":"bad\u0000note"}`, m.closeHTTP},
	} {
		t.Run(tc.code, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.SetPathValue("id", tc.id)
			w := httptest.NewRecorder()
			tc.handler(w, r, auth.User{})
			checkChangeError(t, w, http.StatusBadRequest, "change."+tc.code)
		})
	}
}

func checkChangeError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var response struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if w.Code != status || response.Code != code || response.Error == "" {
		t.Fatalf("got %d %s, want %d with code %q and a fallback message", w.Code, w.Body, status, code)
	}
}

func TestChangeLifecycle(t *testing.T) {
	ctx := context.Background()
	pool := testDatabase.Pool(t)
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
		if code, ok := result.(string); ok {
			checkChangeError(t, w, want, code)
			return
		}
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
	call(m.getHTTP, other, "GET", route+"/"+strconv.FormatInt(id+1, 10), "", id+1, http.StatusNotFound, "change.not_found")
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
	call(m.closeHTTP, other, "POST", detailPath+"/close", label, id, http.StatusForbidden, "change.close_forbidden")
	var closed Record
	call(m.closeHTTP, admin, "POST", detailPath+"/close", label, id, http.StatusOK, &closed)
	if closed.Outcome != OutcomePartial || closed.ClosedBy != admin.Username || closed.ClosedAt == nil {
		t.Fatalf("closed: %+v", closed)
	}
	call(m.closeHTTP, owner, "POST", detailPath+"/close", label, id, http.StatusConflict, "change.closed")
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
