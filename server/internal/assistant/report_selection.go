package assistant

import (
	"encoding/json"
	"unicode/utf8"

	"picus/internal/pages"
)

// Resolve only the user's current turn. Historical context and compaction
// retain coordinates, never a stale copy of permission-dependent report data.
func resolveReportSelections(items []selectionEvidence, load func(int64, int64) (pages.BlockLookup, error)) error {
	cache := make(map[[2]int64]pages.BlockLookup)
	total := 0
	for i, item := range items {
		if r := item.Ref.Report; r != nil {
			if !item.Ref.valid() {
				return errSelectionInvalid
			}
			id := [2]int64{r.ID, r.Version}
			lookup := cache[id]
			if lookup == nil {
				var err error
				lookup, err = load(r.ID, r.Version)
				if err != nil {
					return err
				}
				if lookup == nil {
					return errSelectionInvalid
				}
				cache[id] = lookup
			}
			block, ok := lookup(r.Key, pages.BlockSlice{Field: item.Ref.Field, Rows: item.Ref.Rows, From: item.Ref.FromMS, To: item.Ref.ToMS})
			if !ok {
				return errSelectionInvalid
			}
			raw, err := selectionJSON(block)
			if err != nil {
				return err
			}
			masked := json.RawMessage(redactString(string(raw)))
			if !json.Valid(masked) {
				return errSelectionInvalid
			}
			items[i].Data = masked
		}
		total += utf8.RuneCount(items[i].Data)
		if total > maxAttachedChars {
			return errSelectionTooLarge
		}
	}
	return nil
}
