package changeskill

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Published is a published revision as a change run reads it (PR 3): only from the database row,
// by its frozen content digest, never from the skill directory copy.
type Published struct {
	ID          int64
	SkillName   string
	Revision    int
	Component   string
	Digest      string
	Executable  bool
	Plan        Plan
	AuthorID    int64
	ReviewerID  int64
	PublishedAt time.Time
}

// ErrNotPublished means the revision is a draft or archived (a run of an archived revision that
// already started goes on: it holds the digest; a new one cannot start).
var ErrNotPublished = errors.New("revision is not published")

// ReadPublished reads revision id in tx with FOR SHARE, refusing anything not published
// (ErrNotPublished; pgx.ErrNoRows when there is no such row).
func ReadPublished(ctx context.Context, tx pgx.Tx, id int64) (Published, error) {
	var p Published
	var status string
	var reviewer *int64
	var publishedAt *time.Time
	err := tx.QueryRow(ctx, `SELECT id, skill_name, revision, component, content_digest, executable,
		plan, author_id, reviewer_id, published_at, status FROM change_skill_revisions WHERE id = $1 FOR SHARE`, id).
		Scan(&p.ID, &p.SkillName, &p.Revision, &p.Component, &p.Digest, &p.Executable, &p.Plan,
			&p.AuthorID, &reviewer, &publishedAt, &status)
	if err != nil {
		return Published{}, err
	}
	if status != StatusPublished {
		return Published{}, ErrNotPublished
	}
	if reviewer != nil {
		p.ReviewerID = *reviewer
	}
	if publishedAt != nil {
		p.PublishedAt = *publishedAt
	}
	return p, nil
}

// ReadRevisionDigest returns the content digest and status of revision id (no lock): what a
// dispatch compares with the run's digest before every write step.
func ReadRevisionDigest(ctx context.Context, tx pgx.Tx, id int64) (digest, status string, err error) {
	err = tx.QueryRow(ctx, `SELECT content_digest, status FROM change_skill_revisions WHERE id = $1`, id).Scan(&digest, &status)
	return
}
