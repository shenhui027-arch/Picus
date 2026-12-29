package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/store"
)

type emailView = emailSettings

// Channel is a channel as the API shows it: the webhook address is reduced to a hint and the secret to a flag.
type Channel struct {
	ID            int64         `json:"id"`
	Name          string        `json:"name"`
	Kind          string        `json:"kind"`
	Enabled       bool          `json:"enabled"`
	Target        string        `json:"target"`
	HasSecret     bool          `json:"has_secret"`
	CredentialsOK bool          `json:"credentials_ok"` // false when the current master key cannot open the stored credentials
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
	LastDelivery  *LastDelivery `json:"last_delivery"`
	Email         *emailView    `json:"email,omitempty"`
}

// ChannelRef describes a channel without reading its address or credentials.
type ChannelRef struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Enabled bool   `json:"enabled"`
}

// Channels returns all channel references in id order.
func (s *Service) Channels(ctx context.Context) ([]ChannelRef, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, kind, enabled FROM notify_channels ORDER BY id LIMIT 1000`)
	if err != nil {
		return nil, fmt.Errorf("list channel references: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ChannelRef])
	if err != nil {
		return nil, fmt.Errorf("list channel references: %w", err)
	}
	if items == nil {
		items = []ChannelRef{}
	}
	return items, nil
}

// DeliveryState is the outcome of a delivery, without its message or credentials.
type DeliveryState struct {
	ID          int64          `json:"id"`
	Channel     string         `json:"channel"`
	Recipient   string         `json:"recipient"`
	Status      string         `json:"status"`
	Error       string         `json:"error"`
	ErrorCode   string         `json:"error_code,omitempty"`
	ErrorParams map[string]any `json:"error_params,omitempty"`
}

// Deliveries reads the requested delivery states; removed deliveries are absent.
func (s *Service) Deliveries(ctx context.Context, ids []int64) ([]DeliveryState, error) {
	if len(ids) == 0 {
		return []DeliveryState{}, nil
	}
	return deliveryStates(ctx, s.pool, ids)
}

func deliveryStates(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, ids []int64) ([]DeliveryState, error) {
	rows, err := db.Query(ctx, `SELECT d.id, c.name, d.recipient, d.status, d.error, COALESCE(d.error_info->>'code', ''), d.error_info->'params'
		FROM notify_deliveries d
		JOIN notify_channels c ON c.id = d.channel_id WHERE d.id = ANY($1::bigint[]) ORDER BY d.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("read delivery states: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[DeliveryState])
	if err != nil {
		return nil, fmt.Errorf("read delivery states: %w", err)
	}
	if items == nil {
		items = []DeliveryState{}
	}
	return items, nil
}

type LastDelivery struct {
	Status      string         `json:"status"`
	Event       string         `json:"event"`
	At          time.Time      `json:"at"`
	Error       string         `json:"error"`
	ErrorCode   string         `json:"error_code,omitempty"`
	ErrorParams map[string]any `json:"error_params,omitempty"`
}

// DeliveryAttempt keeps receipt metadata only. Never put the address, payload,
// upstream response body or credentials into this durable history.
type DeliveryAttempt struct {
	Number     int        `json:"number"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Outcome    string     `json:"outcome"`
	ErrorCode  string     `json:"error_code,omitempty"`
	HTTPStatus int        `json:"http_status,omitempty"`
}

type Delivery struct {
	ID                 int64             `json:"id"`
	ChannelID          int64             `json:"channel_id"`
	ChannelName        string            `json:"channel_name"`
	Recipient          string            `json:"recipient"`
	Event              string            `json:"event"`
	IncidentID         *int64            `json:"incident_id"` // null for a test message
	Title              string            `json:"title"`
	Status             string            `json:"status"`
	Attempts           int               `json:"attempts"`
	RetryBlocked       bool              `json:"retry_blocked,omitempty"`
	RetryBlockedReason string            `json:"retry_blocked_reason,omitempty"`
	Error              string            `json:"error"`
	CreatedAt          time.Time         `json:"created_at"`
	SentAt             *time.Time        `json:"sent_at"`
	ErrorCode          string            `json:"error_code,omitempty"`
	ErrorParams        map[string]any    `json:"error_params,omitempty"`
	DeliveryKey        string            `json:"delivery_key,omitempty"`
	DuplicateRisk      bool              `json:"duplicate_risk"`
	AttemptHistory     []DeliveryAttempt `json:"attempt_history"`
}

// channelInput is a create or update request. On update an empty URL keeps the stored address.
type channelInput struct {
	Name        string
	Kind        string // create only
	URL         string
	Secret      string
	ClearSecret bool
	Enabled     *bool // nil: enabled on create, unchanged on update
	Email       *emailSettings
}

// channels lists all channels, or only the one with the given id when it is not zero.
func (s *Service) channels(ctx context.Context, id int64) ([]Channel, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT c.id, c.name, c.kind, c.enabled, c.target_hint, c.has_secret, c.credentials, c.created_at, c.updated_at,
		        d.status, d.event, d.created_at, d.error, COALESCE(d.error_info->>'code', ''), d.error_info->'params'
		   FROM notify_channels c
		   LEFT JOIN LATERAL (SELECT status, event, created_at, error, error_info FROM notify_deliveries
		                       WHERE channel_id = c.id ORDER BY id DESC LIMIT 1) d ON true
		  WHERE $1 = 0 OR c.id = $1
		  ORDER BY c.id
		  LIMIT 1000`, id)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Channel, error) {
		var c Channel
		var last LastDelivery
		var status, event, reason *string
		var at *time.Time
		var sealed []byte
		if err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.Enabled, &c.Target, &c.HasSecret, &sealed, &c.CreatedAt, &c.UpdatedAt,
			&status, &event, &at, &reason, &last.ErrorCode, &last.ErrorParams); err != nil {
			return c, err
		}
		creds, err := s.openCredentials(sealed)
		c.CredentialsOK = err == nil && (c.Kind != kindEmail || creds.Email != nil)
		if c.CredentialsOK && c.Kind == kindEmail {
			c.Email = creds.Email
		}
		if status != nil {
			last.Status, last.Event, last.At, last.Error = *status, *event, *at, *reason
			c.LastDelivery = &last
		}
		return c, nil
	})
}

