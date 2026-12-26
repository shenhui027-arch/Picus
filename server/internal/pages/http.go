package pages

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/textutil"
)

const pageSize = 24

func (s *Service) Register(r *httpapi.Router) {
	const base = "/api/v1/pages"
	r.HandleAPIRead(base, auth.ScopeReports, s.gallery)
	r.Handle("GET "+base+"/templates", "viewer", func(w http.ResponseWriter, r *http.Request, _ auth.User) {
		items := Templates()
		if r.URL.Query().Get("entrypoint") == "assistant" {
			items = slices.DeleteFunc(items, func(t PageTemplate) bool { return !t.AssistantEligible })
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	})
	r.Handle("GET "+base+"/templates/custom", "viewer", s.listCustomTemplates)
	r.Handle("POST "+base+"/templates/custom", "operator", s.createCustomTemplate)
	r.Handle("GET "+base+"/templates/custom/{id}", "viewer", s.getCustomTemplate)
	r.Handle("PUT "+base+"/templates/custom/{id}", "viewer", s.updateCustomTemplate)
	r.Handle("DELETE "+base+"/templates/custom/{id}", "viewer", s.deleteCustomTemplate)
	r.Handle("POST "+base+"/templates/custom/{id}/fork", "operator", s.forkCustomTemplate)
	r.Handle("GET "+base+"/personal-templates", "viewer", s.listPersonalTemplates)
	r.Handle("POST "+base+"/{id}/templates", "viewer", s.savePersonalTemplate)
	r.HandleAPIRead(base+"/{id}", auth.ScopeReports, s.detail)
	r.HandleAPIRead(base+"/{id}/versions/{version}", auth.ScopeReports, s.detail)
	r.HandleAPIRead(base+"/{id}/diff", auth.ScopeReports, s.diff)
	r.HandleAPIRead(base+"/{id}/versions/{version}/export", auth.ScopeReports, s.exportVersion)
	r.Handle("GET "+base+"/{id}/subscription", "viewer", s.subscription)
	r.Handle("PUT "+base+"/{id}/subscription", "viewer", s.subscription)
	r.Handle("DELETE "+base+"/{id}/subscription", "viewer", s.unsubscribe)
	r.Handle("POST "+base+"/{id}/takeaway", "viewer", s.reviseTakeaway)
	r.Handle("POST "+base+"/{id}/revisions/preview", "viewer", s.reviseBlocks(true))
	r.Handle("POST "+base+"/{id}/revisions", "viewer", s.reviseBlocks(false))
	r.Handle("PATCH "+base+"/{id}/visibility", "viewer", s.visibility)
	r.Handle("DELETE "+base+"/{id}", "viewer", s.remove)
	r.Handle("POST "+base+"/{id}/restore", "admin", s.restore)
}

type galleryFilter struct {
	tab, source, query string
	sourceID           int64
	page               int
	mine               bool
	from, to           *time.Time
}

type pageSummary struct {
	ID                  int64        `json:"id"`
	Kind                string       `json:"kind"`
	SourceType          string       `json:"source_type"`
	SourceID            int64        `json:"source_id"`
	OwnerID             *int64       `json:"owner_id"`
	Visibility          string       `json:"visibility"`
	Language            string       `json:"language"`
	Title               string       `json:"title"`
	TitleKey            string       `json:"title_key,omitempty"`
	Summary             string       `json:"summary"`
	SummaryKey          string       `json:"summary_key,omitempty"`
	Object              string       `json:"object"`
	Status              string       `json:"status"`
	Mode                string       `json:"mode,omitempty"`
	CurrentVersion      int          `json:"current_version"`
	UpdatedAt           time.Time    `json:"updated_at"`
	Path                string       `json:"path"`
	OpenPath            string       `json:"open_path"`
	Cover               []CoverBlock `json:"cover"`
	Partial             bool         `json:"partial"`
	CanManageVisibility bool         `json:"can_manage_visibility"`
	CanDelete           bool         `json:"can_delete"`
}

func (p *pageSummary) canManage(u auth.User) bool {
	return u.Can("admin") || (p.OwnerID != nil && *p.OwnerID == u.ID)
}

func (p *pageSummary) link(u auth.User, incidentID *int64) {
	p.Path = "/reports/" + strconv.FormatInt(p.ID, 10)
	p.OpenPath = p.Path
	switch {
	case incidentID != nil && p.Kind == "postmortem":
		p.OpenPath = "/incidents/" + strconv.FormatInt(*incidentID, 10) + "?tab=postmortem&postmortem_id=" + strconv.FormatInt(p.SourceID, 10)
	case incidentID != nil:
		p.OpenPath = "/incidents/" + strconv.FormatInt(*incidentID, 10) + "?report=" + strconv.FormatInt(p.SourceID, 10)
	}
	p.CanManageVisibility = p.canManage(u)
	p.CanDelete = p.CanManageVisibility && !native(p.Kind)
}

type galleryResult struct {
	Items    []pageSummary  `json:"items"`
	Counts   map[string]int `json:"counts"`
	Total    int            `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"page_size"`
}

func readFilter(r *http.Request) (galleryFilter, bool) {
	q := r.URL.Query()
	f := galleryFilter{tab: q.Get("tab"), source: q.Get("source"), query: strings.ToLower(strings.TrimSpace(q.Get("q"))), page: 1}
	switch f.tab {
	case "":
		f.tab = "all"
	case "all", "investigation", "inspection", "brief", "conversation", "postmortem":
	default:
		return f, false
	}
	switch f.source {
	case "", "report", "inspection_run", "workflow_run", "conversation", "postmortem":
	default:
		return f, false
	}
	if raw := q.Get("source_id"); raw != "" {
		var err error
		if f.sourceID, err = strconv.ParseInt(raw, 10, 64); err != nil || f.sourceID < 1 || f.source == "" {
			return f, false
		}
	}
	if raw := q.Get("page"); raw != "" {
		var err error
		if f.page, err = strconv.Atoi(raw); err != nil || f.page < 1 || f.page > 1_000_000 {
			return f, false
		}
	}
	if raw := q.Get("mine"); raw != "" {
		var err error
		if f.mine, err = strconv.ParseBool(raw); err != nil {
			return f, false
		}
	}
	for key, date := range map[string]**time.Time{"from": &f.from, "to": &f.to} {
		if raw := q.Get(key); raw != "" {
			parsed, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return f, false
			}
			*date = &parsed
		}
	}
	return f, utf8.RuneCountInString(f.query) <= 100 && (f.from == nil || f.to == nil || f.from.Before(*f.to))
}

