package amconfig

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/catalogedit"
	"picus/internal/redact"
	"picus/internal/secrets"
)

const residualPurpose = "alertmanager.residual"

type Store struct {
	Pool *pgxpool.Pool
	Box  *secrets.Box
}

type entryKey struct {
	Dir string `json:"dir"`
	Key string `json:"key"`
}

type importEntry struct {
	entryKey
	Before int `json:"before"`
	After  int `json:"after"`
}

type revertIssue struct {
	Conflicts    []entryKey        `json:"conflicts"`
	Failed       []entryKey        `json:"failed"`
	KeptChannels []ChannelConflict `json:"kept_channels"`
	At           time.Time         `json:"at"`
}

type importRecord struct {
	ID           int64        `json:"id"`
	Kind         string       `json:"kind"`
	Status       string       `json:"status"`
	Source       string       `json:"source"`
	CreatedAt    time.Time    `json:"created_at"`
	CreatedBy    string       `json:"created_by"`
	Report       []ReportItem `json:"report"`
	Channels     int          `json:"channels"`
	EntryCount   int          `json:"entries"`
	RolledBackAt *time.Time   `json:"rolled_back_at"`
	CanRollback  bool         `json:"can_rollback"`
	RevertIssue  *revertIssue `json:"revert_issue"`

	ChannelIDs []int64       `json:"-"`
	Entries    []importEntry `json:"-"`
	Note       string        `json:"-"`
	RollbackOf *int64        `json:"-"`
}

func (s *Store) Save(ctx context.Context, tx pgx.Tx, residual string, row importRecord) (int64, error) {
	sealed, err := s.Box.Seal(residualPurpose, []byte(residual))
	if err != nil {
		return 0, err
	}
	if row.ChannelIDs == nil {
		row.ChannelIDs = []int64{}
	}
	if row.Report == nil {
		row.Report = []ReportItem{}
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO alertmanager_residual
		(sealed, report, created_by, kind, status, source, channel_ids, note, rollback_of)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		sealed, row.Report, row.CreatedBy, row.Kind, row.Status, row.Source, row.ChannelIDs, row.Note, row.RollbackOf).Scan(&id)
	return id, err
}

func (s *Store) Latest(ctx context.Context) (residual string, id int64, err error) {
	return s.latestBefore(ctx, 0)
}

func (s *Store) latestBefore(ctx context.Context, before int64) (residual string, id int64, err error) {
	var sealed []byte
	err = s.Pool.QueryRow(ctx, `SELECT sealed, id FROM alertmanager_residual
		WHERE status='applied' AND ($1::bigint=0 OR id<$1) ORDER BY id DESC LIMIT 1`, before).Scan(&sealed, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	plaintext, err := s.Box.Open(residualPurpose, sealed)
	if err != nil {
		return "", id, err
	}
	return string(plaintext), id, nil
}

func (s *Store) setImportStatus(ctx context.Context, db auth.Execer, id int64, status string, entries []importEntry) error {
	if entries == nil {
		entries = []importEntry{}
	}
	_, err := db.Exec(ctx, "UPDATE alertmanager_residual SET status=$2, entries=$3, revert_issue=NULL WHERE id=$1", id, status, entries)
	return err
}

func (s *Store) hasPending(ctx context.Context) (bool, error) {
	var pending bool
	err := s.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM alertmanager_residual WHERE status='applying')").Scan(&pending)
	return pending, err
}

func (s *Store) pendingOperation(ctx context.Context, id int64) (importRecord, error) {
	row := importRecord{ID: id}
	err := s.Pool.QueryRow(ctx, `SELECT kind, rollback_of, channel_ids FROM alertmanager_residual
		WHERE id=$1 AND status='applying'`, id).Scan(&row.Kind, &row.RollbackOf, &row.ChannelIDs)
	return row, err
}

