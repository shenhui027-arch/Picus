package pages

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

var errRevisionConflict = errors.New("report revision conflict")

// Retain the one-caption wire format for open consoles during upgrades.
// Both routes use the same version lock, access check and mutation rules.
func (s *Service) reviseTakeaway(w http.ResponseWriter, r *http.Request, user auth.User) {
	var edit struct {
		Version int64  `json:"version"`
		Key     string `json:"key"`
		Text    string `json:"text"`
	}
	if httpapi.ReadJSON(w, r, &edit) {
		s.editReport(w, r, user, edit.Version, []BlockEdit{{Key: edit.Key, Takeaway: &edit.Text}}, nil, false)
	}
}

func (s *Service) reviseBlocks(preview bool) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, user auth.User) {
		var batch struct {
			Version int64       `json:"version"`
			Edits   []BlockEdit `json:"edits"`
			Order   []string    `json:"order,omitempty"`
		}
		if httpapi.ReadJSON(w, r, &batch) {
			s.editReport(w, r, user, batch.Version, batch.Edits, batch.Order, preview)
		}
	}
}

// A preview only projects the caller's authorized detail. A commit always
// re-reads the locked, immutable publication and re-applies the same edits.
// A stale UI, a removed permission or an intervening confirmation cannot win.
func (s *Service) editReport(w http.ResponseWriter, r *http.Request, user auth.User, version int64, edits []BlockEdit, order []string, preview bool) {
	id, valid := positiveID(r.PathValue("id"))
	if !valid || version <= 0 || version >= (1<<31)-1 || (len(edits) == 0 && len(order) == 0) ||
		len(edits) > MaxCustomTemplateBlocks || len(order) > MaxCustomTemplateBlocks {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_revision", "请检查报告版本和选中的区块")
		return
	}
	ctx := r.Context()
	var diff versionDiff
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
		if current.Partial || current.SourceType != "conversation" || current.Snapshot.Header.ConfirmedAt != "" || current.Status == "confirmed" || current.Snapshot.Header.Review == ReviewConfirmed {
			return errForbidden
		}
		if int64(current.Version) != version {
			return errRevisionConflict
		}
		if preview {
			candidate := current
			candidate.Version++
			if err := ApplyBlockEditsWithOrder(&candidate.Snapshot, edits, order, current.Language); err != nil {
				return err
			}
			diff = compareVersions(current, candidate)
			return nil
		}
		in, err := publicationByID(ctx, tx, current.SourceType, current.SourceID, id)
		if err != nil {
			return err
		}
		if err := ApplyBlockEditsWithOrder(&in.Snapshot, edits, order, current.Language); err != nil {
			return err
		}
		in.Actor, in.CreatedBy = user.Username, &user.ID
		// Rebuild the cover from this version's filtered chart and new titles.
		in.frozenCover = nil
		syncAuthoredBlocks(&in.Document, in.Snapshot.Blocks, edits)
		in.PublishKey = fmt.Sprintf("revision:%d:%d", id, current.Version+1)
		if err := s.saveVersion(ctx, tx, id, current.Version+1, in); err != nil {
			return err
		}
		keys := make([]string, len(edits))
		for i, edit := range edits {
			keys[i] = edit.Key
		}
		auditDetail := map[string]any{"base_version": version, "block_keys": keys, "version": version + 1}
		if len(order) > 0 {
			auditDetail["reordered"] = true
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "pages.revision", pageTarget(id), auditDetail)
	})
	switch {
	case errors.Is(err, errRevisionConflict):
		httpapi.WriteErrorCode(w, http.StatusConflict, "pages.revision_conflict", "报告已更新或内容没有变化，请核对最新版本")
	case errors.Is(err, errInvalidEdit):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "pages.invalid_revision", "修订内容与区块类型、可用数据或文字限制不匹配")
	case err != nil:
		s.writeError(w, r, err)
	case preview:
		httpapi.WriteJSON(w, http.StatusOK, diff)
	default:
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"version": version + 1})
	}
}

// A saved presentation can have generated blocks without a source document
// entry. Keep matching authored fields in sync without rebuilding frozen data.
func syncAuthoredBlocks(doc *Document, blocks []ResolvedBlock, edits []BlockEdit) {
	byKey := map[string]BlockEdit{}
	for _, e := range edits {
		byKey[e.Key] = e
	}
	positions := map[string]int{}
	for i, b := range blocks {
		positions[b.Key] = i
	}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		e, ok := byKey[b.Key]
		if !ok {
			continue
		}
		next := blocks[positions[b.Key]]
		if e.Title != nil {
			b.Title, b.TitleKey = next.Title, ""
		}
		if e.Width != nil {
			b.Width = next.Width
		}
		if e.Kind != nil {
			b.Kind = *e.Kind
		}
		if e.Sort != nil {
			direction := "asc"
			if e.Sort.Desc {
				direction = "desc"
			}
			b.Sort = &Sort{Key: e.Sort.Field, Direction: direction}
		}
	}
}
