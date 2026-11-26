package devices

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/edgeproto"
)

var (
	// ErrTokenInvalid covers an unknown, spent and expired token alike.
	ErrTokenInvalid = errors.New("enrollment token is unknown, used or expired")
	// ErrRevokedCredential means the credential belongs to a removed device.
	ErrRevokedCredential = errors.New("credential of a removed device")
	// ErrUnknownCredential means this database has never seen the credential, for example before a restore.
	ErrUnknownCredential = errors.New("unknown edge credential")
	ErrNotFound          = errors.New("device not found")
)

type store struct {
	pool     *pgxpool.Pool
	onRemove []func(ctx context.Context, tx pgx.Tx, actor string, deviceID int64) error
	// onMerge runs inside the transaction that folds device from into device into (mergeDevices).
	onMerge []func(ctx context.Context, tx pgx.Tx, actor string, from, into int64) error
}

// row is a device as stored; the HTTP layer turns it into a Device with status and health.
type row struct {
	ID          int64
	Name        string
	Facts       edgeproto.HostFacts
	Metrics     *edgeproto.Metrics
	EdgeVersion string
	EnrolledAt  time.Time
	LastSeenAt  *time.Time
	// MachineConflict: see Device.MachineConflict.
	MachineConflict bool
	// Online and now come from the database clock, the one that wrote last_seen_at, so a skewed
	// application clock cannot make a live device look offline or a dead one look alive.
	Online bool
	now    time.Time
}

// rowColumns ends with the online flag and the database time; $1 is the offline window in seconds.
const rowColumns = `id, name, facts, metrics, edge_version, enrolled_at, last_seen_at, machine_conflict,
	(last_seen_at IS NOT NULL AND last_seen_at > now() - make_interval(secs => $1)), now()`

func scanRow(scanner pgx.Row) (row, error) {
	var r row
	var facts, metrics []byte
	if err := scanner.Scan(&r.ID, &r.Name, &facts, &metrics, &r.EdgeVersion, &r.EnrolledAt, &r.LastSeenAt, &r.MachineConflict, &r.Online, &r.now); err != nil {
		return r, err
	}
	if err := json.Unmarshal(facts, &r.Facts); err != nil {
		return r, fmt.Errorf("decode facts of device %d: %w", r.ID, err)
	}
	if metrics != nil {
		r.Metrics = &edgeproto.Metrics{}
		if err := json.Unmarshal(metrics, r.Metrics); err != nil {
			return r, fmt.Errorf("decode metrics of device %d: %w", r.ID, err)
		}
	}
	return r, nil
}

