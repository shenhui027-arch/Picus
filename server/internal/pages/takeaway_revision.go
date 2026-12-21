package pages

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/redact"
)

var errRevisionConflict = errors.New("report revision conflict")

// Only the owner of a private conversation report can adopt a caption.
// No model tool has access to this endpoint. The server takes all content
// except the reviewed sentence from the locked publication.
func (s *Service) reviseTakeaway(w http.ResponseWriter, r *http.Request, user auth.User) {
	var edit struct {
		Version int64  `json:"version"`
		Key     string `json:"key"`
		Text    string `json:"text"`
	}
	if !httpapi.ReadJSON(w, r, &edit) {
		return
	}
	id, _ := positiveID(r.PathValue("id"))
	loc := BlockLocator{ID: id, Version: edit.Version, Key: edit.Key}
	text, hits := redact.String(strings.TrimSpace(edit.Text))
	if !loc.Valid() || hits > 0 || text == "" || !validDraftText(text, headerSummaryLimit) || strings.ContainsAny(text, "{}[]") {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_takeaway", "请提供不含敏感信息或引用标记的简短说明")
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		owner, err := findMutable(ctx, tx, id, user, false)
		if err != nil {
			return err
		}
		if owner.Kind != "conversation" || owner.Visibility != "private" || owner.OwnerID == nil || *owner.OwnerID != user.ID {
			return errForbidden
		}
		current, err := readVersion(ctx, tx, id, 0, user)
		if err != nil {
			return err
		}
		if current.Partial || current.SourceType != "conversation" || current.Snapshot.Header.ConfirmedAt != "" || current.Status == "confirmed" {
			return errForbidden
		}
		if int64(current.Version) != loc.Version {
			return errRevisionConflict
		}
		in, err := publicationByID(ctx, tx, current.SourceType, current.SourceID, id)
		if err != nil {
			return err
		}
		if err := updateTakeaway(&in.Snapshot, loc.Key, text); err != nil {
			return err
		}
		in.Actor, in.CreatedBy = user.Username, &user.ID
		in.PublishKey = fmt.Sprintf("takeaway:%d:%d", id, current.Version+1)
		if err := s.saveVersion(ctx, tx, id, current.Version+1, in); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "pages.takeaway", pageTarget(id), map[string]any{"base_version": loc.Version, "block_key": loc.Key})
	})
	if errors.Is(err, errRevisionConflict) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "pages.revision_conflict", "报告已更新或说明没有变化，请核对最新版本")
	} else if err != nil {
		s.writeError(w, r, err)
	} else {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"version": loc.Version + 1})
	}
}

func updateTakeaway(snapshot *Snapshot, key, text string) error {
	assignSnapshotKeys(snapshot.Blocks)
	for i := range snapshot.Blocks {
		b := &snapshot.Blocks[i]
		if b.Key != key {
			continue
		}
		if b.Takeaway == text {
			return errRevisionConflict
		}
		b.Takeaway = text
		b.Interpolations = slices.DeleteFunc(b.Interpolations, func(v Interpolation) bool { return v.At == "takeaway" })
		return nil
	}
	return errNotFound
}
