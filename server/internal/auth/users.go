package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrUserNotFound  = errors.New("user not found")
	ErrUsernameTaken = errors.New("username is taken")
	// ErrSelfForbidden means an administrator tried to change their own role or state, or reset their own password here.
	ErrSelfForbidden = errors.New("not allowed on your own account")
	// ErrLastAdmin means the change would leave no enabled administrator.
	ErrLastAdmin = errors.New("the last enabled administrator cannot be changed this way")
	// ErrFactoryPassword means a reset tried to reuse the factory password.
	ErrFactoryPassword = errors.New("cannot reset to the factory password")
)

// UserRow is a user as the user management page lists it.
type UserRow struct {
	User
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
	// Sessions counts the sessions that have not expired.
	Sessions int `json:"sessions"`
}

// UserChange holds only the fields to change.
type UserChange struct {
	DisplayName *string
	Role        *string
	Disabled    *bool
}

// OnUserDisabled registers one or more hooks that run inside the transaction that disables the
// account, so other modules can withdraw what that user holds. Register at startup, before serving.
func (s *Service) OnUserDisabled(hooks ...func(ctx context.Context, tx pgx.Tx, actor, username string) error) {
	s.onDisable = append(s.onDisable, hooks...)
}

// OnPasswordReset registers a hook that runs in the reset transaction after sessions are deleted.
// An error from a hook rolls back the whole reset. Register at startup, before serving.
func (s *Service) OnPasswordReset(hook func(ctx context.Context, tx pgx.Tx, actor string, userID int64, username string) error) {
	s.onPasswordReset = append(s.onPasswordReset, hook)
}

// OnDelegationRevoked hooks run once in the transaction that demotes, disables or resets an account.
func (s *Service) OnDelegationRevoked(hooks ...func(ctx context.Context, tx pgx.Tx, actor, username string) error) {
	s.onDelegationRevoked = append(s.onDelegationRevoked, hooks...)
}

func (s *Service) revokeDelegations(ctx context.Context, tx pgx.Tx, actor, username string) error {
	if err := RevokeAPITokensOf(ctx, tx, actor, username); err != nil {
		return err
	}
	for _, hook := range s.onDelegationRevoked {
		if err := hook(ctx, tx, actor, username); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileDelegations consumes the one-time migration markers before the
// queue starts. A failed hook rolls back both its effects and the marker.
func (s *Service) ReconcileDelegations(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE users SET delegation_epoch = 1 WHERE delegation_epoch = -1 RETURNING username`)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := s.revokeDelegations(ctx, tx, "system", name); err != nil {
				return err
			}
		}
		return nil
	})
}

const userRowSelect = `SELECT u.id, u.username, u.display_name, u.role, u.initial_password, u.must_change_password, u.delegation_epoch, u.disabled, u.created_at,
	(SELECT count(*) FROM sessions s WHERE s.user_id = u.id AND s.expires_at > now())
	FROM users u`

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// CanDelegate checks a pinned grant against the live account. In a transaction
// the shared lock orders the write before or after revocation, never across it.
func (u User) CanDelegate(ctx context.Context, db rowQuerier, minRole string) (bool, error) {
	var current User
	err := db.QueryRow(ctx, `SELECT role FROM users WHERE id = $1
		AND delegation_epoch = $2 AND NOT disabled AND NOT must_change_password FOR SHARE`,
		u.ID, u.DelegationEpoch).Scan(&current.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check delegate: %w", err)
	}
	return current.Can(minRole), nil
}

func userRowByID(ctx context.Context, db rowQuerier, id int64) (UserRow, error) {
	var u UserRow
	err := db.QueryRow(ctx, userRowSelect+` WHERE u.id = $1`, id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.InitialPassword, &u.MustChangePassword, &u.DelegationEpoch, &u.Disabled, &u.CreatedAt, &u.Sessions)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserRow{}, ErrUserNotFound
	}
	return u, err
}

// Users lists every account, oldest first.
func (s *Service) Users(ctx context.Context) ([]UserRow, error) {
	rows, err := s.pool.Query(ctx, userRowSelect+` ORDER BY u.id`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := []UserRow{}
	for rows.Next() {
		var u UserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.InitialPassword, &u.MustChangePassword, &u.DelegationEpoch, &u.Disabled, &u.CreatedAt, &u.Sessions); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// Querier is what a pool and a transaction have in common for reading rows.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Approvers lists the enabled accounts that hold at least the operator role, oldest first: everyone
// who may decide an action request, before the rule that nobody decides their own. Only the fields
// of User that say who someone is and what they may do are read.
func Approvers(ctx context.Context, db Querier) ([]User, error) {
	rows, err := db.Query(ctx, `SELECT id, username, display_name, role, delegation_epoch FROM users
		WHERE NOT disabled AND NOT must_change_password AND role IN ('operator', 'admin') ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list approvers: %w", err)
	}
	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (User, error) {
		var u User
		err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.DelegationEpoch)
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("list approvers: %w", err)
	}
	return users, nil
}