type enrollmentToken struct {
	ID        int64     `json:"id"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	Uses      int       `json:"uses"`
	MaxUses   int       `json:"max_uses"`
	ExpiresAt time.Time `json:"expires_at"`
}

// createToken makes a token that can enroll up to maxUses machines until ttl has passed.
func (s *store) createToken(ctx context.Context, createdBy string, ttl time.Duration, maxUses int) (int64, string, time.Time, error) {
	token, err := randomSecret()
	if err != nil {
		return 0, "", time.Time{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, "", time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	var expiresAt time.Time
	err = tx.QueryRow(ctx,
		`INSERT INTO edge_enrollment_tokens (token_hash, created_by, expires_at, max_uses) VALUES ($1, $2, now() + $3::interval, $4) RETURNING id, expires_at`,
		hash(token), createdBy, fmt.Sprintf("%d seconds", int(ttl.Seconds())), maxUses,
	).Scan(&id, &expiresAt)
	if err != nil {
		return 0, "", time.Time{}, fmt.Errorf("create enrollment token: %w", err)
	}
	if err := auth.AuditIn(ctx, tx, createdBy, "device.enrollment_token.create", fmt.Sprintf("uses %d, expires %s", maxUses, expiresAt.UTC().Format(time.RFC3339))); err != nil {
		return 0, "", time.Time{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, "", time.Time{}, fmt.Errorf("commit enrollment token: %w", err)
	}
	return id, token, expiresAt, nil
}

func (s *store) activeTokens(ctx context.Context) ([]enrollmentToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, created_by, created_at, uses, max_uses, expires_at FROM edge_enrollment_tokens WHERE uses < max_uses AND expires_at > now() ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list enrollment tokens: %w", err)
	}
	defer rows.Close()
	items := make([]enrollmentToken, 0)
	for rows.Next() {
		var token enrollmentToken
		if err := rows.Scan(&token.ID, &token.CreatedBy, &token.CreatedAt, &token.Uses, &token.MaxUses, &token.ExpiresAt); err != nil {
			return nil, err
		}
		items = append(items, token)
	}
	return items, rows.Err()
}

func (s *store) revokeToken(ctx context.Context, id int64, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var uses, maxUses int
	err = tx.QueryRow(ctx,
		`UPDATE edge_enrollment_tokens SET expires_at = now() WHERE id = $1 AND uses < max_uses AND expires_at > now() RETURNING uses, max_uses`, id,
	).Scan(&uses, &maxUses)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, "device.enrollment_token.revoke", fmt.Sprintf("enrollment_token/%d uses %d of %d", id, uses, maxUses)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// enroll spends the token and creates the device with its credential, all or nothing.
func (s *store) enroll(ctx context.Context, token string, facts edgeproto.HostFacts, remote string) (int64, string, error) {
	credential, err := randomSecret()
	if err != nil {
		return 0, "", err
	}
	factsJSON, err := json.Marshal(facts)
	if err != nil {
		return 0, "", err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var uses, maxUses int
	// The row lock taken by UPDATE makes a token race-safe: a second enrollment waits, then re-checks the count.
	err = tx.QueryRow(ctx,
		`UPDATE edge_enrollment_tokens SET uses = uses + 1 WHERE token_hash = $1 AND uses < max_uses AND expires_at > now() RETURNING uses, max_uses`,
		hash(token)).Scan(&uses, &maxUses)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", ErrTokenInvalid
	}
	if err != nil {
		return 0, "", fmt.Errorf("spend enrollment token: %w", err)
	}
	// A second Edge of a machine that is already a device joins that device.
	deviceID, err := s.placeAgent(ctx, tx, facts)
	if err != nil {
		return 0, "", err
	}
	if deviceID == 0 {
		if err := tx.QueryRow(ctx, `INSERT INTO devices (name, facts, machine_id) VALUES ($1, $2, $3) RETURNING id`,
			facts.Hostname, factsJSON, facts.MachineID).Scan(&deviceID); err != nil {
			return 0, "", fmt.Errorf("create device: %w", err)
		}
	}
	var agentID int64
	if err := tx.QueryRow(ctx, `INSERT INTO edge_agents (device_id, runtime, machine_id, boot_id, hostname, facts)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		deviceID, agentRuntime(facts), facts.MachineID, facts.BootID, facts.Hostname, factsJSON).Scan(&agentID); err != nil {
		return 0, "", fmt.Errorf("create edge agent: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO edge_credentials (secret_hash, agent_id) VALUES ($1, $2)`, hash(credential), agentID); err != nil {
		return 0, "", fmt.Errorf("create edge credential: %w", err)
	}
	if err := s.refreshDevice(ctx, tx, deviceID); err != nil {
		return 0, "", err
	}
	if err := auth.AuditIn(ctx, tx, "edge:"+facts.Hostname, "device.enroll", fmt.Sprintf("device/%d %s from %s, token use %d of %d", deviceID, facts.Hostname, remote, uses, maxUses)); err != nil {
		return 0, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, "", fmt.Errorf("commit enrollment: %w", err)
	}
	return deviceID, credential, nil
}