func (s *Store) writtenEntries(ctx context.Context, note string) ([]importEntry, error) {
	rows, err := s.Pool.Query(ctx, `SELECT v.category, v.entry_key,
		COALESCE((SELECT max(p.version) FROM catalog_versions p
			WHERE p.category=v.category AND p.entry_key=v.entry_key AND p.version<v.version), 0),
		v.version FROM catalog_versions v WHERE v.note=$1 ORDER BY v.id`, note)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []importEntry{}
	for rows.Next() {
		var entry importEntry
		if err := rows.Scan(&entry.Dir, &entry.Key, &entry.Before, &entry.After); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

type versionMark struct {
	Version int
	Note    string
}

func (s *Store) latestMarks(ctx context.Context, dir string) (map[string]versionMark, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT ON (entry_key) entry_key, version, note
		FROM catalog_versions WHERE category=$1 ORDER BY entry_key, version DESC`, dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	marks := make(map[string]versionMark)
	for rows.Next() {
		var key string
		var mark versionMark
		if err := rows.Scan(&key, &mark.Version, &mark.Note); err != nil {
			return nil, err
		}
		marks[key] = mark
	}
	return marks, rows.Err()
}

// matchesWrittenEntry checks if an administrator restored the UI contents of the operation's version.
func (s *Store) matchesWrittenEntry(ctx context.Context, entry importEntry, latest int) (bool, error) {
	var written, current *string
	err := s.Pool.QueryRow(ctx, `SELECT original.after_yaml, newer.after_yaml
		FROM catalog_versions original JOIN catalog_versions newer USING (category, entry_key)
		WHERE original.category=$1 AND original.entry_key=$2 AND original.version=$3 AND newer.version=$4
		  AND newer.version>original.version AND original.layer='ui' AND newer.layer='ui' AND NOT EXISTS (
			SELECT 1 FROM catalog_versions f WHERE f.category=original.category AND f.entry_key=original.entry_key
			  AND f.version>original.version AND f.version<newer.version AND f.layer='file'
		  )`, entry.Dir, entry.Key, entry.After, latest).Scan(&written, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if written == nil || current == nil {
		return written == nil && current == nil, nil
	}
	// Redacted history cannot establish that the actual contents are equal.
	if strings.Contains(*written, redact.Placeholder) || strings.Contains(*current, redact.Placeholder) {
		return false, nil
	}
	expected, err := catalogedit.YAMLValue([]byte(*written))
	if err != nil {
		return false, err
	}
	actual, err := catalogedit.YAMLValue([]byte(*current))
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(expected, actual), nil
}

func (s *Store) imports(ctx context.Context) ([]importRecord, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, kind, status, source, created_at, created_by, report,
		cardinality(channel_ids), jsonb_array_length(entries), rolled_back_at, revert_issue,
		COALESCE(kind='import' AND rolled_back_at IS NULL AND id=(
			SELECT max(id) FROM alertmanager_residual WHERE status='applied'
		) AND NOT EXISTS (SELECT 1 FROM alertmanager_residual WHERE status='applying'), false)
		FROM alertmanager_residual ORDER BY id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []importRecord{}
	for rows.Next() {
		var item importRecord
		if err := rows.Scan(&item.ID, &item.Kind, &item.Status, &item.Source, &item.CreatedAt, &item.CreatedBy,
			&item.Report, &item.Channels, &item.EntryCount, &item.RolledBackAt, &item.RevertIssue, &item.CanRollback); err != nil {
			return nil, err
		}
		if item.Report == nil {
			item.Report = []ReportItem{}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) rollbackTarget(ctx context.Context, id int64) (importRecord, error) {
	var row importRecord
	err := s.Pool.QueryRow(ctx, `SELECT id, source, channel_ids, entries FROM alertmanager_residual
		WHERE id=$1 AND kind='import' AND rolled_back_at IS NULL AND id=(
			SELECT max(id) FROM alertmanager_residual WHERE status='applied'
		)`, id).Scan(&row.ID, &row.Source, &row.ChannelIDs, &row.Entries)
	return row, err
}
