package imbot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	bindCodeTTL        = 10 * time.Minute
	bindTriesPerWindow = 8
	asksPerMinute      = 5
	bindAlphabet       = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

var errCodeInvalid = errors.New("binding code is invalid or expired")

// errPasswordChangeRequired means the bound account still has a password an administrator set.
// The console refuses it everything until the change, and so does the bot.
var errPasswordChangeRequired = errors.New("the bound account must change its password first")

type rateLimiter struct {
	limit  int
	window time.Duration
	mu     sync.Mutex
	hits   map[string][]time.Time
}

func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string][]time.Time{}
	}
	now := time.Now()
	cutoff := now.Add(-l.window)
	for k, times := range l.hits {
		i := 0
		for i < len(times) && !times[i].After(cutoff) {
			i++
		}
		if i == len(times) {
			delete(l.hits, k)
		} else {
			l.hits[k] = times[i:]
		}
	}
	if len(l.hits[key]) >= l.limit {
		return false
	}
	l.hits[key] = append(l.hits[key], now)
	return true
}

type binding struct {
	ID                         int64
	Platform, IMUserID, IMName string
	UserID                     int64
}

type bindingView struct {
	ID        int64     `json:"id"`
	Platform  string    `json:"platform"`
	IMName    string    `json:"im_name"`
	UserID    int64     `json:"user_id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

func (m *Module) newBindCode(ctx context.Context, platform, imUserID, imName string) (string, error) {
	var code strings.Builder
	bound := big.NewInt(int64(len(bindAlphabet)))
	for i := 0; i < 8; i++ {
		n, err := rand.Int(rand.Reader, bound)
		if err != nil {
			return "", err
		}
		code.WriteByte(bindAlphabet[n.Int64()])
	}
	value := code.String()
	hash := sha256.Sum256([]byte(value))
	_, err := m.pool.Exec(ctx, `INSERT INTO imbot_bind_codes (code_hash, platform, im_user_id, im_name, expires_at)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (platform, im_user_id) DO UPDATE
		SET code_hash = EXCLUDED.code_hash, im_name = EXCLUDED.im_name, expires_at = EXCLUDED.expires_at`,
		hash[:], platform, imUserID, imName, time.Now().Add(bindCodeTTL))
	if err != nil {
		return "", err
	}
	return value, nil
}

func normalizedCode(code string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, code))
}

func lookupCode(ctx context.Context, db rowQuerier, code string) (platform, imUserID, imName string, err error) {
	return lookupCodeIn(ctx, db, code, false)
}

func lookupCodeIn(ctx context.Context, db rowQuerier, code string, lock bool) (platform, imUserID, imName string, err error) {
	code = normalizedCode(code)
	if len(code) != 8 {
		return "", "", "", errCodeInvalid
	}
	hash := sha256.Sum256([]byte(code))
	query := `SELECT platform, im_user_id, im_name FROM imbot_bind_codes WHERE code_hash = $1 AND expires_at > now()`
	if lock {
		query += ` FOR UPDATE`
	}
	err = db.QueryRow(ctx, query, hash[:]).Scan(&platform, &imUserID, &imName)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errCodeInvalid
	}
	return
}

// bindingOf finds the enabled account an IM identity is bound to. It answers
// errPasswordChangeRequired, and nothing else, for an account that must change its password first.
func (m *Module) bindingOf(ctx context.Context, platform, imUserID string) (binding, auth.User, bool, error) {
	var b binding
	err := m.pool.QueryRow(ctx, `SELECT id, platform, im_user_id, im_name, user_id
		FROM imbot_bindings WHERE platform = $1 AND im_user_id = $2`, platform, imUserID).
		Scan(&b.ID, &b.Platform, &b.IMUserID, &b.IMName, &b.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return binding{}, auth.User{}, false, nil
	}
	if err != nil {
		return binding{}, auth.User{}, false, err
	}
	users, err := m.deps.Users.Users(ctx)
	if err != nil {
		return binding{}, auth.User{}, false, err
	}
	for _, user := range users {
		if user.ID == b.UserID && !user.Disabled {
			if user.MustChangePassword {
				return binding{}, auth.User{}, false, errPasswordChangeRequired
			}
			return b, user.User, true, nil
		}
	}
	return binding{}, auth.User{}, false, nil
}

const activeIMChannel = `
	JOIN notify_channels c ON c.id = d.channel_id AND c.enabled AND c.target_revision = d.target_revision
		AND c.kind = 'imbot' AND d.retry_blocked_reason = ''`

const activeIMUser = ` JOIN users u ON u.id = b.user_id AND NOT u.disabled AND NOT u.must_change_password`

// The same incident card can represent multiple channels to one recipient.
// Both group and personal cards require an original delivery. For personal
// cards the current binding must also be in that delivery's snapshot.
const incidentCardTargets = `ARRAY(
	SELECT c.target_hint FROM notify_deliveries d ` + activeIMChannel + `
	WHERE card.kind = 'incident' AND d.event = 'created' AND d.cycle_id = card.cycle_id AND d.incident_id = card.ref_id
		AND (d.status = 'sent' OR d.attempts > 0 OR d.claimed_at IS NOT NULL)
		AND d.created_at <= card.created_at
		AND (card.chat_id <> '' OR EXISTS (
			SELECT 1 FROM imbot_bindings b ` + activeIMUser + `
			WHERE b.platform = card.platform AND b.im_user_id = card.im_user_id AND b.id = ANY(d.bound_binding_ids))))`

// Match the same decoded path as notify.viaBot, including escaped group IDs.
func matchesIMTarget(platform, chat string, addresses ...string) bool {
	if chat == "" {
		chat = "@bound"
	}
	for _, address := range addresses {
		u, err := url.Parse(address)
		if err == nil && u.Scheme == "imbot" && u.Host == platform && strings.TrimPrefix(u.Path, "/") == chat {
			return true
		}
	}
	return false
}

// Recheck each original binding just before sending. Other recipients' platform
// calls can take long enough for the user or the channel to lose access.
func (m *Module) deliveryBinding(ctx context.Context, deliveryID, bindingID int64, platform string) (target, error) {
	var to target
	var address string
	err := m.pool.QueryRow(ctx, `SELECT b.im_user_id, c.target_hint FROM notify_deliveries d `+activeIMChannel+`
		JOIN imbot_bindings b ON b.id = $2 AND b.platform = $3 `+activeIMUser+` WHERE d.id = $1`,
		deliveryID, bindingID, platform).Scan(&to.User, &address)
	if err == nil && !matchesIMTarget(platform, "@bound", address) {
		return target{}, pgx.ErrNoRows
	}
	return to, err
}

type boundUser struct {
	binding
	user auth.User
}

func (m *Module) validBindings(ctx context.Context, platform string) ([]boundUser, error) {
	users, err := m.deps.Users.Users(ctx)
	if err != nil {
		return nil, err
	}
	// An account that must change its password gets no cards, which carry buttons it may not press.
	active := map[int64]auth.User{}
	for _, user := range users {
		if !user.Disabled && !user.MustChangePassword {
			active[user.ID] = user.User
		}
	}
	rows, err := m.pool.Query(ctx, `SELECT id, platform, im_user_id, im_name, user_id
		FROM imbot_bindings WHERE ($1::text = '' OR platform = $1) ORDER BY id`, platform)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []boundUser{}
	for rows.Next() {
		var b binding
		if err := rows.Scan(&b.ID, &b.Platform, &b.IMUserID, &b.IMName, &b.UserID); err != nil {
			return nil, err
		}
		if user, ok := active[b.UserID]; ok {
			if _, _, enabled := m.connectorOf(b.Platform); enabled {
				items = append(items, boundUser{binding: b, user: user})
			}
		}
	}
	return items, rows.Err()
}

func (m *Module) bindingViews(ctx context.Context, userID int64) ([]bindingView, error) {
	rows, err := m.pool.Query(ctx, `SELECT b.id, b.platform, b.im_name, b.user_id, u.username, b.created_at
		FROM imbot_bindings b JOIN users u ON u.id = b.user_id
		WHERE ($1::bigint = 0 OR b.user_id = $1) ORDER BY b.platform, b.id LIMIT 1000`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []bindingView{}
	for rows.Next() {
		var item bindingView
		if err := rows.Scan(&item.ID, &item.Platform, &item.IMName, &item.UserID, &item.Username, &item.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (m *Module) listBindings(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.writeBindings(w, r, 0)
}

func (m *Module) myBindings(w http.ResponseWriter, r *http.Request, user auth.User) {
	m.writeBindings(w, r, user.ID)
}

func (m *Module) writeBindings(w http.ResponseWriter, r *http.Request, userID int64) {
	items, err := m.bindingViews(r.Context(), userID)
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) readCode(w http.ResponseWriter, r *http.Request, user auth.User) (string, bool) {
	if !m.binds.allow(strconv.FormatInt(user.ID, 10)) {
		httpapi.WriteErrorCode(w, http.StatusTooManyRequests, "imbot.too_many_tries", "尝试次数过多，请稍后重试")
		return "", false
	}
	var body struct {
		Code string `json:"code"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return "", false
	}
	return body.Code, true
}

