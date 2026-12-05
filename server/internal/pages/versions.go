package pages

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

var (
	errVersionUnavailable       = errors.New("page version unavailable")
	errPreviousIssueUnavailable = errors.New("previous brief issue unavailable")
)

// Only disclose version availability once the caller can read the page.
func readFixedVersion(ctx context.Context, db pageQuerier, id, version int64, user auth.User) (pageDetail, error) {
	page, err := readVersion(ctx, db, id, version, user)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errNotFound) {
		if _, currentErr := readVersion(ctx, db, id, 0, user); currentErr == nil {
			return pageDetail{}, errVersionUnavailable
		} else {
			return pageDetail{}, currentErr
		}
	}
	return page, err
}

func assignSnapshotKeys(blocks []ResolvedBlock) {
	used := make(map[string]bool, len(blocks))
	occurrences := make(map[string]int)
	for _, block := range blocks {
		used[block.Key] = true
	}
	for i := range blocks {
		block := &blocks[i]
		occurrences[block.Type]++
		if block.Key != "" {
			continue
		}
		base := defaultBlockKey(block.Type, occurrences[block.Type])
		block.Key = base
		for suffix := 2; used[block.Key]; suffix++ {
			block.Key = defaultBlockKey(base, suffix)
		}
		used[block.Key] = true
	}
}

// The latest response uses the saved report count, which excludes page-only hints.
// Explicit versions take a missing count from the version's own stats.
func (p *pageDetail) projectInvestigationHeader(ref string, currentCount *int, rootCause, noFault bool) {
	header := &p.Snapshot.Header
	if p.headerVisible && header.Verdict == "" {
		header.Verdict = InvestigationVerdict(p.Status, rootCause, noFault)
	}
	if p.headerVisible && currentCount != nil {
		header.GapCount = currentCount
	}
	for _, block := range p.Snapshot.Blocks {
		if block.Type != "stats" {
			continue
		}
		for _, raw := range list(record(block.Data)["items"]) {
			item := record(raw)
			if item["ref"] != ref || item["pick"] != "gap_count" {
				continue
			}
			if currentCount != nil {
				item["value"] = *currentCount
			} else if p.headerVisible && header.GapCount == nil {
				if n, ok := numberValue(item["value"]); ok && n >= 0 && float64(int(n)) == n {
					count := int(n)
					header.GapCount = &count
				}
			}
		}
	}
}

var legacyQuantile = regexp.MustCompile(`(?i)\bP[0-9]+(?:\.[0-9]+)?\b`)

func legacyMetricSignal(text, unit, language string) string {
	lower := strings.ToLower(text)
	timeUnit := unitScales[unit].dimension == "time"
	errorRate := strings.Contains(lower, "error rate") || errorRateMetric(lower) || strings.Contains(text, "错误率") || strings.Contains(text, "錯誤率")
	latency := strings.Contains(lower, "latency") || strings.Contains(lower, "duration") || strings.Contains(text, "延迟") || strings.Contains(text, "延遲") || strings.Contains(text, "耗时") || strings.Contains(text, "耗時")
	switch {
	case errorRate && !timeUnit && (!latency || oneOf(unit, "%", "ratio")):
		return reportText(language, "错误率", "錯誤率", "Error rate")
	case latency && (!errorRate || timeUnit), timeUnit && legacyQuantile.MatchString(text):
		quantiles := legacyQuantile.FindAllString(text, -1)
		if len(quantiles) == 1 {
			return strings.ToUpper(quantiles[0]) + " " + reportText(language, "延迟", "延遲", "latency")
		}
		return reportText(language, "延迟", "延遲", "Latency")
	}
	return ""
}

// Project readable labels onto the authorized response of legacy versions.
func labelLegacyMetricCards(snapshot *Snapshot, language string) {
	labels := map[string][]string{}
	for _, block := range snapshot.Blocks {
		data := record(block.Data)
		switch block.Type {
		case "chart", "sparkline":
			if len(block.Refs) == 1 && len(list(data["series"])) == 1 {
				series := record(list(data["series"])[0])
				ref := block.Refs[0]
				unit := str(series["unit"])
				label := cmp.Or(legacyMetricSignal(str(series["label"]), unit, language), legacyMetricSignal(block.Title, unit, language))
				labels[ref] = appendRef(labels[ref], label)
			}
		case "stats":
			if len(block.Refs) == 1 {
				ref := block.Refs[0]
				labels[ref] = appendRef(labels[ref], legacyMetricSignal(block.Title, "", language))
			}
		case "evidence":
			for _, item := range list(data["rows"]) {
				row := record(item)
				observation := record(row["observation"])
				ref := str(row["ref"])
				label := legacyMetricSignal(str(observation["label"]), str(observation["unit"]), language)
				labels[ref] = appendRef(labels[ref], label)
			}
		}
	}
	for i := range snapshot.Blocks {
		block := &snapshot.Blocks[i]
		if !oneOf(block.Type, "stats", "comparison") {
			continue
		}
		data := record(block.Data)
		items := list(data["items"])
		var updated []any
		for j, raw := range items {
			item := record(raw)
			genericKey := str(item["label_key"]) == "pages.metrics.observed"
			genericLabel := oneOf(strings.ToLower(strings.TrimSpace(str(item["label"]))), "", "观测值", "觀測值", "observed value")
			if !genericKey && (str(item["label_key"]) != "" || !genericLabel) {
				continue
			}
			field := item
			if block.Type == "comparison" {
				field = record(item["after"])
			}
			ref, unit, pick := str(field["ref"]), str(field["unit"]), str(field["pick"])
			label := ""
			if !genericLabel {
				label = str(item["label"])
			}
			if label == "" && len(labels[ref]) == 1 {
				label = labels[ref][0]
			}
			if label == "" && len(items) == 1 {
				label = legacyMetricSignal(block.Title, unit, language)
			}
			if label == "" {
				label = legacyMetricSignal(str(record(field["labels"])["__name__"]), unit, language)
			}
			if label == "" && len(items) == 1 {
				label = legacyMetricSignal(snapshot.Header.Title, unit, language)
			}
			if label == "" {
				continue
			}
			if genericLabel && pick == "series.last" {
				label += reportText(language, " 最新", " 最新", " · Latest")
			}
			if updated == nil {
				updated = slices.Clone(items)
			}
			fieldLabel := maps.Clone(item)
			delete(fieldLabel, "label_key")
			delete(fieldLabel, "label_params")
			fieldLabel["label"] = label
			updated[j] = fieldLabel
		}
		if updated != nil {
			block.Data = maps.Clone(data)
			record(block.Data)["items"] = updated
		}
	}
}