// CreateUser adds an account that must change its password at first login. The caller has checked the formats.
func (s *Service) CreateUser(ctx context.Context, actor User, username, displayName, role, password string) (UserRow, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return UserRow{}, fmt.Errorf("hash password: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return UserRow{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	err = tx.QueryRow(ctx,
		`INSERT INTO users (username, display_name, password_hash, role, must_change_password) VALUES ($1, $2, $3, $4, TRUE) RETURNING id`,
		username, displayName, string(hash), role).Scan(&id)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return UserRow{}, ErrUsernameTaken
	}
	if err != nil {
		return UserRow{}, fmt.Errorf("insert user: %w", err)
	}
	if err := AuditDetailIn(ctx, tx, actor.Username, "user.create", username, map[string]any{"role": role}); err != nil {
		return UserRow{}, fmt.Errorf("audit: %w", err)
	}
	row, err := userRowByID(ctx, tx, id)
	if err != nil {
		return UserRow{}, err
	}
	return row, tx.Commit(ctx)
}

// lockTarget locks the enabled administrators (in id order, so concurrent changes cannot deadlock)
// and then the user being changed. It returns that user and how many enabled administrators
// are left besides it.
func lockTarget(ctx context.Context, tx pgx.Tx, id int64) (target UserRow, otherAdmins int, err error) {
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE role = 'admin' AND NOT disabled ORDER BY id FOR UPDATE`)
	if err != nil {
		return UserRow{}, 0, fmt.Errorf("lock administrators: %w", err)
	}
	for rows.Next() {
		var adminID int64
		if err := rows.Scan(&adminID); err != nil {
			rows.Close()
			return UserRow{}, 0, err
		}
		if adminID != id {
			otherAdmins++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return UserRow{}, 0, err
	}
	err = tx.QueryRow(ctx, `SELECT id, username, display_name, role, disabled FROM users WHERE id = $1 FOR UPDATE`, id).
		Scan(&target.ID, &target.Username, &target.DisplayName, &target.Role, &target.Disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserRow{}, 0, ErrUserNotFound
	}
	return target, otherAdmins, err
}

// UpdateUser applies the given fields. Disabling an account also ends its sessions and runs the
// disable hooks. Downgrades and disabling invalidate previous delegations.
// All changes and hook effects commit together.
func (s *Service) UpdateUser(ctx context.Context, actor User, id int64, change UserChange) (UserRow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return UserRow{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	target, otherAdmins, err := lockTarget(ctx, tx, id)
	if err != nil {
		return UserRow{}, err
	}
	next := target
	if change.DisplayName != nil {
		next.DisplayName = *change.DisplayName
	}
	if change.Role != nil {
		next.Role = *change.Role
	}
	if change.Disabled != nil {
		next.Disabled = *change.Disabled
	}
	roleChanged, stateChanged := next.Role != target.Role, next.Disabled != target.Disabled
	if id == actor.ID && (roleChanged || stateChanged) {
		return UserRow{}, ErrSelfForbidden
	}
	wasActiveAdmin := target.Role == "admin" && !target.Disabled
	if wasActiveAdmin && (next.Role != "admin" || next.Disabled) && otherAdmins == 0 {
		return UserRow{}, ErrLastAdmin
	}
	revoke := (next.Disabled && stateChanged) || !next.Can(target.Role)
	if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2, role = $3, disabled = $4,
		delegation_epoch = delegation_epoch + CASE WHEN $5 THEN 1 ELSE 0 END WHERE id = $1`,
		id, next.DisplayName, next.Role, next.Disabled, revoke); err != nil {
		return UserRow{}, fmt.Errorf("update user: %w", err)
	}
	if next.Disabled && stateChanged {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return UserRow{}, fmt.Errorf("end sessions: %w", err)
		}
		for _, hook := range s.onDisable {
			if err := hook(ctx, tx, actor.Username, target.Username); err != nil {
				return UserRow{}, err
			}
		}
	}
	if revoke {
		if err := s.revokeDelegations(ctx, tx, actor.Username, target.Username); err != nil {
			return UserRow{}, err
		}
	}
	if next.DisplayName != target.DisplayName {
		if err := AuditDetailIn(ctx, tx, actor.Username, "user.update", target.Username, nil); err != nil {
			return UserRow{}, fmt.Errorf("audit: %w", err)
		}
	}
	if roleChanged {
		if err := AuditDetailIn(ctx, tx, actor.Username, "user.role", target.Username, map[string]any{"from": target.Role, "to": next.Role}); err != nil {
			return UserRow{}, fmt.Errorf("audit: %w", err)
		}
	}
	if stateChanged {
		action := "user.enable"
		if next.Disabled {
			action = "user.disable"
		}
		if err := AuditDetailIn(ctx, tx, actor.Username, action, target.Username, nil); err != nil {
			return UserRow{}, fmt.Errorf("audit: %w", err)
		}
	}
	row, err := userRowByID(ctx, tx, id)
	if err != nil {
		return UserRow{}, err
	}
	return row, tx.Commit(ctx)
}

