package jobs

import (
	"cmp"
	"context"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"
)

// Count actual grants, not polls or batches. Even if just one worker frees up at
// a time, each ten slots offer eight turns to high priority and one each to
// normal and background. Unused turns fall back to strict priority.
var turns = [...]int{
	priorityHigh, priorityHigh, priorityHigh, priorityHigh, priorityNormal,
	priorityHigh, priorityHigh, priorityHigh, priorityHigh, priorityBackground,
}

type demand struct {
	ready        int
	oldestWaitMS int64
	priority     int
	last         uint64
}

// Waiting starts when run_at becomes due. A future schedule, a lease or a retry
// in backoff must not accumulate waiting time from the original insertion.
func (q *Queue) due(ctx context.Context) (map[string]demand, error) {
	// Walk the leading keys of jobs_kind_due, then read at most one batch
	// per kind. Queue reports use the same bounded sample as scheduling.
	rows, err := q.pool.Query(ctx, `WITH RECURSIVE kinds(kind) AS (
			SELECT min(kind) FROM jobs
			UNION ALL
			SELECT (SELECT min(j.kind) FROM jobs j WHERE j.kind > k.kind)
			FROM kinds k WHERE k.kind IS NOT NULL
		)
		SELECT k.kind, count(*), trunc(extract(epoch FROM now() - min(head.run_at)) * 1000)::bigint
		FROM kinds k CROSS JOIN LATERAL (
			SELECT run_at FROM jobs WHERE kind = k.kind AND run_at <= now()
			ORDER BY run_at, id LIMIT $1
		) AS head GROUP BY k.kind`, maxWorkers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pending := make(map[string]demand)
	for rows.Next() {
		var kind string
		var d demand
		if err := rows.Scan(&kind, &d.ready, &d.oldestWaitMS); err != nil {
			return nil, err
		}
		d.priority = kindPriority(kind)
		d.last = q.lastServed[kind]
		pending[kind] = d
	}
	return pending, rows.Err()
}

// Within a lane, the least recently served kind goes first. For K continuously
// eligible kinds each gets a turn within K grants to that lane, irrespective of
// the size of its peers' backlogs. FIFO by run_at, id is preserved within a kind.
func (q *Queue) plan(pending map[string]demand, active map[string]int, n int) []string {
	available := maps.Clone(pending)
	bgFree := maxBackgroundWorkers
	nonHigh := 0
	for kind, running := range active {
		priority := kindPriority(kind)
		if priority != priorityHigh {
			nonHigh += running
		}
		if priority == priorityBackground {
			bgFree -= running
		}
	}
	for kind, d := range available {
		if d.priority == priorityBackground {
			d.ready = min(d.ready, maxBackgroundPerKind-active[kind])
			available[kind] = d
		}
	}

	var plan []string
	for i := range n {
		turn := q.served + uint64(i)
		preferred := turns[turn%uint64(len(turns))]
		bestRank := priorityBackground + 1
		var best string
		for kind, d := range available {
			if d.ready <= 0 || (d.priority == priorityBackground && bgFree <= 0) {
				continue
			}
			rank := d.priority
			if rank == preferred {
				rank = -1
			}
			// Slow workers can accumulate across many turns. The last slot
			// goes to due high work, but stays borrowable when none is ready.
			if nonHigh >= maxWorkers-1 && d.priority == priorityHigh {
				rank = -2
			}
			other := available[best]
			if cmp.Or(cmp.Compare(rank, bestRank), cmp.Compare(d.last, other.last),
				cmp.Compare(other.oldestWaitMS, d.oldestWaitMS), cmp.Compare(kind, best)) < 0 {
				best, bestRank = kind, rank
			}
		}
		if bestRank > priorityBackground {
			break
		}
		d := available[best]
		d.last = turn + 1
		d.ready--
		available[best] = d
		if d.priority != priorityHigh {
			nonHigh++
		}
		if d.priority == priorityBackground {
			bgFree--
		}
		plan = append(plan, best)
	}
	return plan
}

// take reserves local worker capacity before returning. Parallel queue instances
// share only the PostgreSQL leases, never local worker counts or turn counters.
func (q *Queue) take(ctx context.Context, n int) ([]row, error) {
	q.takeMu.Lock()
	defer q.takeMu.Unlock()
	q.inFlightMu.Lock()
	active := maps.Clone(q.inFlightByKind)
	q.inFlightMu.Unlock()
	free := maxWorkers
	for _, count := range active {
		free -= count
	}
	n = min(n, free)
	report := !time.Now().Before(q.nextReport)
	if n <= 0 && !report {
		return nil, nil
	}

	pending, err := q.due(ctx)
	if err != nil {
		return nil, err
	}
	if len(pending) == 0 && len(active) == 0 {
		q.served = 0
		clear(q.lastServed)
		return nil, nil
	}
	if report {
		q.nextReport = time.Now().Add(30 * time.Second)
		for kind, d := range pending {
			countKey := "ready"
			if d.ready == maxWorkers {
				countKey = "ready_at_least"
			}
			q.log.Info("job queue", "kind", kind, countKey, d.ready, "oldest_wait_ms", d.oldestWaitMS, "in_flight", active[kind])
		}
		for kind, count := range active {
			if _, ok := pending[kind]; !ok {
				q.log.Info("job queue", "kind", kind, "ready", 0, "oldest_wait_ms", 0, "in_flight", count)
			}
		}
	}

	var claimed []row
	for len(claimed) < n {
		plan := q.plan(pending, active, n-len(claimed))
		if len(plan) == 0 {
			break
		}
		batch, err := q.claim(ctx, plan)
		if err != nil {
			return claimed, err
		}
		claimed = append(claimed, batch...)
		got := make(map[string]int)
		q.inFlightMu.Lock()
		for _, r := range batch {
			q.inFlightByKind[r.kind]++
			active[r.kind]++
			got[r.kind]++
		}
		q.inFlightMu.Unlock()
		// UPDATE RETURNING has no ordering guarantee. Account in grant order,
		// dropping contested kinds for this pass and reusing any unfilled slots.
		for _, kind := range plan {
			if got[kind] == 0 {
				delete(pending, kind)
				continue
			}
			got[kind]--
			q.served++
			q.lastServed[kind] = q.served
			d := pending[kind]
			d.last = q.served
			d.ready--
			pending[kind] = d
		}
		if len(batch) == len(plan) {
			break
		}
	}
	return claimed, nil
}

func (q *Queue) claim(ctx context.Context, plan []string) ([]row, error) {
	rows, err := q.pool.Query(ctx, `UPDATE jobs SET attempt = attempt + 1,
		run_at = now() + make_interval(secs => COALESCE(($3::jsonb ->> kind)::double precision, $2))
		WHERE id IN (
			SELECT picked.id FROM (SELECT kind, count(*) AS quota FROM unnest($1::text[]) AS t(kind) GROUP BY kind) AS wanted
			CROSS JOIN LATERAL (
				SELECT id FROM jobs WHERE kind = wanted.kind AND run_at <= now()
				ORDER BY run_at, id LIMIT wanted.quota FOR UPDATE SKIP LOCKED
			) AS picked
		) RETURNING id, kind, args, attempt, max_attempts`,
		plan, (jobTimeout + leaseMargin).Seconds(), q.leaseMap())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(dbRow pgx.CollectableRow) (row, error) {
		var r row
		err := dbRow.Scan(&r.id, &r.kind, &r.args, &r.attempt, &r.maxAttempts)
		return r, err
	})
}
