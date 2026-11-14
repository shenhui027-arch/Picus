package inspections

import (
	"context"
	"sort"
	"time"
)

// Failing is the tasks whose latest run failed or found failing checks, newest run first: at most
// limit of them, and how many there are in all.
func (m *Module) Failing(ctx context.Context, limit int) (items []Task, total int, err error) {
	tasks, err := listTasks(ctx, m.pool, nil)
	if err != nil {
		return nil, 0, err
	}
	items = []Task{}
	for _, task := range tasks {
		r := task.LastRun
		if r != nil && (r.Status == "failed" || r.Status == "done" && r.Counts.Fail > 0) {
			items = append(items, task)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i].LastRun, items[j].LastRun
		at, bt := overviewRunTime(a), overviewRunTime(b)
		if at.Equal(bt) {
			return a.ID > b.ID
		}
		return at.After(bt)
	})
	total = len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return items, total, nil
}

func overviewRunTime(r *Run) time.Time {
	if r.StartedAt != nil {
		return *r.StartedAt
	}
	return r.CreatedAt
}
