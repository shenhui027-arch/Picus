package devices

import (
	"context"
	"time"

	"picus/internal/jobs"
)

// Device events older than this are deleted; the console shows the last 7 days.
const eventRetention = 90 * 24 * time.Hour

const purgeInterval = time.Hour
const purgeLimit = 5000 // rows per statement

type purgeArgs struct{}

func (purgeArgs) Kind() string { return "device_events_purge" }

type purgeWorker struct{ s *store }

func (w purgeWorker) Work(ctx context.Context, _ *jobs.Job[purgeArgs]) error {
	return w.s.purgeEvents(ctx)
}

func (s *store) purgeEvents(ctx context.Context) error {
	for {
		tag, err := s.pool.Exec(ctx, `DELETE FROM device_events WHERE id IN (
			SELECT id FROM device_events WHERE at < now() - make_interval(secs => $1) LIMIT $2)`, eventRetention.Seconds(), purgeLimit)
		if err != nil || tag.RowsAffected() < purgeLimit {
			return err
		}
	}
}
