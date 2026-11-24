package pages

import (
	"context"
	"errors"
	"fmt"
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

func lockBriefSeries(ctx context.Context, tx pgx.Tx, workflowID int64, publishStep string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		fmt.Sprintf("brief:%d:%s", workflowID, publishStep))
	return err
}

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
			var workflowID *int64
			var publishStep *string
			if err := tx.QueryRow(ctx, `SELECT workflow_id, publish_step FROM pages WHERE id = $1`, id).
				Scan(&workflowID, &publishStep); err != nil {
				return err
			}
			// Take the corresponding publisher's lock before choosing the starting version or issue.
			if workflowID != nil {
				if err := lockBriefSeries(ctx, tx, *workflowID, *publishStep); err != nil {
					return err
				}
			} else if err := tx.QueryRow(ctx, `SELECT id FROM pages WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
				return err
			}
		}
		page, err := readVersion(ctx, tx, id, 0, user)
		if err != nil {
			return err
		}
		var scopePage *int64
		var startVersion *int
		if !page.BriefSeries {
			scopePage, startVersion = &id, &page.Version
		}
		var channel, binding int64
		err = tx.QueryRow(ctx, `SELECT COALESCE(channel_id, 0), COALESCE(binding_id, 0)
			FROM page_subscriptions WHERE user_id = $1 AND
			(page_id = $2 OR (workflow_id = $3 AND publish_step = $4))`,
			user.ID, scopePage, page.workflowID, page.publishStep).Scan(&channel, &binding)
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
		changed, err := tx.Exec(ctx, `INSERT INTO page_subscriptions
			(page_id, workflow_id, publish_step, user_id, channel_id, binding_id, start_version, start_page_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7,
				(SELECT max(id) FROM pages WHERE workflow_id = $2 AND publish_step = $3))
			ON CONFLICT (page_id, workflow_id, publish_step, user_id)
			DO UPDATE SET channel_id = EXCLUDED.channel_id, binding_id = EXCLUDED.binding_id
			WHERE (page_subscriptions.channel_id, page_subscriptions.binding_id)
				IS DISTINCT FROM (EXCLUDED.channel_id, EXCLUDED.binding_id)`,
			scopePage, page.workflowID, page.publishStep, user.ID, channel, binding, startVersion)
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
		deleted, err := tx.Exec(ctx, `DELETE FROM page_subscriptions sub USING pages p WHERE p.id = $1 AND sub.user_id = $2 AND
			(sub.page_id = p.id OR (sub.workflow_id = p.workflow_id AND sub.publish_step = p.publish_step))`, id, user.ID)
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