func matchesGalleryQuery(p pageSummary, query string) bool {
	if query == "" {
		return true
	}
	if raw, ok := strings.CutPrefix(query, "#"); ok {
		raw = strings.TrimLeft(raw, "0")
		if raw != "" && strings.Trim(raw, "0123456789") == "" {
			id, valid := positiveID(raw)
			return valid && p.ID == id
		}
	}
	haystack := strings.ToLower(p.Title + "\n" + p.Summary + "\n" + p.Object)
	if strings.Contains(haystack, query) {
		return true
	}
	for term := range strings.FieldsSeq(query) {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

const summaryColumns = `p.id, p.kind, p.source_type, p.source_id, p.owner_id, p.visibility, p.language,
	p.title, p.summary, p.object, p.status, p.current_version, p.updated_at, i.id, COALESCE(r.mode, '')`

const sourceJoins = ` LEFT JOIN investigation_reports r ON r.id = p.report_id
	LEFT JOIN postmortems pm ON pm.id = p.postmortem_id
	LEFT JOIN incidents i ON i.id = COALESCE(r.incident_id, pm.incident_id) `

const pageScope = `p.min_role = ANY($1::text[]) AND (p.visibility = 'platform' OR p.owner_id = $2 OR $3) AND ` + livePageSource

const inconclusiveReportNameSQL = `CASE WHEN p.kind = 'investigation' AND p.source_type = 'report' AND p.status = 'inconclusive'
	AND r.status = 'inconclusive' AND r.headline = '' AND r.root_cause = '' AND r.no_fault = ''
	THEN COALESCE(NULLIF(i.labels->>'alertname', ''), i.title) END`

func allowedSourceRefs(sources string) string {
	return `ARRAY(SELECT s.ref FROM jsonb_to_recordset(` + sources + `) AS s(
		ref text, min_role text, source_type text, source_id bigint, owner_id bigint) WHERE ` + permittedSource + `)`
}

func scanSummary(row pgx.Row, p *pageSummary, incidentID **int64, extra ...any) error {
	fields := []any{&p.ID, &p.Kind, &p.SourceType, &p.SourceID, &p.OwnerID, &p.Visibility, &p.Language,
		&p.Title, &p.Summary, &p.Object, &p.Status, &p.CurrentVersion, &p.UpdatedAt, incidentID, &p.Mode}
	return row.Scan(append(fields, extra...)...)
}

// VisibleCount follows the unfiltered gallery, including partially visible pages.
// Navigation needs only the block permissions, never titles, covers or snapshots.
func (s *Service) VisibleCount(ctx context.Context, u auth.User) (int, error) {
	rows, err := s.pool.Query(ctx, `SELECT p.access->'blocks', `+allowedSourceRefs("p.access->'sources'")+`
		FROM pages p `+sourceJoins+` WHERE p.deleted_at IS NULL AND `+pageScope,
		rolesOf(u), u.ID, u.Can("admin"))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var access snapshotAccess
		var allowed []string
		if err := rows.Scan(&access.Blocks, &allowed); err != nil {
			return 0, err
		}
		for _, refs := range access.Blocks {
			if coversRefs(allowed, refs) {
				total++
				break
			}
		}
	}
	return total, rows.Err()
}

func galleryQueryTarget(query string) (int64, []string) {
	if query == "" {
		return 0, nil
	}
	if raw, ok := strings.CutPrefix(query, "#"); ok {
		raw = strings.TrimLeft(raw, "0")
		if raw != "" && strings.Trim(raw, "0123456789") == "" {
			if id, valid := positiveID(raw); valid {
				return id, nil
			}
		}
	}
	return 0, strings.Fields(query)
}

// PostgreSQL can inline a single-use CTE, repeating the source checks inside
// every block and header expression. Evaluate them once per candidate, then
// share the visible rows between the tab counts and the requested page.
var gallerySQL = `WITH candidate AS MATERIALIZED (
		SELECT p.id, p.kind, p.updated_at,
			CASE WHEN cardinality($10::text[]) > 0 THEN lower(p.title || E'\n' || p.summary || E'\n' || p.object) END AS search_text,
			COALESCE(NULLIF(p.access->'header', 'null'::jsonb), '[]'::jsonb) AS header_refs,
			COALESCE(NULLIF(p.access->'blocks', 'null'::jsonb), '{}'::jsonb) AS blocks_map,
			to_jsonb(` + allowedSourceRefs("COALESCE(NULLIF(p.access->'sources', 'null'::jsonb), '[]'::jsonb)") + `) AS allowed
		FROM pages p ` + sourceJoins + `
		WHERE p.deleted_at IS NULL AND ` + pageScope + `
			AND ($4 = '' OR p.source_type = $4) AND ($5::bigint = 0 OR p.source_id = $5)
			AND (NOT $6 OR p.owner_id = $2)
			AND ($7::timestamptz IS NULL OR p.updated_at >= $7)
			AND ($8::timestamptz IS NULL OR p.updated_at < $8)
			AND ($9::bigint = 0 OR p.id = $9)
	),
	matched AS MATERIALIZED (
		SELECT c.id, c.kind, c.updated_at, c.allowed @> c.header_refs AS show_header,
			b.visible_keys, b.total_blocks
		FROM candidate c
		CROSS JOIN LATERAL (
			SELECT array_agg(key) FILTER (WHERE c.allowed @> COALESCE(NULLIF(value, 'null'::jsonb), '[]'::jsonb)) AS visible_keys,
				count(*) AS total_blocks
			FROM jsonb_each(c.blocks_map)
		) b
		WHERE b.visible_keys IS NOT NULL
			AND (COALESCE(cardinality($10::text[]), 0) = 0 OR (c.allowed @> c.header_refs AND NOT EXISTS (
				SELECT 1 FROM unnest($10::text[]) AS q(term) WHERE strpos(c.search_text, q.term) = 0
			)))
	),
	counts AS (
		SELECT kind, count(*) AS n FROM matched GROUP BY kind
	),
	selected AS (
		SELECT * FROM matched WHERE $11 = 'all' OR kind = $11
		ORDER BY updated_at DESC, id DESC LIMIT $12 OFFSET $13
	),
	items AS (
		SELECT p.id, p.kind, p.source_type, p.source_id, p.owner_id, p.visibility, p.language,
			CASE WHEN m.show_header THEN p.title ELSE '' END AS title,
			CASE WHEN m.show_header THEN p.summary ELSE '' END AS summary,
			CASE WHEN m.show_header THEN p.object ELSE '' END AS object,
			p.status, p.current_version, p.updated_at, i.id AS incident_id, COALESCE(r.mode, '') AS mode,
			p.cover AS raw_cover, m.show_header, m.visible_keys, m.total_blocks,
			CASE WHEN m.show_header THEN p.access->>'title_key' END AS title_key,
			CASE WHEN m.show_header THEN p.access->>'summary_key' END AS summary_key,
			CASE WHEN m.show_header THEN ` + inconclusiveReportNameSQL + ` END AS report_name
		FROM selected m JOIN pages p ON p.id = m.id ` + sourceJoins + `
	)
	SELECT COALESCE((SELECT json_object_agg(kind, n) FROM counts), '{}'::json),
		COALESCE((SELECT json_agg(items ORDER BY updated_at DESC, id DESC) FROM items), '[]'::json)`

func galleryArgs(u auth.User, f galleryFilter) []any {
	queryID, queryTerms := galleryQueryTarget(f.query)
	return []any{rolesOf(u), u.ID, u.Can("admin"), f.source, f.sourceID, f.mine, f.from, f.to, queryID, queryTerms,
		f.tab, pageSize, (f.page - 1) * pageSize}
}

func (s *Service) gallery(w http.ResponseWriter, r *http.Request, u auth.User) {
	f, ok := readFilter(r)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_filter", "画廊筛选条件无效")
		return
	}
	var counts map[string]int
	var items []struct {
		pageSummary
		IncidentID  *int64          `json:"incident_id"`
		ReportName  *string         `json:"report_name"`
		RawCover    json.RawMessage `json:"raw_cover"`
		ShowHeader  bool            `json:"show_header"`
		VisibleKeys []string        `json:"visible_keys"`
		TotalBlocks int             `json:"total_blocks"`
	}
	ctx := r.Context()
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		// The planner estimates 100 records per JSON source list. Large galleries
		// can still cross the JIT threshold even with one source per page.
		if _, err := tx.Exec(ctx, "SET LOCAL jit = off"); err != nil {
			return err
		}
		return tx.QueryRow(ctx, gallerySQL, galleryArgs(u, f)...).Scan(&counts, &items)
	})
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	out := galleryResult{Items: make([]pageSummary, 0, len(items)), Page: f.page, PageSize: pageSize,
		Counts: map[string]int{"all": 0, "investigation": 0, "inspection": 0, "brief": 0, "conversation": 0, "postmortem": 0}}
	for kind, n := range counts {
		out.Counts["all"] += n
		out.Counts[kind] = n
	}
	out.Total = out.Counts[f.tab]
	for _, item := range items {
		p := item.pageSummary
		visible := make(map[string]bool, len(item.VisibleKeys))
		for _, k := range item.VisibleKeys {
			visible[k] = true
		}
		if item.ShowHeader {
			if title, matched := shortInconclusiveTitle(p, item.ReportName); matched {
				p.Title = title
				if title == "" {
					p.TitleKey = "pages.report.title"
				}
			}
		}
		p.Cover, err = reportCover(item.RawCover, visible)
		if err != nil {
			httpapi.Fail(s.log, w, r, err)
			return
		}
		p.Partial = !item.ShowHeader || len(visible) != item.TotalBlocks
		p.link(u, item.IncidentID)
		out.Items = append(out.Items, p)
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

func shortInconclusiveTitle(p pageSummary, reportName *string) (string, bool) {
	if reportName == nil || p.Title == "" {
		return "", false
	}
	subject, suffix := inconclusiveTitle(p.Object, *reportName, p.Language)
	if p.Title == suffix {
		return "", true
	}
	if subject == "" || p.Title != subject+" · "+suffix {
		return "", false
	}
	if name := strings.TrimSpace(*reportName); name != "" && subject == p.Object+" "+name {
		subject = strings.TrimPrefix(subject, p.Object+" ")
	}
	return subject, true
}

type pageDetail struct {
	pageSummary
	DisplayTitle     string    `json:"display_title,omitempty"`
	Version          int       `json:"version"`
	VersionPath      string    `json:"version_path"`
	TemplateKey      string    `json:"template_key,omitempty"`
	TemplateTitle    string    `json:"template_title,omitempty"`
	TemplateTitleKey string    `json:"template_title_key,omitempty"`
	TemplateVersion  int       `json:"template_version,omitempty"`
	PublishedAt      time.Time `json:"published_at"`
	Snapshot         Snapshot  `json:"snapshot"`
	BriefSeries      bool      `json:"brief_series,omitempty"`
	workflowID       *int64
	publishStep      *string
	headerVisible    bool
	hiddenBlocks     map[string]bool
	hiddenBadges     map[badgeIdentity]bool
}

func (s *Service) detail(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, valid := positiveID(r.PathValue("id"))
	var version int64
	if raw := r.PathValue("version"); raw != "" {
		var good bool
		version, good = versionID(raw)
		valid = valid && good
	}
	if !valid {
		s.writeError(w, r, errNotFound)
		return
	}
	p, err := readVersion(r.Context(), s.pool, id, version, u)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	projectVisibleTables(p.Snapshot.Blocks, &p)
	httpapi.WriteJSON(w, http.StatusOK, p)
}

// Row links belong only to an authorized interactive display. Keep the
// converter's opaque identities in row order, never its raw labels or filters.
func (p *pageDetail) tableBinding(b ResolvedBlock, rowCount int) map[string]any {
	data := record(b.Data)
	raw := record(data["binding"])
	keys := list(raw["row_keys"])
	if rowCount == 0 || len(keys) != rowCount || data["total"] != nil && count(data["total"]) != float64(rowCount) {
		return nil
	}
	link := p.sliceBinding(b, raw)
	if link == nil {
		return nil
	}
	digest := func(s string) bool { return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == "" }
	seen := make(map[string]bool, rowCount)
	for _, item := range keys {
		key := str(item)
		if !digest(key) || seen[key] {
			return nil
		}
		seen[key] = true
	}
	delete(link, "captured_at")
	delete(link, "window_start")
	delete(link, "window_end")
	link["row_keys"] = keys
	if _, exists := raw["datasource_id"]; exists {
		id := str(raw["datasource_id"])
		if !digest(id) {
			return nil
		}
		link["datasource_id"] = id
	}
	if inputs, ok := numberValue(raw["inputs"]); ok && inputs > 0 && float64(int64(inputs)) == inputs {
		link["inputs"] = inputs
	}
	if raw["start"] != nil || raw["end"] != nil {
		start, end := count(raw["start"]), count(raw["end"])
		if start <= 0 || end < start || end > 8_640_000_000_000 || float64(int64(start)) != start || float64(int64(end)) != end {
			return nil
		}
		link["start"], link["end"] = start, end
	}
	return link
}

// The gallery and the detail embed the same separately saved thumbnail.
// Its columns may already be clipped, so never restore fields from the full table.
func reportCover(raw []byte, visible map[string]bool) ([]CoverBlock, error) {
	cover, err := visibleCover(raw, visible)
	if err != nil {
		return nil, err
	}
	for i, b := range cover {
		if b.Type != "table" {
			continue
		}
		cover[i].Kind = ""
		if len(b.Data) == 0 {
			continue
		}
		cover[i].Data, err = json.Marshal(visibleTableData(b.Data))
		if err != nil {
			return nil, err
		}
	}
	return cover, nil
}

type pageQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readVersion(ctx context.Context, db pageQuerier, id, version int64, u auth.User) (pageDetail, error) {
	var p pageDetail
	var incidentID *int64
	var incidentTitle, reportName *string
	var reportGapCount *int
	var rootCause, noFault bool
	var resolved, cover []byte
	var allowed []string
	err := scanSummary(db.QueryRow(ctx, `SELECT `+summaryColumns+`,
		v.version, v.resolved, v.template_key, v.template_version, v.created_at, v.status, v.object, v.language, v.cover,
		p.workflow_id, p.publish_step, CASE WHEN $5::integer = 0 THEN `+reportGapCountSQL+` END,
		COALESCE(r.root_cause <> '', false), COALESCE(r.no_fault <> '', false),
		CASE WHEN v.status = 'inconclusive' THEN `+inconclusiveReportNameSQL+` END,
		CASE WHEN p.kind = 'investigation' AND v.version = p.current_version THEN i.title END,
		`+allowedSourceRefs("v.resolved::jsonb->'sources'")+`
		FROM pages p `+sourceJoins+` JOIN page_versions v ON v.page_id = p.id
		AND v.version = COALESCE(NULLIF($5::integer, 0), p.current_version)
		WHERE p.id = $4 AND p.deleted_at IS NULL AND v.min_role = ANY($1::text[]) AND `+pageScope,
		rolesOf(u), u.ID, u.Can("admin"), id, version), &p.pageSummary, &incidentID,
		&p.Version, &resolved, &p.TemplateKey, &p.TemplateVersion, &p.PublishedAt, &p.Status, &p.Object, &p.Language, &cover,
		&p.workflowID, &p.publishStep, &reportGapCount, &rootCause, &noFault, &reportName, &incidentTitle, &allowed)
	if err != nil {
		return p, err
	}
	var snapshot Snapshot
	if err := json.Unmarshal(resolved, &snapshot); err != nil {
		return p, err
	}
	p.filterVersion(snapshot, allowed)
	if p.headerVisible && (version == 0 || p.Summary != p.Title) {
		p.DisplayTitle, _ = shortInconclusiveTitle(p.pageSummary, reportName)
	}
	if p.Kind == "investigation" {
		p.projectInvestigationHeader("report:"+strconv.FormatInt(p.SourceID, 10), reportGapCount, rootCause, noFault)
		if incidentTitle != nil {
			p.projectInvestigationTitle(*incidentTitle)
		}
	}
	if len(p.Snapshot.Blocks) == 0 {
		return p, errNotFound
	}
	if template, ok := templateVersion(p.TemplateKey, p.TemplateVersion); ok {
		p.TemplateTitle, p.TemplateTitleKey = template.Title, template.titleKey()
	} else if id, isCustom, _ := parseTemplateRef(p.TemplateKey); isCustom {
		var name string
		if db.QueryRow(ctx, `SELECT name FROM page_templates WHERE id = $1 AND (scope = 'platform' OR owner_id = $2)`, id, u.ID).Scan(&name) == nil {
			p.TemplateTitle = name
		}
	}
	p.Cover, err = reportCover(cover, accessOf(p.Snapshot).visibleBlocks(allowed))
	if err != nil {
		return p, err
	}
	p.link(u, incidentID)
	p.BriefSeries = p.workflowID != nil
	p.VersionPath = p.Path + "/v/" + strconv.Itoa(p.Version)
	return p, nil
}

func (p *pageDetail) filterVersion(snapshot Snapshot, allowed []string) {
	assignSnapshotKeys(snapshot.Blocks)
	p.Snapshot, p.headerVisible, p.Partial = filterSnapshot(snapshot, allowed)
	projectLegacyChartCoverage(&p.Snapshot, snapshot.Header.Points, p.Language)
	labelLegacyMetricCards(&p.Snapshot, p.Language)
	if p.Partial {
		visible := accessOf(p.Snapshot).Blocks
		p.hiddenBlocks = make(map[string]bool)
		for _, block := range snapshot.Blocks {
			if _, ok := visible[block.Key]; !ok {
				p.hiddenBlocks[block.Key] = true
			}
		}
		p.hiddenBadges = make(map[badgeIdentity]bool)
		for _, badge := range snapshot.Header.Badges {
			if !badgeVisible(badge, allowed) {
				p.hiddenBadges[badgeID(badge)] = true
			}
		}
	}
	header := p.Snapshot.Header
	p.Title, p.Summary = header.Title, header.Summary
	p.TitleKey, p.SummaryKey = header.TitleKey, header.SummaryKey
	if !p.headerVisible {
		p.Object = ""
	}
}

// Use the current incident title only when it still matches the saved, clipped title.
func (p *pageDetail) projectInvestigationTitle(incidentTitle string) {
	if !p.headerVisible || !strings.HasSuffix(p.Title, "…") {
		return
	}
	title := strings.TrimSpace(SafeText(literalReportTitle(incidentTitle)))
	if p.Title == textutil.ClipRunes(title, 29) || p.Title == textutil.ClipRunes(title, headerTitleLimit-1) {
		p.Title = title
		p.Snapshot.Header.Title = title
	}
}

func positiveID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0
}

