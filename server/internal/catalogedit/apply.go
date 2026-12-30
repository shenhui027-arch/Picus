package catalogedit

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/jackc/pgx/v5"

	"picus/internal/catalog"
	"picus/internal/redact"
)

// Edit changes the UI layer: write Value, remove it with Restore, or restore its state at RollbackTo.
type Edit struct {
	Key                 string
	Value               any
	Restore             bool
	RollbackTo          int
	BaseVersion         *int
	ProposalExecutionID string
	Dependency          *EntryDependency
}

// EntryDependency binds one effective catalog entry used during verification.
type EntryDependency struct {
	Dir    string `json:"dir"`
	Key    string `json:"key"`
	SHA256 string `json:"sha256"`
	// Reconstructed from the verified payload at execution time.
	CandidateYAML string `json:"-"`
}

type Applied struct {
	Key     string
	Version int
	Op      string
}

// ConfirmEntry is read-only. External publication precedes its ledger row.
// For local domains activation follows commit, so a receipt alone cannot
// prove the process has switched. Only an absent receipt returns false, nil.
func (s *Service) ConfirmEntry(ctx context.Context, executionID, dir, key string, version int, actor string) (bool, error) {
	d, err := editableDomain(dir)
	if err != nil {
		return false, err
	}
	unlock := catalog.Lock(dir)
	defer unlock()
	tx, err := s.begin(ctx, dir)
	if err != nil {
		return false, err
	}
	defer rollbackTx(ctx, tx)
	found, err := proposalRecorded(ctx, tx, executionID, dir, key, version, actor)
	if err != nil {
		return false, err
	}
	unconfirmed := errors.New("目录回执与执行目标或生效状态不一致")
	if !found {
		var other bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_versions WHERE proposal_execution_id=$1::uuid)`, executionID).Scan(&other); err != nil {
			return false, err
		}
		if other {
			return false, unconfirmed
		}
		return false, nil
	}
	if d.Publish != nil {
		return true, nil
	}
	latest, err := EntryVersion(ctx, tx, dir, key)
	if err != nil {
		return false, err
	}
	if latest.Version != version || dir != "redaction" {
		return false, unconfirmed
	}
	// Compare the whole verified snapshot with the loaded redactor. A stale
	// or not-yet-activated snapshot must never trigger a reload here.
	saved, err := fingerprints(ctx, tx, dir)
	if err != nil {
		return false, err
	}
	if saved[uiPath(key)].hash == "" {
		return false, unconfirmed
	}
	tmp, err := copyCategory(s.root, dir)
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	files, err := catalog.SiteFiles(tmp, dir)
	if err != nil {
		return false, err
	}
	if len(files) != len(saved) {
		return false, unconfirmed
	}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(tmp, dir, file.Path))
		if err != nil {
			return false, err
		}
		if sha(data) != saved[file.Path].hash {
			return false, unconfirmed
		}
	}
	if !redact.SiteActive(tmp) {
		return false, unconfirmed
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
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
		if len(edits) > 1 && (edit.ProposalExecutionID != "" || edit.Dependency != nil) {
			return nil, refusal(http.StatusBadRequest, "invalid_input", "审批执行仅允许一条目录变更", nil)
		}
		request := editRequest{key: edit.Key, baseVersion: edit.BaseVersion, proposalExecutionID: edit.ProposalExecutionID, dependency: edit.Dependency}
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
