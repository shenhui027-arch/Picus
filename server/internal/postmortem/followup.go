package postmortem

import (
	"context"
	"crypto/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type actionOwner struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func (m *Module) actionOwners(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, err := m.pool.Query(r.Context(), `SELECT id, username FROM users WHERE NOT disabled ORDER BY username`)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[actionOwner])
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// identifyLegacy assigns temporary IDs in the versioned editor. Replace these with permanent IDs on first save.
func identifyLegacy(items []ActionItem) {
	for i := range items {
		if items[i].ID == "" {
			items[i].ID = "legacy-" + strconv.Itoa(i)
		}
	}
}

// prepareActions runs after locking the postmortem and checking its version. Never trust client timestamps or reviewer.
func prepareActions(ctx context.Context, tx pgx.Tx, current Postmortem, items []ActionItem, user auth.User, now time.Time) error {
	identifyLegacy(current.ActionItems)
	previous := make(map[string]ActionItem, len(current.ActionItems))
	for _, item := range current.ActionItems {
		previous[item.ID] = item
	}
	used := make(map[string]bool, len(items))
	var ownerIDs []int64
	for _, item := range items {
		if item.ID != "" {
			if used[item.ID] {
				return invalid("后续改进的编号不能重复")
			}
			if _, ok := previous[item.ID]; !ok {
				return errConflict
			}
			used[item.ID] = true
		}
		if item.OwnerKind == "user" {
			if item.OwnerUserID <= 0 {
				return invalid("请选择后续改进的负责人")
			}
			ownerIDs = append(ownerIDs, item.OwnerUserID)
		}
	}
	owners := make(map[int64]string, len(ownerIDs))
	if len(ownerIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT id, username FROM users WHERE NOT disabled AND id = ANY($1)`, ownerIDs)
		if err != nil {
			return err
		}
		enabled, err := pgx.CollectRows(rows, pgx.RowToStructByPos[actionOwner])
		if err != nil {
			return err
		}
		for _, owner := range enabled {
			owners[owner.ID] = owner.Username
		}
	}

	for i := range items {
		item := &items[i]
		old := previous[item.ID]
		if item.ID == "" && item.Status == "done" {
			// Older clients may send a completed action without its temporary ID.
			// Match its original text so a legacy completion keeps its recorded time.
			for _, candidate := range current.ActionItems {
				if candidate.Status == "done" &&
					candidate.Text == item.Text && !used[candidate.ID] {
					old = candidate
					item.ID = candidate.ID
					used[candidate.ID] = true
					break
				}
			}
		}
		if item.ID == "" || strings.HasPrefix(item.ID, "legacy-") {
			item.ID = rand.Text()
		}

		switch item.OwnerKind {
		case "":
			if item.OwnerUserID != 0 {
				return invalid("文本负责人不能指定用户编号")
			}
		case "team":
			item.Owner = strings.TrimSpace(item.Owner)
			if item.Owner == "" || item.OwnerUserID != 0 {
				return invalid("团队负责人要填写团队名，且不能指定用户编号")
			}
		case "user":
			if username, ok := owners[item.OwnerUserID]; ok {
				item.Owner = username
			} else if old.OwnerKind == "user" && old.OwnerUserID == item.OwnerUserID {
				item.Owner = old.Owner
			} else {
				return invalid("请选择已启用的负责人")
			}
		default:
			return invalid("负责人类型只能是用户、团队或文本")
		}

		if item.ObservationDays == 0 {
			item.ObservationDays = 7
		}
		switch item.ObservationDays {
		case 7, 14, 30:
		default:
			return invalid("观察期只能是 7、14 或 30 天")
		}
		item.EffectNote = strings.TrimSpace(item.EffectNote)
		switch item.Effect {
		case "":
			if item.EffectNote != "" {
				return invalid("填写复核说明时需要选择复核结论")
			}
		case "effective", "ineffective", "inconclusive":
			if item.EffectNote == "" || tooLong(item.EffectNote, maxEvidenceRunes) {
				return invalid("复核说明需要 1 到 500 字")
			}
		default:
			return invalid("复核结论只能是有效、无效或证据不足")
		}

		item.CompletedAt = nil
		item.ReviewedAt = nil
		item.ReviewedBy = ""
		if item.Status == "open" {
			item.Effect = ""
			item.EffectNote = ""
			continue
		}
		item.CompletedAt = &now
		if old.Status == "done" {
			item.CompletedAt = old.CompletedAt
			if old.ObservationDays == 0 {
				old.ObservationDays = 7
			}
			if item.Text != old.Text || item.Evidence != old.Evidence || item.ObservationDays != old.ObservationDays {
				item.Effect = ""
				item.EffectNote = ""
			}
		}
		if item.Effect == "" {
			continue
		}
		if current.Status != StatusConfirmed || old.Status != "done" || old.CompletedAt == nil || old.CompletedAt.IsZero() || old.CompletedAt.After(now) {
			return invalid("复核需要已确认的复盘及已记录的行动项完成时间")
		}
		if old.Effect == item.Effect && old.EffectNote == item.EffectNote {
			item.ReviewedAt = old.ReviewedAt
			item.ReviewedBy = old.ReviewedBy
		} else {
			item.ReviewedAt = &now
			item.ReviewedBy = user.Username
		}
	}
	return nil
}

// The editor already has the later episodes in its read snapshot. Use the same
// (completed, min(now, end)] interval as the paged follow-up query.
func observeActions(items []ActionItem, later []episode, now time.Time) map[string]observation {
	out := make(map[string]observation)
	for _, item := range items {
		if item.Status != "done" || item.CompletedAt == nil || item.CompletedAt.IsZero() || item.CompletedAt.After(now) {
			continue
		}
		days := item.ObservationDays
		if days == 0 {
			days = 7
		}
		end := item.CompletedAt.Add(time.Duration(days) * 24 * time.Hour)
		o := observation{EndsAt: end, Finished: !end.After(now)}
		for _, e := range later {
			if e.StartedAt.After(*item.CompletedAt) && !e.StartedAt.After(now) && !e.StartedAt.After(end) {
				o.Count++
				if o.LatestAt == nil || o.LatestAt.Before(e.StartedAt) {
					o.LatestAt = &e.StartedAt
				}
			}
		}
		out[item.ID] = o
	}
	return out
}