// ResetPassword sets a new password the user must change at next login (MustChangePassword), and
// ends all their sessions. It is no longer the factory password, so InitialPassword goes off.
func (s *Service) ResetPassword(ctx context.Context, actor User, id int64, password string) error {
	if password == defaultAdminPassword {
		return ErrFactoryPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var username string
	err = tx.QueryRow(ctx, `SELECT username FROM users WHERE id = $1 FOR UPDATE`, id).Scan(&username)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return fmt.Errorf("lock user: %w", err)
	}
	if id == actor.ID {
		return ErrSelfForbidden
	}
	return s.finishReset(ctx, tx, actor.Username, id, username, hash)
}

// ResetPasswordByName is ResetPassword run from the command line on the platform host, for when no
// administrator can sign in: actor names who did it in the audit log. It does not enable a disabled
// account; disabled says whether this one is.
func (s *Service) ResetPasswordByName(ctx context.Context, actor, username, password string) (disabled bool, err error) {
	if password == defaultAdminPassword {
		return false, ErrFactoryPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return false, fmt.Errorf("hash password: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	err = tx.QueryRow(ctx, `SELECT id, disabled FROM users WHERE username = $1 FOR UPDATE`, username).Scan(&id, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrUserNotFound
	}
	if err != nil {
		return false, fmt.Errorf("lock user: %w", err)
	}
	return disabled, s.finishReset(ctx, tx, actor, id, username, hash)
}

// finishReset stores the new password, which must be changed at next login, ends the user's sessions,
// runs the reset hooks, audits and commits.
func (s *Service) finishReset(ctx context.Context, tx pgx.Tx, actor string, id int64, username string, hash []byte) error {
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, initial_password = FALSE, must_change_password = TRUE,
		delegation_epoch = greatest(delegation_epoch, 0) + 1 WHERE id = $1`, id, string(hash)); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}
	if err := s.revokeDelegations(ctx, tx, actor, username); err != nil {
		return err
	}
	for _, hook := range s.onPasswordReset {
		if err := hook(ctx, tx, actor, id, username); err != nil {
			return err
		}
	}
	if err := AuditDetailIn(ctx, tx, actor, "user.password.reset", username, nil); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return tx.Commit(ctx)
}