// agentByCredential returns the agent a credential belongs to, its device and the device's name.
func (s *store) agentByCredential(ctx context.Context, credential string) (agentID, deviceID int64, name string, err error) {
	secretHash := hash(credential)
	err = s.pool.QueryRow(ctx,
		`SELECT a.id, d.id, d.name FROM edge_credentials c JOIN edge_agents a ON a.id = c.agent_id
		JOIN devices d ON d.id = a.device_id WHERE c.secret_hash = $1`, secretHash,
	).Scan(&agentID, &deviceID, &name)
	if !errors.Is(err, pgx.ErrNoRows) {
		return agentID, deviceID, name, err
	}
	var revoked bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM edge_revoked_credentials WHERE secret_hash = $1)`, secretHash,
	).Scan(&revoked); err != nil {
		return 0, 0, "", err
	}
	if revoked {
		return 0, 0, "", ErrRevokedCredential
	}
	return 0, 0, "", ErrUnknownCredential
}

// list returns every device and the database time the answer is relative to.
func (s *store) list(ctx context.Context) ([]row, time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+rowColumns+` FROM devices ORDER BY name, id`, edgeproto.OfflineAfter.Seconds())
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, time.Time{}, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if len(out) > 0 {
		return out, out[0].now, nil
	}
	var now time.Time
	if err := s.pool.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return nil, time.Time{}, fmt.Errorf("read database time: %w", err)
	}
	return out, now, nil
}

func (s *store) get(ctx context.Context, id int64) (row, error) {
	r, err := scanRow(s.pool.QueryRow(ctx, `SELECT `+rowColumns+` FROM devices WHERE id = $2`, edgeproto.OfflineAfter.Seconds(), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// remove revokes the credentials of every Edge of the device, deletes the device, runs the
// removal hooks, and writes the audit entry in one transaction. It returns the removed agents, whose
// tunnels the caller closes.
func (s *store) remove(ctx context.Context, id int64, actor string) ([]int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `INSERT INTO edge_revoked_credentials (secret_hash, device_id, agent_id)
		SELECT c.secret_hash, a.device_id, a.id FROM edge_credentials c JOIN edge_agents a ON a.id = c.agent_id
		WHERE a.device_id = $1
		ON CONFLICT (secret_hash) DO NOTHING RETURNING agent_id`, id)
	if err != nil {
		return nil, err
	}
	agents, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	var name string
	err = tx.QueryRow(ctx, `DELETE FROM devices WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	for _, hook := range s.onRemove {
		if err := hook(ctx, tx, actor, id); err != nil {
			return nil, err
		}
	}
	if err := auth.AuditIn(ctx, tx, actor, "device.remove", fmt.Sprintf("device/%d %s", id, name)); err != nil {
		return nil, err
	}
	return agents, tx.Commit(ctx)
}

