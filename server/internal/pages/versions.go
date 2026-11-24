package pages

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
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
	ID         int64     `json:"id"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exported_at"`
	Timezone   string    `json:"timezone"`
	Language   string    `json:"language"`
	Status     string    `json:"status"`
	Object     string    `json:"object,omitempty"`
	Snapshot   Snapshot  `json:"snapshot"`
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
	return versionExport{ID: page.ID, Version: page.Version, ExportedAt: now, Timezone: snapshot.Timezone,
		Language: page.Language, Status: page.Status, Object: page.Object, Snapshot: snapshot}
}
