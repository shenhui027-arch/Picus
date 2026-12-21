package pages

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// BlockLocator is a coordinate, never a grant. Version zero ("latest") is
// intentionally invalid so a subsequent publication cannot change a question.
type BlockLocator struct {
	ID      int64  `json:"id"`
	Version int64  `json:"version"`
	Key     string `json:"key"`
}

func (b BlockLocator) Valid() bool {
	return b.ID > 0 && b.Version > 0 && b.Version <= 1<<31-1 && len(b.Key) <= 256 && strings.TrimSpace(b.Key) != ""
}

type BlockSlice struct {
	Field    string
	Rows     []int
	From, To *int64
}

type BlockLookup func(key string, part BlockSlice) (any, bool)

// ReadBlockLookup returns only the projection visible to this reader. Never
// expose the source catalog, other blocks, or the unfiltered stored document.
func ReadBlockLookup(ctx context.Context, db pageQuerier, user auth.User, id, version int64) (BlockLookup, error) {
	if id <= 0 || version <= 0 || version > 1<<31-1 {
		return nil, nil
	}
	p, err := readFixedVersion(ctx, db, id, version, user)
	if errors.Is(err, errNotFound) || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errVersionUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return p.lookupBlock, nil
}

func (p *pageDetail) lookupBlock(key string, part BlockSlice) (any, bool) {
	for _, b := range p.Snapshot.Blocks {
		if b.Key == key && !p.hiddenBlocks[key] {
			scoped := part.Field != ""
			if !scoped && b.Type == "table" && len(list(record(b.Data)["rows"])) > 0 {
				part.Field = "rows"
				for i := range list(record(b.Data)["rows"]) {
					part.Rows = append(part.Rows, i)
				}
			}
			if part.Field != "" {
				var ok bool
				b.Data, ok = part.project(b)
				if !ok {
					return nil, false
				}
			}
			if scoped {
				// Whole-block annotations and summaries are not interval statistics.
				b.Interpolations = nil
				b.Takeaway = ""
				b.Subject = nil
			}
			return map[string]any{"block": b, "published_at": p.PublishedAt, "timezone": p.Snapshot.Timezone, "period": p.Snapshot.Header.Period, "partial": p.Partial}, true
		}
	}
	return nil, false
}