// update runs an UPDATE of one device row. It returns ErrNotFound when no row matched: the device
// was removed while its tunnel was still open.
func (s *store) update(ctx context.Context, sql string, args ...any) error {
	tag, err := s.pool.Exec(ctx, sql, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *store) touch(ctx context.Context, id int64) error {
	return s.update(ctx, `UPDATE devices SET last_seen_at = now() WHERE id = $1`, id)
}

func (s *store) saveHello(ctx context.Context, id int64, hello edgeproto.Hello) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE devices SET edge_version = $2, last_seen_at = now() WHERE id = $1`, id, hello.EdgeVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `INSERT INTO device_events (device_id, at, kind)
		SELECT $1, now(), 'online'
		WHERE (SELECT kind FROM device_events WHERE device_id = $1 AND kind IN ('online', 'offline')
			ORDER BY at DESC, id DESC LIMIT 1) IS DISTINCT FROM 'online'`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Grant changes closer together than this share one history row, so an Edge that flips its
// reported grants, faulty or hostile, writes at most one row a minute and loses none of them.
const scopeEventGap = time.Minute

func (s *store) saveFacts(ctx context.Context, id int64, facts edgeproto.HostFacts) error {
	raw, err := json.Marshal(facts)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var previous []byte
	err = tx.QueryRow(ctx, `SELECT facts FROM devices WHERE id = $1 FOR UPDATE`, id).Scan(&previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var old edgeproto.HostFacts
	if err := json.Unmarshal(previous, &old); err != nil {
		// Unreadable old facts make the new report the baseline.
		old = edgeproto.HostFacts{}
	}
	if _, err := tx.Exec(ctx, `UPDATE devices SET facts = $2, name = $3, last_seen_at = now() WHERE id = $1`, id, raw, facts.Hostname); err != nil {
		return err
	}
	if changed := changedGrants(old, facts); len(changed) > 0 {
		// Within scopeEventGap of the last scope row the change joins that row instead of adding
		// one: every grant that changed stays in the history, a flapping Edge still writes one row.
		if _, err := tx.Exec(ctx, `WITH merged AS (
				UPDATE device_events SET at = now(), changed = ARRAY(
					SELECT g FROM unnest(changed || $2::text[]) AS g GROUP BY g
					ORDER BY array_position(ARRAY['actions', 'terminal', 'containers'], g))
				WHERE id = (SELECT id FROM device_events WHERE device_id = $1 AND kind = 'scope'
					AND at > now() - make_interval(secs => $3) ORDER BY at DESC, id DESC LIMIT 1)
				RETURNING id)
			INSERT INTO device_events (device_id, kind, changed)
			SELECT $1, 'scope', $2 WHERE NOT EXISTS (SELECT 1 FROM merged)`, id, changed, scopeEventGap.Seconds()); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// changedGrants names the grants (actions, terminal, containers) that differ between two reports.
// A grant reported for the first time, after enrollment or an Edge upgrade, is a baseline, not a change.
func changedGrants(old, new edgeproto.HostFacts) []string {
	var changed []string
	compare := func(name string, before, after any) {
		oldJSON, _ := json.Marshal(before)
		newJSON, _ := json.Marshal(after)
		if !bytes.Equal(oldJSON, newJSON) {
			changed = append(changed, name)
		}
	}
	if old.Scope != nil && new.Scope != nil {
		compare("actions", old.Scope, new.Scope)
	}
	if old.Terminal != nil && new.Terminal != nil {
		before, after := *old.Terminal, *new.Terminal
		// Unavailable is runtime state, not authorization.
		before.Unavailable, after.Unavailable = "", ""
		compare("terminal", before, after)
	}
	if old.Containers != nil && new.Containers != nil {
		if old.Containers.Enabled != new.Containers.Enabled || old.Containers.Configured != new.Containers.Configured {
			changed = append(changed, "containers")
		}
	}
	return changed
}

func (s *store) onlineDevices(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT device_id FROM (
		SELECT DISTINCT ON (device_id) device_id, kind FROM device_events
		WHERE kind IN ('online', 'offline') ORDER BY device_id, at DESC, id DESC
	) latest WHERE kind = 'online'`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// markOffline records that the device went silent at its last frame, unless it is already recorded
// offline, was removed, or was heard from within the last silence (a reconnect that raced the caller).
func (s *store) markOffline(ctx context.Context, id int64, silence time.Duration) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO device_events (device_id, at, kind)
		SELECT d.id, COALESCE(d.last_seen_at, now()), 'offline' FROM devices d
		WHERE d.id = $1 AND (d.last_seen_at IS NULL OR d.last_seen_at < now() - make_interval(secs => $2))
			AND (SELECT kind FROM device_events WHERE device_id = d.id AND kind IN ('online', 'offline')
				ORDER BY at DESC, id DESC LIMIT 1) = 'online'`, id, silence.Seconds())
	return err
}

// events returns the device's Edge events since a time, newest first.
func (s *store) events(ctx context.Context, deviceID int64, since time.Time, limit int) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT at, kind, changed FROM device_events
		WHERE device_id = $1 AND at >= $2 ORDER BY at DESC, id DESC LIMIT $3`, deviceID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Event, 0)
	for rows.Next() {
		var event Event
		if err := rows.Scan(&event.At, &event.Kind, &event.Changed); err != nil {
			return nil, err
		}
		items = append(items, event)
	}
	return items, rows.Err()
}

func (s *store) saveMetrics(ctx context.Context, id int64, metrics edgeproto.Metrics) error {
	raw, err := json.Marshal(metrics)
	if err != nil {
		return err
	}
	return s.update(ctx, `UPDATE devices SET metrics = $2, last_seen_at = now() WHERE id = $1`, id, raw)
}

func (s *store) exists(ctx context.Context, id int64) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, id).Scan(&found)
	return found, err
}

func randomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
