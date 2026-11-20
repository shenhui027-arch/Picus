package amconfig

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"picus/internal/auth"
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
	_, err := db.Exec(ctx, "UPDATE alertmanager_residual SET status=$2, entries=$3 WHERE id=$1", id, status, entries)
	return err
}

func (s *Store) imports(ctx context.Context) ([]importRecord, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, kind, status, source, created_at, created_by, report,
		cardinality(channel_ids), jsonb_array_length(entries), rolled_back_at,
		COALESCE(kind='import' AND rolled_back_at IS NULL AND id=(
			SELECT max(id) FROM alertmanager_residual WHERE status='applied'
		), false)
		FROM alertmanager_residual ORDER BY id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []importRecord{}
	for rows.Next() {
		var item importRecord
		if err := rows.Scan(&item.ID, &item.Kind, &item.Status, &item.Source, &item.CreatedAt, &item.CreatedBy,
			&item.Report, &item.Channels, &item.EntryCount, &item.RolledBackAt, &item.CanRollback); err != nil {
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
