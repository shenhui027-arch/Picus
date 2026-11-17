package sitenotes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Candidate statuses.
const (
	CandidatePending   = "pending"
	CandidateMerged    = "merged"
	CandidateDismissed = "dismissed"
)

// maxCandidates is how many pending candidates the settings page lists, oldest first.
const maxCandidates = 100

// Candidate is a correction someone gave a conversation reply, proposed for the notes. It changes
// nothing until an administrator merges it at the end of the notes.
type Candidate struct {
	ID            int64     `json:"id"`
	Content       string    `json:"content"`
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"`
}

var (
	errCandidateNotFound = errors.New("candidate not found")
	errCandidateHandled  = errors.New("candidate already handled")
)

// tooLong is the error of a merge that would make the notes longer than MaxBytes.
type tooLong struct{ size int }

func (e tooLong) Error() string { return fmt.Sprintf("site notes would be %d bytes", e.size) }

// ProposeIn adds the correction of feedback as a pending candidate, in tx: the caller's
// transaction, which records the feedback.
func (m *Module) ProposeIn(ctx context.Context, tx pgx.Tx, feedbackID int64, user auth.User, content string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO site_note_candidates (feedback_id, content, created_by, created_by_name) VALUES ($1, $2, $3, $4)`,
		feedbackID, content, user.Username, user.DisplayName); err != nil {
		return fmt.Errorf("propose site note: %w", err)
	}
	return nil
}

// WithdrawIn removes the candidates of feedback nobody has handled yet, in tx. A merged or dismissed
// one stays: what an administrator did with it is not undone.
func (m *Module) WithdrawIn(ctx context.Context, tx pgx.Tx, feedbackID int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM site_note_candidates WHERE feedback_id = $1 AND status = 'pending'`, feedbackID); err != nil {
		return fmt.Errorf("withdraw site note candidates: %w", err)
	}
	return nil
}

// Candidates lists the oldest pending candidates, at most maxCandidates, and how many are pending.
func (m *Module) Candidates(ctx context.Context) ([]Candidate, int, error) {
	var total int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM site_note_candidates WHERE status = 'pending'`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count site note candidates: %w", err)
	}
	rows, err := m.pool.Query(ctx, `SELECT id, content, created_by, created_by_name, created_at, status FROM site_note_candidates
		WHERE status = 'pending' ORDER BY created_at, id LIMIT $1`, maxCandidates)
	if err != nil {
		return nil, 0, fmt.Errorf("list site note candidates: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Candidate, error) {
		var c Candidate
		err := row.Scan(&c.ID, &c.Content, &c.CreatedBy, &c.CreatedByName, &c.CreatedAt, &c.Status)
		return c, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list site note candidates: %w", err)
	}
	return items, max(total, len(items)), nil
}

func (m *Module) candidates(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, total, err := m.Candidates(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// Merge appends a pending candidate to the end of the notes and marks it merged; tooLong when the
// notes would be longer than MaxBytes, which changes nothing.
func (m *Module) Merge(ctx context.Context, user auth.User, id int64) (Notes, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return Notes{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	// The notes' row is locked first, as every save takes it, so two merges cannot both append to the same text.
	var current string
	if err := tx.QueryRow(ctx, `SELECT content FROM site_notes WHERE id = 1 FOR UPDATE`).Scan(&current); err != nil {
		return Notes{}, fmt.Errorf("read site notes: %w", err)
	}
	content, err := handle(ctx, tx, user, id, CandidateMerged)
	if err != nil {
		return Notes{}, err
	}
	// An item of its own, on one line: whatever a correction holds cannot pass for a heading or another item.
	merged := strings.TrimSpace(current)
	if merged != "" {
		merged += "\n"
	}
	merged += "- " + strings.Join(strings.Fields(content), " ")
	if len(merged) > MaxBytes {
		return Notes{}, tooLong{size: len(merged)}
	}
	n, err := saveIn(ctx, tx, user, merged, map[string]any{"bytes": len(merged), "candidate": id})
	if err != nil {
		return Notes{}, err
	}
	return n, tx.Commit(ctx)
}

// Dismiss marks a pending candidate dismissed; the notes stay as they are.
func (m *Module) Dismiss(ctx context.Context, user auth.User, id int64) error {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	if _, err := handle(ctx, tx, user, id, CandidateDismissed); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// handle moves a pending candidate to status, with an audit record, and returns its content.
func handle(ctx context.Context, tx pgx.Tx, user auth.User, id int64, status string) (string, error) {
	var content, was string
	err := tx.QueryRow(ctx, `SELECT content, status FROM site_note_candidates WHERE id = $1 FOR UPDATE`, id).Scan(&content, &was)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errCandidateNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read site note candidate: %w", err)
	}
	if was != CandidatePending {
		return "", errCandidateHandled
	}
	if _, err := tx.Exec(ctx, `UPDATE site_note_candidates SET status = $2, handled_by = $3, handled_at = now() WHERE id = $1`,
		id, status, user.Username); err != nil {
		return "", fmt.Errorf("handle site note candidate: %w", err)
	}
	action := map[string]string{CandidateMerged: "site_notes.candidate.merge", CandidateDismissed: "site_notes.candidate.dismiss"}[status]
	if err := auth.AuditIn(ctx, tx, user.Username, action, "site_note_candidate:"+strconv.FormatInt(id, 10)); err != nil {
		return "", err
	}
	return content, nil
}

func (m *Module) merge(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := candidateID(w, r)
	if !ok {
		return
	}
	n, err := m.Merge(r.Context(), user, id)
	var long tooLong
	if errors.As(err, &long) {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "investigate.candidate_too_long",
			fmt.Sprintf("并入后环境说明有 %d 字节，超过上限 %d 字节，请先精简环境说明", long.size, MaxBytes),
			map[string]any{"max": MaxBytes, "size": long.size})
		return
	}
	if m.candidateFailed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, n)
}

func (m *Module) dismiss(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := candidateID(w, r)
	if !ok {
		return
	}
	if m.candidateFailed(w, r, m.Dismiss(r.Context(), user, id)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func candidateID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.candidate_not_found", "候选条目不存在")
		return 0, false
	}
	return id, true
}

// candidateFailed answers for err and reports whether there was one.
func (m *Module) candidateFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errCandidateNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.candidate_not_found", "候选条目不存在")
	case errors.Is(err, errCandidateHandled):
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.candidate_handled", "这条候选已经处理过了，请刷新")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
	return true
}