func versionID(raw string) (int64, bool) {
	id, ok := positiveID(raw)
	return id, ok && id <= 2147483647
}

func (s *Service) writeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errPreviousIssueUnavailable):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "pages.previous_issue_unavailable", "暂无可对比的上一期")
	case errors.Is(err, errVersionUnavailable):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "pages.version_unavailable", "页面版本不可用")
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "pages.not_found", "页面或版本不存在")
	case errors.Is(err, errForbidden):
		httpapi.WriteErrorCode(w, http.StatusForbidden, "pages.forbidden", "没有权限执行该页面操作")
	default:
		httpapi.Fail(s.log, w, r, err)
	}
}

func (s *Service) visibility(w http.ResponseWriter, r *http.Request, u auth.User) {
	var body struct {
		Visibility string `json:"visibility"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	if body.Visibility != "private" && body.Visibility != "platform" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_visibility", "可见范围无效")
		return
	}
	s.mutate(w, r, u, "visibility", body.Visibility)
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User) {
	s.mutate(w, r, u, "delete", "")
}

func (s *Service) restore(w http.ResponseWriter, r *http.Request, u auth.User) {
	s.mutate(w, r, u, "restore", "")
}

func (s *Service) mutate(w http.ResponseWriter, r *http.Request, u auth.User, action, visibility string) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := findMutable(ctx, tx, id, u, action == "restore")
		if err != nil {
			return err
		}
		if !p.canManage(u) || (action != "visibility" && native(p.Kind)) {
			return errForbidden
		}
		var detail map[string]any
		switch action {
		case "visibility":
			if p.Visibility == visibility {
				return nil
			}
			_, err = tx.Exec(ctx, `UPDATE pages SET visibility = $2 WHERE id = $1`, id, visibility)
			detail = map[string]any{"visibility": visibility}
		case "delete":
			_, err = tx.Exec(ctx, `UPDATE pages SET deleted_at = now() WHERE id = $1`, id)
		case "restore":
			_, err = tx.Exec(ctx, `UPDATE pages SET deleted_at = NULL WHERE id = $1`, id)
		}
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, u.Username, "pages."+action, pageTarget(id), detail)
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if action == "visibility" {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "visibility": visibility, "path": "/reports/" + strconv.FormatInt(id, 10)})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func findMutable(ctx context.Context, tx pgx.Tx, id int64, u auth.User, restoring bool) (pageSummary, error) {
	var p pageSummary
	var blocks []byte
	var allowed []string
	err := tx.QueryRow(ctx, `SELECT p.kind, p.owner_id, p.visibility, p.access->'blocks', `+
		allowedSourceRefs("p.access->'sources'")+` FROM pages p `+sourceJoins+
		` WHERE p.id = $4 AND `+pageScope+` AND (
			(NOT $5 AND p.deleted_at IS NULL) OR ($5 AND p.deleted_at > now() - interval '7 days'))
		FOR UPDATE OF p`,
		rolesOf(u), u.ID, u.Can("admin"), id, restoring).Scan(&p.Kind, &p.OwnerID, &p.Visibility, &blocks, &allowed)
	if err != nil {
		return p, err
	}
	var access snapshotAccess
	if err := json.Unmarshal(blocks, &access.Blocks); err != nil {
		return p, err
	}
	if len(access.visibleBlocks(allowed)) == 0 {
		return p, errNotFound
	}
	return p, nil
}