func comparePreviousIssue(ctx context.Context, db pageQuerier, id int64, user auth.User) (versionDiff, error) {
	after, err := readVersion(ctx, db, id, 0, user)
	if err != nil {
		return versionDiff{}, err
	}
	if !after.BriefSeries {
		return versionDiff{}, errPreviousIssueUnavailable
	}
	var previousID int64
	err = db.QueryRow(ctx, `SELECT id FROM pages WHERE workflow_id = $1 AND publish_step = $2
		AND id < $3 AND deleted_at IS NULL ORDER BY id DESC LIMIT 1`, after.workflowID, after.publishStep, id).Scan(&previousID)
	if errors.Is(err, pgx.ErrNoRows) {
		return versionDiff{}, errPreviousIssueUnavailable
	}
	if err != nil {
		return versionDiff{}, err
	}
	before, err := readVersion(ctx, db, previousID, 0, user)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errNotFound) {
		return versionDiff{}, errPreviousIssueUnavailable
	}
	if err != nil {
		return versionDiff{}, err
	}
	out := compareVersions(before, after)
	out.BeforePath, out.AfterPath = before.VersionPath, after.VersionPath
	return out, nil
}

func (s *Service) diff(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	query := r.URL.Query()
	previous := query.Get("previous") == "1"
	from, fromOK := versionID(query.Get("from"))
	to, toOK := versionID(query.Get("to"))
	if !previous && (!fromOK || !toOK) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_version", "请选择两个版本")
		return
	}
	var out versionDiff
	err := pgx.BeginTxFunc(r.Context(), s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if previous {
			var err error
			out, err = comparePreviousIssue(r.Context(), tx, id, user)
			return err
		}
		before, err := readFixedVersion(r.Context(), tx, id, from, user)
		if err != nil {
			return err
		}
		after := before
		if from != to {
			after, err = readFixedVersion(r.Context(), tx, id, to, user)
			if err != nil {
				return err
			}
		}
		out = compareVersions(before, after)
		return nil
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

type versionExport struct {
	ID          int64     `json:"id"`
	Version     int       `json:"version"`
	PublishedAt time.Time `json:"published_at"`
	ExportedAt  time.Time `json:"exported_at"`
	Timezone    string    `json:"timezone"`
	Language    string    `json:"language"`
	Status      string    `json:"status"`
	Object      string    `json:"object,omitempty"`
	// TemplateKey lets the document and deck pick their sections without guessing from block keys.
	TemplateKey string   `json:"template_key,omitempty"`
	Snapshot    Snapshot `json:"snapshot"`
}

func (s *Service) exportVersion(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, idOK := positiveID(r.PathValue("id"))
	version, versionOK := versionID(r.PathValue("version"))
	if !idOK || !versionOK {
		s.writeError(w, r, errNotFound)
		return
	}
	page, err := readFixedVersion(r.Context(), s.pool, id, version, user)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, makeVersionExport(page, time.Now().UTC(), s.timezone))
}

func makeVersionExport(page pageDetail, now time.Time, siteZone string) versionExport {
	snapshot := page.Snapshot
	snapshot.Timezone = cmp.Or(siteZone, snapshot.Timezone, "UTC")
	snapshot.Blocks = slices.Clone(snapshot.Blocks)
	for i := range snapshot.Blocks {
		b := &snapshot.Blocks[i]
		b.Fold = false
		if b.Type != "action_list" {
			continue
		}
		items := list(record(b.Data)["items"])
		static := make([]map[string]any, 0, len(items))
		for _, item := range items {
			static = append(static, choose(record(item), "kind", "title", "refs"))
		}
		b.Data = map[string]any{"items": static}
	}
	return versionExport{
		ID: page.ID, Version: page.Version, PublishedAt: page.PublishedAt, ExportedAt: now,
		Timezone: snapshot.Timezone, Language: page.Language, Status: page.Status, Object: page.Object, TemplateKey: MigrateTemplateKey(page.TemplateKey), Snapshot: snapshot,
	}
}
