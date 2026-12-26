package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/testdb"
)

var testDatabase = testdb.NewTemplate("pages")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

func TestManagedApprovalSourceRequiresAdmin(t *testing.T) {
	ctx := t.Context()
	pool := testDatabase.Pool(t)
	var id int64
	if err := pool.QueryRow(ctx, `WITH device AS (INSERT INTO devices (name) VALUES ('page-approval') RETURNING id),
		target AS (INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
		SELECT 'prometheus_rules', id, 'alice', 'alice' FROM device RETURNING id)
		INSERT INTO managed_deliveries (target_id, sha256, size, status, "trigger", requested_by)
		SELECT id, 'digest', 20, 'pending', 'manual', 'alice' FROM target RETURNING approval_id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"viewer", "operator", "admin"} {
		user := auth.User{Role: role, ID: 1}
		var allowed bool
		err := pool.QueryRow(ctx, `SELECT `+permittedSource+`
			FROM (VALUES ('approval', $4::bigint, 'viewer', NULL::bigint)) s(source_type, source_id, min_role, owner_id)`,
			rolesOf(user), user.ID, user.Can("admin"), id).Scan(&allowed)
		if err != nil || allowed != user.Can("admin") {
			t.Fatalf("managed approval source for %s: allowed = %v, %v", role, allowed, err)
		}
	}
}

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

func TestMatchesGalleryQuery(t *testing.T) {
	ctx := t.Context()
	pool := testDatabase.Pool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), 180, 1)
	_, err := pool.Exec(ctx, `WITH author AS (
			INSERT INTO users(username, password_hash, role) VALUES ('author', 'unused', 'viewer') RETURNING id
		), conversation AS (
			INSERT INTO assistant_conversations(user_id) SELECT id FROM author RETURNING id, user_id
		)
		INSERT INTO pages(id, kind, source_type, source_id, owner_id, visibility, language, title, summary, object, access)
		OVERRIDING SYSTEM VALUE
		SELECT 42, 'conversation', 'conversation', id, user_id, 'platform', 'en',
			'Grafana 数据源 不可用 · 未得出结论', '已核验  连接 #retry #7 #+7 #0 #9223372036854775808',
			'Prometheus', '{"blocks":{"open":[]}}' FROM conversation`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{" Grafana 数据源 不可用 · 未得出结论 ", true},
		{"已核验  连接", true},
		{"METHEUS", true},
		{"prometheus   不可用  已核验", true},
		{"PROMETHEUS\tGrafana", true},
		{"grafana 缺少的词", false},
		{"  #42  ", true},
		{"#00042", true},
		{"#7", false},
		{"#9223372036854775808", false},
		{"grafana #7", true},
		{"#ReTry", true},
		{"#+7", true},
		{"#0", true},
		{"  ", true},
	} {
		req := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/pages?q="+url.QueryEscape(tc.query), nil)
		w := httptest.NewRecorder()
		s.gallery(w, req, auth.User{Role: "viewer"})
		var got galleryResult
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
			(got.Total == 1) != tc.want || len(got.Items) != got.Total {
			t.Errorf("gallery query %q, want match=%v: %d %s (%v)", tc.query, tc.want, w.Code, w.Body, err)
		}
	}
}

func TestGalleryInconclusiveReportTitle(t *testing.T) {
	ctx := t.Context()
	pool := testDatabase.Pool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), 180, 1)
	viewer := auth.User{Role: "viewer"}
	for _, tc := range []struct {
		name, lang, incident, alert, currentAlert, object, headline, want, key string
		shortens, historicalHeadline                                           bool
	}{
		{name: "incident", lang: "zh-CN", incident: "数据源 Alertmanager 不可用", object: "alertmanager", want: "数据源 Alertmanager 不可用", shortens: true},
		{name: "alert", lang: "zh-TW", incident: "逾時", alert: "HighLatency", object: "checkout", want: "HighLatency", shortens: true},
		{name: "object prefix", lang: "en", incident: "checkout timed out", object: "checkout", want: "checkout timed out", shortens: true},
		{name: "saved headline", lang: "en", incident: "Timeout", headline: "Timeout · No conclusion reached", want: "Timeout · No conclusion reached"},
		{name: "historical headline", lang: "en", incident: "Timeout", want: "Timeout", shortens: true, historicalHeadline: true},
		{name: "renamed alert", lang: "en", alert: "Timeout", currentAlert: "HighLatency", want: "Timeout · No conclusion reached"},
		{name: "no subject", lang: "en", key: "pages.report.title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var id int64
			err := pool.QueryRow(ctx, `WITH incident AS (
				INSERT INTO incidents(group_key, title, labels, severity, status, started_at, last_seen_at)
				VALUES ($1, $2, jsonb_build_object('alertname', $3::text), 'P2', 'firing', now(), now()) RETURNING id)
				INSERT INTO investigation_reports(incident_id, trigger, status, headline)
				SELECT id, 'auto', 'inconclusive', $4 FROM incident RETURNING id`,
				tc.name, tc.incident, cmp.Or(tc.currentAlert, tc.alert), tc.headline).Scan(&id)
			if err != nil {
				t.Fatal(err)
			}
			ref := "report:" + strconv.FormatInt(id, 10)
			source := testSource("report", `{}`)
			source.SourceID = id
			sources := map[string]Source{ref: source}
			doc := FromReport(ReportPage{ReportRef: ref, Status: "inconclusive", Title: tc.incident,
				AlertName: tc.alert, Object: tc.object, Headline: tc.headline}, sources, tc.lang, false)
			snapshot, err := Resolve(doc, tc.lang, sources)
			if err != nil {
				t.Fatal(err)
			}
			if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				published := Publication{Kind: "investigation", SourceType: "report", SourceID: id,
					Status: "inconclusive", Language: tc.lang, Object: tc.object, Actor: "system",
					PublishKey: "initial", Document: doc, Snapshot: snapshot}
				if tc.historicalHeadline {
					published.Document.Header.Summary = doc.Header.Title
					published.Snapshot.Header.Summary = snapshot.Header.Title
				}
				if err := s.Publish(ctx, tx, published); err != nil {
					return err
				}
				published.PublishKey = "second"
				published.Document, published.Snapshot = doc, snapshot
				return s.Publish(ctx, tx, published)
			}); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			path := "/api/v1/pages?source=report&source_id=" + strconv.FormatInt(id, 10) + "&q=" + url.QueryEscape(snapshot.Header.Title)
			s.gallery(w, httptest.NewRequest("GET", path, nil), viewer)
			var list galleryResult
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Items) != 1 {
				t.Fatalf("search by full title: %s (%v)", w.Body, err)
			}
			item := list.Items[0]
			if item.Title != tc.want || item.TitleKey != tc.key {
				t.Fatalf("gallery title = %q (%q), want %q (%q)", item.Title, item.TitleKey, tc.want, tc.key)
			}
			detail, err := readVersion(ctx, pool, item.ID, 0, viewer)
			if err != nil || detail.Title != snapshot.Header.Title || detail.TitleKey != snapshot.Header.TitleKey ||
				detail.Snapshot.Header.Title != snapshot.Header.Title {
				t.Fatalf("detail title = %q (%q), snapshot title = %q, want %q (%q) (%v)",
					detail.Title, detail.TitleKey, detail.Snapshot.Header.Title, snapshot.Header.Title, snapshot.Header.TitleKey, err)
			}
			wantDisplayTitle := ""
			if tc.shortens {
				wantDisplayTitle = tc.want
			}
			if detail.DisplayTitle != wantDisplayTitle {
				t.Fatalf("detail display title = %q, want %q", detail.DisplayTitle, wantDisplayTitle)
			}
			for _, version := range []int64{1, int64(detail.Version)} {
				wantVersionDisplayTitle := wantDisplayTitle
				if version == 1 && tc.historicalHeadline {
					wantVersionDisplayTitle = ""
				}
				saved, err := readVersion(ctx, pool, item.ID, version, viewer)
				if err != nil || saved.Title != snapshot.Header.Title || saved.Snapshot.Header.Title != snapshot.Header.Title ||
					saved.DisplayTitle != wantVersionDisplayTitle {
					t.Fatalf("version %d title = %q, snapshot title = %q, display title = %q, want %q, %q, %q (%v)",
						version, saved.Title, saved.Snapshot.Header.Title, saved.DisplayTitle,
						snapshot.Header.Title, snapshot.Header.Title, wantVersionDisplayTitle, err)
				}
			}
		})
	}
}

func TestGalleryVisibilityBeforePagination(t *testing.T) {
	ctx := t.Context()
	pool := testDatabase.Pool(t)
	s := New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), 180, 1)
	viewer := auth.User{Role: "viewer"}
	admin := auth.User{Role: "admin"}
	list := func(user auth.User, filter string) galleryResult {
		t.Helper()
		var result galleryResult
		for attempt := 1; attempt <= 2; attempt++ {
			w := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/pages?"+filter, nil)
			start := time.Now()
			s.gallery(w, req, user)
			t.Logf("%s %q request %d: %s", user.Role, filter, attempt, time.Since(start))
			var got galleryResult
			if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil || got.Items == nil {
				t.Fatalf("gallery %d: %s (%v)", w.Code, w.Body, err)
			}
			if attempt == 2 && (got.Total != result.Total || len(got.Items) != len(result.Items)) {
				t.Fatalf("repeated query changed totals: %+v, %+v", result, got)
			}
			result = got
		}
		return result
	}
	if empty := list(viewer, ""); empty.Total != 0 || len(empty.Items) != 0 || len(empty.Counts) != 6 {
		t.Fatalf("empty gallery: %+v", empty)
	}

	// Equal timestamps exercise the ID tie-breaker. The two newest conversations
	// have a private header, and only one of them has a public fallback block.
	_, err := pool.Exec(ctx, `WITH author AS (
			INSERT INTO users(username, password_hash, role) VALUES ('author', 'unused', 'viewer') RETURNING id
		), conversation AS (
			INSERT INTO assistant_conversations(user_id) SELECT id FROM author RETURNING id, user_id
		), incident AS (
			INSERT INTO incidents(group_key, title, severity, status, started_at, last_seen_at)
			VALUES ('gallery', 'incident', 'P2', 'firing', now(), now()) RETURNING id
		), report AS (
			INSERT INTO investigation_reports(incident_id, trigger, status)
			SELECT id, 'auto', 'inconclusive' FROM incident RETURNING id
		), other_tab AS (
			INSERT INTO pages(kind, source_type, source_id, visibility, language, access)
			SELECT 'investigation', 'report', id, 'platform', 'en', '{"blocks":{"open":[]}}' FROM report
		)
		INSERT INTO pages(kind, source_type, source_id, owner_id, visibility, language, title, cover, access)
		SELECT 'conversation', 'conversation', c.id, c.user_id, 'platform', 'en',
			CASE WHEN n > $1 THEN 'restricted' ELSE 'ordinary ' || n END,
			'[{"key":"secret","title":"restricted"},{"key":"open","title":"fallback"}]',
			jsonb_build_object('header', CASE WHEN n > $1 THEN '["S"]'::jsonb END,
				'blocks', CASE WHEN n = $1 + 2 THEN '{"secret":["S"]}'::jsonb
					WHEN n = $1 + 1 THEN '{"open":null,"secret":["S"]}'::jsonb ELSE '{"open":[]}'::jsonb END,
				'sources', jsonb_build_array(jsonb_build_object('ref','S','min_role','admin','source_type','incident','source_id',i.id)))
		FROM conversation c CROSS JOIN incident i CROSS JOIN generate_series(1, $1::int + 2) g(n) ORDER BY n`, pageSize+1)
	if err != nil {
		t.Fatal(err)
	}
	first := list(viewer, "tab=conversation")
	if first.Total != pageSize+2 || first.Counts["all"] != pageSize+3 || first.Counts["investigation"] != 1 ||
		len(first.Items) != pageSize || first.Items[1].Title != "ordinary "+strconv.Itoa(pageSize+1) {
		t.Fatalf("visible counts and first page: %+v", first)
	}
	partial := first.Items[0]
	if !partial.Partial || partial.Title != "" || len(partial.Cover) != 1 || partial.Cover[0].Key != "open" {
		t.Fatalf("restricted header or cover leaked: %+v", partial)
	}
	second := list(viewer, "tab=conversation&page=2")
	if second.Total != first.Total || len(second.Items) != 2 || second.Items[0].Title != "ordinary 2" || second.Items[1].Title != "ordinary 1" {
		t.Fatalf("second page: %+v", second)
	}
	if end := list(viewer, "tab=conversation&page=3"); end.Total != first.Total || end.Counts["all"] != first.Counts["all"] || len(end.Items) != 0 {
		t.Fatalf("counts lost on empty page: %+v", end)
	}
	if hidden := list(viewer, "q=restricted"); hidden.Total != 0 || len(hidden.Items) != 0 {
		t.Fatalf("restricted header matched text search: %+v", hidden)
	}
	if mine := list(viewer, "mine=true"); mine.Total != 0 || mine.Counts["conversation"] != 0 {
		t.Fatalf("other users' public pages counted as mine: %+v", mine)
	}
	if byID := list(viewer, "q=%23"+strconv.FormatInt(partial.ID, 10)); byID.Total != 1 || len(byID.Items) != 1 || byID.Items[0].Title != "" {
		t.Fatalf("ID lookup should retain the mask: %+v", byID)
	}
	if full := list(admin, "q=restricted"); full.Total != 2 || len(full.Items) != 2 || full.Items[1].Partial || full.Items[1].Title != "restricted" {
		t.Fatalf("admin search: %+v", full)
	}
}

func TestGalleryLifecycle(t *testing.T) {
	ctx := context.Background()
	pool := testDatabase.Pool(t)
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
	checkTotal := func(user auth.User, want int) {
		t.Helper()
		w := call(200, "GET", "/api/v1/pages", "", user, s.gallery)
		var gallery galleryResult
		if err := json.Unmarshal(w.Body.Bytes(), &gallery); err != nil {
			t.Fatal(err)
		}
		total, err := s.VisibleCount(ctx, user)
		if err != nil || total != gallery.Total || total != want {
			t.Fatalf("%s: navigation=%d, gallery=%d, want %d, err=%v", user.Username, total, gallery.Total, want, err)
		}
	}
	checkTotal(viewer, 0)
	checkTotal(owner, 1)
	call(404, "GET", detail, "", viewer, s.detail)
	call(200, "PATCH", detail+"/visibility", `{"visibility":"platform"}`, owner, s.visibility)
	checkTotal(viewer, 1)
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
	checkTotal(admin, 0)
	call(204, "POST", detail+"/restore", "", admin, s.restore)
	checkTotal(viewer, 1)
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

	t.Run("personal template", func(t *testing.T) {
		template, _ := Template("trend-comparison")
		observations := map[string]Source{
			"E1": {Ref: "E1", Kind: "query_promql", MinRole: "viewer", SourceType: "incident", SourceID: incidentID,
				Result: json.RawMessage(`{"mode":"range","series":[{"labels":{"instance":"old-host"},"samples":[[1,2],[3,4]]}]}`)},
		}
		draft := Draft{TemplateKey: template.Key, Refs: []string{"E1"}}
		_, doc, bindings, _, _, issues := ExpandDraftBindings(draft, observations, false)
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		snapshot, err := Resolve(doc, "en", observations)
		if err != nil {
			t.Fatal(err)
		}
		in.PageID, in.PublishKey, in.TemplateKey, in.Object = 0, "save-layout", template.Key, ""
		in.Document, in.Snapshot = doc, snapshot
		in.LayoutBindings = LayoutBindings(template, bindings, observations)
		publish()
		if err := pool.QueryRow(ctx, `SELECT page_id FROM page_publications WHERE source_id = $1 AND publish_key = 'save-layout'`, conversationID).Scan(&in.PageID); err != nil {
			t.Fatal(err)
		}
		path := "/api/v1/pages/" + strconv.FormatInt(in.PageID, 10) + "/templates"
		call(404, "POST", path, `{"name":"Mine"}`, viewer, s.savePersonalTemplate)
		created := call(201, "POST", path, `{"name":"Mine","version":1}`, owner, s.savePersonalTemplate)
		var personal PersonalTemplate
		if json.Unmarshal(created.Body.Bytes(), &personal) != nil || personal.Bindings["series"] != (SlotSource{"query_promql", "series"}) ||
			strings.Contains(created.Body.String(), "old-host") || strings.Contains(created.Body.String(), "E1") {
			t.Fatalf("invalid saved layout: %s", created.Body)
		}
		if _, ok, err := LoadTemplate(ctx, pool, viewer.ID, personal.Key); err != nil || ok {
			t.Fatalf("foreign template lookup: ok=%v err=%v", ok, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM pages WHERE id = $1`, in.PageID); err != nil {
			t.Fatal(err)
		}
		layout, ok, err := LoadTemplate(ctx, pool, owner.ID, personal.Key)
		if err != nil || !ok || layout.Key != template.Key {
			t.Fatalf("owner template lookup: %+v, %v", layout, err)
		}
		src := observations["E1"]
		src.Ref = "workflow_step:trend"
		src.Result = json.RawMessage(`{"mode":"range","series":[{"labels":{"instance":"new-host"},"samples":[[5,10],[7,20]]}]}`)
		out, _, _, issues := ExpandWorkflowTemplate(layout, map[string]TemplateBinding{"series": {Ref: src.Ref}}, map[string]Source{src.Ref: src})
		if len(issues) != 0 || !slices.Contains(References(out), src.Ref) || slices.Contains(References(out), "E1") {
			t.Fatalf("saved layout did not bind fresh data: %+v %v", out, issues)
		}
	})
}
