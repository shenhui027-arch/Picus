package pages

import (
	"context"
	"errors"
	"maps"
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
	if p.SourceType == "inspection_run" {
		// The chat transaction stores a fixed-version reference, not a copy of the block.
		// Keep its source and version alive until that reference is visible to retention.
		var locked int64
		err := db.QueryRow(ctx, `SELECT p.id FROM pages p JOIN page_versions v ON v.page_id = p.id
			WHERE p.id = $1 AND v.version = $2 FOR KEY SHARE OF p, v`, id, version).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return p.lookupBlock, nil
}

func (p *pageDetail) lookupBlock(key string, part BlockSlice) (any, bool) {
	for _, b := range p.Snapshot.Blocks {
		if b.Key == key && !p.hiddenBlocks[key] {
			data := record(b.Data)
			scoped := part.Field != ""
			if !scoped && b.Type == "table" {
				b.Interpolations = visibleTableInterpolations(b.Interpolations)
				b.Data = choose(visibleTableData(b.Data), "columns", "rows")
			}
			if !scoped && b.Type == "visual_canvas" {
				b.Interpolations = visibleTableInterpolations(b.Interpolations)
				b.Data = lookupVisualCanvasData(b.Data)
			}
			if scoped {
				var ok bool
				b.Data, ok = part.project(b)
				if !ok {
					return nil, false
				}
			}
			if data["binding"] != nil {
				// Never send row identities, filters or lookup metadata as part of a question.
				view := maps.Clone(record(b.Data))
				delete(view, "binding")
				if binding := p.sliceBinding(b, record(data["binding"])); binding != nil {
					view["binding"] = binding
				}
				b.Data = view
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
