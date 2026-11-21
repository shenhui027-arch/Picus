package catalogedit

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"picus/internal/catalog"
)

// Edit changes the UI layer: write Value, remove it with Restore, or restore its state at RollbackTo.
type Edit struct {
	Key         string
	Value       any
	Restore     bool
	RollbackTo  int
	BaseVersion *int
}

type Applied struct {
	Key     string
	Version int
	Op      string
}

// Apply commits edits through the same validation, versioning and publication path as the editor.
func (s *Service) Apply(ctx context.Context, dir string, edits []Edit, actor, note string) (_ []Applied, err error) {
	defer func() {
		// Give callers outside this package the same status, code and field errors as the editor.
		var refused *apiError
		if errors.As(err, &refused) {
			err = &catalog.PublishError{Status: refused.status, Code: refused.code, Message: refused.message, Params: refused.params}
		}
	}()
	d, err := editableDomain(dir)
	if err != nil {
		return nil, err
	}
	requests := make([]editRequest, 0, len(edits))
	for _, edit := range edits {
		request := editRequest{key: edit.Key, baseVersion: edit.BaseVersion}
		switch {
		case edit.Value != nil && !edit.Restore && edit.RollbackTo == 0:
			value, err := json.Marshal(edit.Value)
			if err != nil {
				return nil, refusal(http.StatusBadRequest, "invalid_input", "无法编码目录条目的值", map[string]any{"key": edit.Key})
			}
			request.op, request.payload.Value = "put", value
		case edit.Restore && edit.Value == nil && edit.RollbackTo == 0:
			request.op, request.skipMissing = "restore", true
		case edit.RollbackTo > 0 && edit.Value == nil && !edit.Restore:
			request.op = "rollback"
			var layer string
			err := s.pool.QueryRow(ctx, `SELECT id, layer FROM catalog_versions
				WHERE category=$1 AND entry_key=$2 AND version=$3`, dir, edit.Key, edit.RollbackTo).Scan(&request.versionID, &layer)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, versionNotFound()
			}
			if err != nil {
				return nil, err
			}
			if layer != "ui" {
				// A file-only change leaves the UI layer at its preceding UI version.
				err := s.pool.QueryRow(ctx, `SELECT id FROM catalog_versions
					WHERE category=$1 AND entry_key=$2 AND version<$3 AND layer='ui'
					ORDER BY version DESC LIMIT 1`, dir, edit.Key, edit.RollbackTo).Scan(&request.versionID)
				if errors.Is(err, pgx.ErrNoRows) {
					request.op, request.skipMissing = "restore", true
				} else if err != nil {
					return nil, err
				}
			}
		default:
			return nil, refusal(http.StatusBadRequest, "invalid_input", "请为条目指定一种编辑操作", map[string]any{"key": edit.Key})
		}
		requests = append(requests, request)
	}
	result, err := s.commitBatch(ctx, d, requests, actor, note, nil)
	if err != nil {
		return nil, err
	}
	applied := make([]Applied, 0, len(result.Items))
	for _, item := range result.Items {
		applied = append(applied, Applied(item))
	}
	return applied, nil
}

// Layered returns the keys with UI and server file layers, respectively.
func (s *Service) Layered(dir string) (ui, file []string, err error) {
	d, err := domain(dir)
	if err != nil {
		return nil, nil, err
	}
	unlock := catalog.Lock(dir)
	defer unlock()
	entries, err := readEntries(s.root, d)
	if err != nil {
		return nil, nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		layers := entries[key]
		if layers.UI != nil {
			ui = append(ui, key)
		}
		if len(layers.File) != 0 {
			file = append(file, key)
		}
	}
	return ui, file, nil
}
