package amconfig

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"picus/internal/secrets"
)

const residualPurpose = "alertmanager.residual"

type Store struct {
	Pool *pgxpool.Pool
	Box  *secrets.Box
}

func (s *Store) Save(ctx context.Context, tx pgx.Tx, residual string, report []ReportItem, actor string) (int64, error) {
	sealed, err := s.Box.Seal(residualPurpose, []byte(residual))
	if err != nil {
		return 0, err
	}
	summary, err := json.Marshal(report)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO alertmanager_residual (sealed, report, created_by)
		VALUES ($1, $2, $3) RETURNING id`, sealed, summary, actor).Scan(&id)
	return id, err
}

func (s *Store) Latest(ctx context.Context) (residual string, id int64, err error) {
	var sealed []byte
	err = s.Pool.QueryRow(ctx, `SELECT sealed, id FROM alertmanager_residual ORDER BY id DESC LIMIT 1`).Scan(&sealed, &id)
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