func (s *Service) createChannel(ctx context.Context, tx pgx.Tx, in channelInput, actor string, detail map[string]any) (int64, error) {
	c := credentials{URL: in.URL, Secret: in.Secret, Email: in.Email}
	hint := targetHint(c.URL)
	if c.Email != nil {
		hint = "smtp://" + net.JoinHostPort(c.Email.Host, fmt.Sprint(c.Email.Port))
	}
	sealed, err := s.sealCredentials(c)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx,
		`INSERT INTO notify_channels (name, kind, enabled, target_hint, has_secret, credentials)
		 VALUES ($1, $2, COALESCE($3::boolean, TRUE), $4, $5, $6) RETURNING id`,
		in.Name, in.Kind, in.Enabled, hint, in.Secret != "", sealed).Scan(&id)
	if err := store.UniqueViolation(err, errNameTaken); err != nil {
		return 0, err
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, "notify.channel.create", fmt.Sprintf("notify_channel:%d", id), detail); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Service) updateChannel(ctx context.Context, id int64, in channelInput, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var kind string
	var sealed []byte
	var enabled bool
	var revision int64
	err = tx.QueryRow(ctx, `SELECT kind, credentials, enabled, target_revision FROM notify_channels WHERE id = $1 FOR UPDATE`, id).
		Scan(&kind, &sealed, &enabled, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if (in.URL != "" && (kind == kindEmail || !targetFits(kind, in.URL))) || (in.Email != nil && kind != kindEmail) {
		return errTargetInvalid
	}
	c, err := s.openCredentials(sealed)
	before := c
	switch {
	case kind == kindEmail:
		c.URL = ""
		if in.Email != nil {
			c.Email = in.Email
		} else if err != nil || c.Email == nil {
			return errCredentialsLost
		}
	case err != nil && in.URL == "":
		return errCredentialsLost
	case err != nil, in.URL != "" && in.URL != c.URL:
		c = credentials{URL: in.URL}
	}
	if in.ClearSecret {
		c.Secret = ""
	} else if in.Secret != "" {
		c.Secret = in.Secret
	}
	toggled := in.Enabled != nil && *in.Enabled != enabled
	changed := reviseTarget(&c, before, &revision, toggled || err != nil)
	if changed {
		reason := "target_changed"
		var retained []string
		if toggled {
			reason = "channel_disabled"
		} else if c.Email != nil && err == nil {
			reason = "recipient_removed"
			retained = c.Email.Recipients
		}
		if err := revokeChannel(ctx, tx, id, reason, retained); err != nil {
			return err
		}
	}
	if sealed, err = s.sealCredentials(c); err != nil {
		return err
	}
	hint := targetHint(c.URL)
	if c.Email != nil {
		hint = "smtp://" + net.JoinHostPort(c.Email.Host, fmt.Sprint(c.Email.Port))
	}
	_, err = tx.Exec(ctx,
		`UPDATE notify_channels
		    SET name = $2, enabled = COALESCE($3::boolean, enabled), target_hint = $4, has_secret = $5, credentials = $6, target_revision = $7, updated_at = now()
		  WHERE id = $1`, id, in.Name, in.Enabled, hint, c.Secret != "", sealed, revision)
	if err := store.UniqueViolation(err, errNameTaken); err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, "notify.channel.update", fmt.Sprintf("notify_channel:%d", id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) deleteChannel(ctx context.Context, id int64, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM notify_channels WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	if err := auth.AuditIn(ctx, tx, actor, "notify.channel.delete", fmt.Sprintf("notify_channel:%d", id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) sealCredentials(c credentials) ([]byte, error) {
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return s.box.Seal(secretPurpose, plain)
}

// deliveries lists deliveries newest first, or only the one with the given id when it is not zero.
func (s *Service) deliveries(ctx context.Context, id int64, limit, offset int) ([]Delivery, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM notify_deliveries WHERE $1 = 0 OR id = $1`, id).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count deliveries: %w", err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT d.id, d.channel_id, c.name, d.recipient, d.event, d.incident_id, d.title, d.status, d.attempts,
		        d.retry_blocked_reason <> '' OR (d.status = 'skipped' AND d.claimed_at IS NOT NULL),
		        d.retry_blocked_reason, d.error, d.created_at, d.sent_at,
		        COALESCE(d.error_info->>'code', ''), d.error_info->'params', COALESCE(d.delivery_key::text, ''),
		        COALESCE(d.error_info->>'code' = 'notify.delivery_unknown', false) OR
		            EXISTS (SELECT 1 FROM notify_delivery_attempts a WHERE a.delivery_id = d.id AND a.outcome = 'unknown'),
		        COALESCE((SELECT jsonb_agg(to_jsonb(a) - 'delivery_id' ORDER BY a.number)
		                FROM notify_delivery_attempts a WHERE a.delivery_id = d.id), '[]'::jsonb)
		   FROM notify_deliveries d JOIN notify_channels c ON c.id = d.channel_id
		  WHERE $1 = 0 OR d.id = $1
		  ORDER BY d.id DESC LIMIT $2 OFFSET $3`, id, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list deliveries: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Delivery])
	return items, total, err
}

// targetHint is the part of an address that is safe to show: the scheme, the host and at most the
// first path segment. A lone path segment may itself be the token, so it is shown only when more follows.
func targetHint(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Scheme == kindIMBot {
		return address // a chat of the IM bot: nothing in it is a credential
	}
	hint := u.Scheme + "://" + u.Host
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case len(segments) > 1:
		return hint + "/" + segments[0] + "/…"
	case u.RawQuery != "" || segments[0] != "":
		return hint + "/…"
	}
	return hint
}

// openCredentials decrypts stored credentials. Any failure, including a malformed payload, means
// they are unusable and need to be entered again.
func (s *Service) openCredentials(sealed []byte) (credentials, error) {
	var c credentials
	plain, err := s.box.Open(secretPurpose, sealed)
	if err != nil {
		return c, errCredentialsLost
	}
	if err := json.Unmarshal(plain, &c); err != nil {
		return c, errCredentialsLost
	}
	return c, nil
}
