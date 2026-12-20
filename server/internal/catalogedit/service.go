// Package catalogedit edits site YAML and records the history of changes in PostgreSQL.
package catalogedit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/catalog"
)

type Service struct {
	pool *pgxpool.Pool
	root string
	log  *slog.Logger

	beforeWriteUI func(key string) error // Test hook for a failure between replacements.
}

func New(pool *pgxpool.Pool, root string, log *slog.Logger) *Service {
	return &Service{pool: pool, root: root, log: log}
}

type Issue struct {
	File    string `json:"file"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

type apiError struct {
	status  int
	code    string
	message string
	params  map[string]any
}

func (e *apiError) Error() string { return e.message }

func refusal(status int, code, message string, params map[string]any) *apiError {
	return &apiError{status: status, code: "catalog." + code, message: message, params: params}
}

func notEditable() error {
	return refusal(http.StatusConflict, "not_editable", "此类别不支持界面编辑", nil)
}

func versionNotFound() error {
	return refusal(http.StatusNotFound, "version_not_found", "版本不存在", nil)
}

func checkRollbackLayer(layer string) error {
	if layer != "ui" {
		return refusal(http.StatusConflict, "rollback_file_layer", "只能回滚到界面层版本", nil)
	}
	return nil
}

func catalogField(err error) (catalog.FieldError, bool) {
	var field catalog.FieldError
	if errors.As(err, &field) {
		return field, true
	}
	var pointer *catalog.FieldError
	if errors.As(err, &pointer) && pointer != nil {
		return *pointer, true
	}
	return field, false
}

func issuesAt(root string, issues catalog.Errors) []Issue {
	out := make([]Issue, 0, len(issues))
	for _, err := range issues {
		field, ok := catalogField(err)
		if !ok {
			out = append(out, Issue{Message: err.Error()})
			continue
		}
		if field.File != "" {
			if rel, err := filepath.Rel(root, field.File); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				field.File = rel
			}
			field.File = filepath.ToSlash(field.File)
		}
		out = append(out, Issue{File: field.File, Path: field.Path, Message: field.Message})
	}
	return out
}

func invalid(root string, problems, warnings catalog.Errors) error {
	return refusal(http.StatusUnprocessableEntity, "invalid", "目录条目校验失败", map[string]any{
		"errors": issuesAt(root, problems), "warnings": issuesAt(root, warnings),
	})
}

type payload struct {
	Value json.RawMessage `json:"value"`
	YAML  *string         `json:"yaml"`
}

func candidate(d catalog.Domain, key string, in payload) ([]byte, error) {
	if key == "" || (in.YAML == nil) == (in.Value == nil) {
		return nil, refusal(http.StatusBadRequest, "invalid_input", "请提供条目键，并且只填写 value 或 yaml 其中一项", nil)
	}
	data := []byte(in.Value)
	if in.YAML != nil {
		data = []byte(*in.YAML)
	}
	file := filepath.ToSlash(filepath.Join(d.Dir, uiPath(key)))
	fail := func(path string, err error) ([]byte, error) {
		return nil, invalid("", catalog.Errors{catalog.FieldError{File: file, Path: path, Message: err.Error()}}, nil)
	}
	node, fields, err := mapping(data)
	if err != nil {
		return fail("$", err)
	}
	actual, err := d.Key(fields)
	if err != nil {
		var field catalog.FieldError
		if errors.As(err, &field) {
			return fail(field.Path, errors.New(field.Message))
		}
		return fail("$", err)
	}
	if actual != key {
		return nil, refusal(http.StatusBadRequest, "key_mismatch", "条目键与请求路径不一致",
			map[string]any{"key": key, "actual": actual, "path": d.KeyPath(fields)})
	}
	if in.YAML == nil {
		data, err = blockYAML(node, "")
		if err != nil {
			return fail("$", err)
		}
	}
	if _, err := YAMLValue(data); err != nil {
		return fail("$", err)
	}
	return data, nil
}

type changeInput struct {
	payload
	Note        string `json:"note"`
	BaseVersion *int   `json:"base_version"`
	VersionID   int64  `json:"version_id"`
}

type commitResult struct {
	Version  int               `json:"version"`
	Op       string            `json:"op"`
	Apply    catalog.ApplyMode `json:"apply_mode"`
	Warnings []Issue           `json:"warnings"`
	Entry    entryDetail       `json:"entry"`
}

type editRequest struct {
	key, op string
	payload
	baseVersion *int
	versionID   int64
	skipMissing bool
}

type pendingEdit struct {
	key, op    string
	version    int
	rollbackOf *int64
	previous   []uiFile
	after      []byte
}

type batchItem struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Op      string `json:"op"`
}

type batchResult struct {
	Items    []batchItem       `json:"items"`
	Apply    catalog.ApplyMode `json:"apply_mode"`
	Warnings []Issue           `json:"warnings"`
}

func (s *Service) stage(d catalog.Domain, edits []pendingEdit) (string, error) {
	tmp, err := copyCategory(s.root, d.Dir)
	if err != nil {
		return "", err
	}
	for _, edit := range edits {
		if _, err := replaceUI(tmp, d.Dir, edit.key, edit.previous, edit.after); err != nil {
			_ = os.RemoveAll(tmp)
			return "", err
		}
	}
	return tmp, nil
}

func (s *Service) commit(ctx context.Context, d catalog.Domain, key, op, actor string, in changeInput) (commitResult, error) {
	var entry entryDetail
	batch, err := s.commitBatch(ctx, d, []editRequest{{
		key: key, op: op, payload: in.payload, baseVersion: in.BaseVersion, versionID: in.VersionID,
	}}, actor, in.Note, &entry)
	if err != nil {
		return commitResult{}, err
	}
	item := batch.Items[0]
	return commitResult{Version: item.Version, Op: item.Op, Apply: batch.Apply, Warnings: batch.Warnings, Entry: entry}, nil
}

func (s *Service) prepareEdits(ctx context.Context, tx pgx.Tx, d catalog.Domain, requests []editRequest, scan *scanPlan) ([]pendingEdit, error) {
	// A key may have changed in more than one file before this edit.
	increments := make(map[string]int)
	for _, row := range scan.versions {
		increments[row.Key]++
	}
	pending := make([]pendingEdit, 0, len(requests))
	seen := make(map[string]bool, len(requests))
	for _, request := range requests {
		key := request.key
		if key == "" || seen[key] {
			return nil, refusal(http.StatusBadRequest, "invalid_input", "批次中的条目键须非空且唯一", map[string]any{"key": key})
		}
		seen[key] = true
		edit := pendingEdit{key: key, op: request.op}
		var err error
		if request.op == "put" {
			edit.after, err = candidate(d, key, request.payload)
			if err != nil {
				return nil, err
			}
		}
		latest, err := entryVersion(ctx, tx, d.Dir, key)
		if err != nil {
			return nil, err
		}
		latest.Version += increments[key]
		if request.baseVersion != nil && *request.baseVersion != latest.Version {
			return nil, refusal(http.StatusConflict, "conflict", "该条目已有新版本，请刷新后重试",
				map[string]any{"key": key, "latest": latest.Version})
		}
		edit.version = latest.Version + 1
		edit.previous, err = savedUI(s.root, d.Dir, key)
		if err != nil {
			return nil, err
		}
		if request.op == "restore" && len(edit.previous) == 0 {
			if request.skipMissing {
				continue
			}
			return nil, refusal(http.StatusConflict, "nothing_to_restore", "该条目没有界面层修改", nil)
		}
		if request.op == "rollback" {
			row, err := getVersion(ctx, tx, request.versionID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			if err != nil || row.Category != d.Dir || row.Key != key {
				return nil, versionNotFound()
			}
			if err := checkRollbackLayer(row.Layer); err != nil {
				return nil, err
			}
			edit.after, edit.rollbackOf = yamlBytes(row.After), &row.ID
		}
		pending = append(pending, edit)
	}
	return pending, nil
}

func (s *Service) commitBatch(ctx context.Context, d catalog.Domain, requests []editRequest, actor, note string, entry *entryDetail) (result batchResult, err error) {
	result = batchResult{Items: []batchItem{}, Apply: d.Apply, Warnings: []Issue{}}
	if d.Key == nil {
		return result, notEditable()
	}
	if len(requests) == 0 {
		return result, nil
	}

	unlock := catalog.Lock(d.Dir)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var scan *scanPlan
	edits, err := func() ([]pendingEdit, error) {
		tx, err := s.begin(ctx, d.Dir)
		if err != nil {
			return nil, err
		}
		defer rollbackTx(ctx, tx)

		scan, err = s.planScan(ctx, tx, d)
		if err != nil {
			return nil, err
		}
		edits, err := s.prepareEdits(ctx, tx, d, requests, scan)
		if err != nil || len(edits) != 0 {
			return edits, err
		}
		// A skipped restore has no publication phase, but still syncs site files.
		if err := scan.apply(ctx, tx, d.Dir); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}()
	if err != nil {
		return result, err
	}
	if len(edits) == 0 {
		return result, nil
	}
	tmp, err := s.stage(d, edits)
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tmp)
	_, buildErr := d.Build(tmp)
	problems, warnings := catalog.SplitIssues(buildErr)
	if len(problems) != 0 {
		return result, invalid(tmp, problems, warnings)
	}
	layers, err := readEntries(tmp, d)
	if err != nil {
		return result, err
	}
	for i := range edits {
		edit := &edits[i]
		layer := layers[edit.key]
		below := layer.Builtin != nil || len(layer.File) != 0
		switch {
		case edit.op == "put" && len(edit.previous) == 0 && !below:
			edit.op = "create"
		case edit.op == "put":
			edit.op = "update"
		case edit.op == "restore" && !below:
			edit.op = "delete"
		}
	}
	if entry != nil {
		edit := edits[0]
		*entry, err = detail(tmp, d, edit.key, layers[edit.key], edit.version)
		if err != nil {
			return result, err
		}
	}

	if err := ctx.Err(); err != nil {
		return result, err
	}
	oldActive := catalog.ActiveSnapshot(d.Dir)
	undos := make([]func() error, 0, len(edits))
	var activated, published, committed bool
	defer func() {
		if committed {
			return
		}
		var revert error
		for i := len(undos) - 1; i >= 0; i-- {
			revert = errors.Join(revert, undos[i]())
		}
		if activated {
			if oldActive != nil {
				oldActive()
			} else {
				restore, buildErr := d.Build(s.root)
				problems, _ := catalog.SplitIssues(buildErr)
				if problems.Err() == nil && restore != nil {
					restore()
				}
				revert = errors.Join(revert, problems.Err())
			}
		}
		if published && revert == nil {
			revert = d.PublishActive(context.WithoutCancel(ctx))
		}
		if revert != nil {
			s.log.Error("catalog write could not be fully reverted", "category", d.Dir, "error", revert)
			err = fmt.Errorf("%w（回撤失败：%v）", err, revert)
		}
	}()
	for _, edit := range edits {
		if s.beforeWriteUI != nil {
			if err := s.beforeWriteUI(edit.key); err != nil {
				return result, err
			}
		}
		undo, err := replaceUI(s.root, d.Dir, edit.key, edit.previous, edit.after)
		undos = append(undos, undo)
		if err != nil {
			return result, err
		}
	}

	activate, buildErr := d.Build(s.root)
	problems, warnings = catalog.SplitIssues(buildErr)
	if len(problems) != 0 {
		return result, invalid(s.root, problems, warnings)
	}
	if d.Publish != nil {
		if activate != nil {
			activate()
			activated = true
		}
		if err := d.PublishActive(ctx); err != nil {
			return result, err
		}
		published = true
	}
	if err := func() error {
		tx, err := s.begin(ctx, d.Dir)
		if err != nil {
			return err
		}
		defer rollbackTx(ctx, tx)

		// The advisory lock was released during publication. Reject stale plans
		// before writing any file history, including changes to other keys.
		current, err := fingerprints(ctx, tx, d.Dir)
		if err != nil {
			return err
		}
		if !maps.Equal(current, scan.base) {
			return refusal(http.StatusConflict, "conflict", "目录已有新版本，请刷新后重试", nil)
		}
		if err := scan.apply(ctx, tx, d.Dir); err != nil {
			return err
		}
		for _, edit := range edits {
			latest, err := entryVersion(ctx, tx, d.Dir, edit.key)
			if err != nil {
				return err
			}
			if latest.Version != edit.version-1 {
				return refusal(http.StatusConflict, "conflict", "该条目已有新版本，请刷新后重试",
					map[string]any{"key": edit.key, "latest": latest.Version})
			}
			if err := recordEdit(ctx, tx, d.Dir, actor, note, edit); err != nil {
				return err
			}
			result.Items = append(result.Items, batchItem{Key: edit.key, Version: edit.version, Op: edit.op})
		}
		return tx.Commit(ctx)
	}(); err != nil {
		return result, err
	}
	committed = true
	// Without an external publisher, expose the new runtime value only after commit.
	if activate != nil && !activated {
		activate()
	}
	catalog.ActivatedBy(d.Dir, actor, activate, warnings)
	result.Warnings = issuesAt(s.root, warnings)
	return result, nil
}

func recordEdit(ctx context.Context, tx pgx.Tx, dir, actor, note string, edit pendingEdit) error {
	before := lastUI(edit.previous)
	path := uiPath(edit.key)
	row := versionRow{
		Category: dir, Key: edit.key, Version: edit.version, Op: edit.op, Source: "ui", Layer: "ui", File: path,
		Before: nullableYAML(before.data), After: nullableYAML(edit.after), Actor: &actor, Note: note, RollbackOf: edit.rollbackOf,
	}
	if edit.after == nil && before.path != "" {
		row.File = before.path
	}
	if err := recordVersion(ctx, tx, row); err != nil {
		return err
	}
	for _, file := range edit.previous {
		if file.path != path {
			if err := recordFile(ctx, tx, dir, file.path, nil); err != nil {
				return err
			}
		}
	}
	if err := recordFile(ctx, tx, dir, path, edit.after); err != nil {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, actor, "catalog."+edit.op, target(dir, edit.key), map[string]any{"version": edit.version, "note": note})
}

func target(dir, key string) string { return fmt.Sprintf("catalog:%s/%s", dir, key) }
