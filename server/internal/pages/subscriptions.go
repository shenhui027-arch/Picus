package pages

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type subscriptionNotifier interface {
	PageTarget(context.Context, pgx.Tx, int64, int64, int64) (channelID, bindingID int64, err error)
	QueuePagePublication(context.Context, pgx.Tx, int64, int) error
}

func (s *Service) UseSubscriptions(notifier subscriptionNotifier) { s.subscriptions = notifier }

type subscriptionStatus struct {
	Subscribed   bool   `json:"subscribed"`
	TargetStatus string `json:"target_status"`
}

func (s *Service) subscription(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	ctx := r.Context()
	out := subscriptionStatus{TargetStatus: "missing_target"}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		subscribe := r.Method == http.MethodPut
		if subscribe {
			// Lock the same page row as Publish so the subscription cannot race its first version.
			if err := tx.QueryRow(ctx, `SELECT id FROM pages WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
				return err
			}
		}
		page, err := readVersion(ctx, tx, id, 0, user)
		if err != nil {
			return err
		}
		var channel, binding int64
		err = tx.QueryRow(ctx, `SELECT COALESCE(channel_id, 0), COALESCE(binding_id, 0)
			FROM page_subscriptions WHERE page_id = $1 AND user_id = $2`, id, user.ID).Scan(&channel, &binding)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out.Subscribed = err == nil
		if s.subscriptions == nil {
			return nil
		}
		if subscribe || !out.Subscribed {
			channel, binding = 0, 0
		} else if channel == 0 || binding == 0 {
			return nil
		}
		channel, binding, err = s.subscriptions.PageTarget(ctx, tx, user.ID, channel, binding)
		if err != nil || channel == 0 {
			return err
		}
		out.TargetStatus = "ready"
		if !subscribe {
			return nil
		}
		changed, err := tx.Exec(ctx, `INSERT INTO page_subscriptions (page_id, user_id, channel_id, binding_id, start_version)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (page_id, user_id) DO UPDATE SET channel_id = EXCLUDED.channel_id, binding_id = EXCLUDED.binding_id
			WHERE (page_subscriptions.channel_id, page_subscriptions.binding_id)
				IS DISTINCT FROM (EXCLUDED.channel_id, EXCLUDED.binding_id)`, id, user.ID, channel, binding, page.Version)
		if err != nil {
			return err
		}
		out.Subscribed = true
		if changed.RowsAffected() == 0 {
			return nil
		}
		return auth.AuditIn(ctx, tx, user.Username, "pages.subscribe", pageTarget(id))
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) unsubscribe(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		s.writeError(w, r, errNotFound)
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Cancel even if the subscriber has since lost page access.
		deleted, err := tx.Exec(ctx, `DELETE FROM page_subscriptions WHERE page_id = $1 AND user_id = $2`, id, user.ID)
		if err != nil || deleted.RowsAffected() == 0 {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "pages.unsubscribe", pageTarget(id))
	})
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// NotificationPage reads with the current account and the same page/version rules as the API.
func (s *Service) NotificationPage(ctx context.Context, tx pgx.Tx, id int64, version int, userID int64) (title, path string, err error) {
	user := auth.User{ID: userID}
	err = tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 AND NOT disabled AND NOT must_change_password`, userID).Scan(&user.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	page, err := readVersion(ctx, tx, id, int64(version), user)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errNotFound) {
		return "", "", nil
	}
	return page.Title, page.VersionPath, err
}