func (m *Module) codeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errCodeInvalid) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "imbot.code_invalid", "绑定码不存在或已过期")
		return
	}
	m.failHTTP(w, r, err)
}

func (m *Module) lookupBinding(w http.ResponseWriter, r *http.Request, user auth.User) {
	code, ok := m.readCode(w, r, user)
	if !ok {
		return
	}
	platform, _, imName, err := lookupCode(r.Context(), m.pool, code)
	if err != nil {
		m.codeError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]string{"platform": platform, "im_name": imName})
}

func (m *Module) confirmBinding(w http.ResponseWriter, r *http.Request, user auth.User) {
	code, ok := m.readCode(w, r, user)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	platform, imUserID, imName, err := lookupCodeIn(ctx, tx, code, true)
	if err != nil {
		m.codeError(w, r, err)
		return
	}
	item := bindingView{Platform: platform, IMName: imName, UserID: user.ID, Username: user.Username}
	err = tx.QueryRow(ctx, `INSERT INTO imbot_bindings (platform, im_user_id, im_name, user_id)
		VALUES ($1, $2, $3, $4) RETURNING id, created_at`, platform, imUserID, imName, user.ID).
		Scan(&item.ID, &item.CreatedAt)
	if err != nil {
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && conflict.Code == "23505" {
			switch conflict.ConstraintName {
			case "imbot_bindings_platform_im_user_id_key":
				httpapi.WriteErrorCode(w, http.StatusConflict, "imbot.im_already_bound", "该 IM 身份已绑定账号")
				return
			case "imbot_bindings_platform_user_id_key":
				httpapi.WriteErrorCode(w, http.StatusConflict, "imbot.user_already_bound", "你的账号在该平台已有绑定，请先解绑")
				return
			}
		}
		m.failHTTP(w, r, err)
		return
	}
	hash := sha256.Sum256([]byte(normalizedCode(code)))
	if _, err = tx.Exec(ctx, `DELETE FROM imbot_bind_codes WHERE code_hash = $1`, hash[:]); err == nil {
		err = auth.AuditDetailIn(ctx, tx, user.Username, "imbot.binding.create", fmt.Sprintf("imbot_binding:%d", item.ID),
			map[string]any{"platform": platform, "im_user_id": imUserID, "im_name": imName})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
	defer cancel()
	if err := m.sendText(notifyCtx, platform, target{User: imUserID}, text(m.language(platform), "bound", plain(user.Username))); err != nil {
		m.logPlatform("send binding confirmation", platform, err)
	}
	httpapi.WriteJSON(w, http.StatusCreated, item)
}

func (m *Module) deleteBinding(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "imbot.binding_not_found", "绑定不存在")
		return
	}
	ctx := r.Context()
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var platform string
	var userID int64
	err = tx.QueryRow(ctx, `SELECT platform, user_id FROM imbot_bindings WHERE id = $1 FOR UPDATE`, id).
		Scan(&platform, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "imbot.binding_not_found", "绑定不存在")
		return
	}
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	if userID != user.ID && !user.Can("admin") {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "imbot.forbidden", "只能删除自己的绑定")
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM imbot_bindings WHERE id = $1`, id); err == nil {
		err = auth.AuditDetailIn(ctx, tx, user.Username, "imbot.binding.delete", fmt.Sprintf("imbot_binding:%d", id),
			map[string]any{"platform": platform})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		m.failHTTP(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
