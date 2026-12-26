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
	"slices"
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
	key, op             string
	proposalExecutionID string
	dependency          *EntryDependency
	payload
	baseVersion *int
	versionID   int64
	skipMissing bool
}

type pendingEdit struct {
	key, op             string
	proposalExecutionID string
	version             int
	rollbackOf          *int64
	previous            []uiFile
	after               []byte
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

func (s *Service) stage(d catalog.Domain, edits []pendingEdit, related ...string) (string, error) {
	tmp, err := copyCategory(s.root, append([]string{d.Dir}, related...)...)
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
		edit := pendingEdit{key: key, op: request.op, proposalExecutionID: request.proposalExecutionID}
		var err error
		if request.op == "put" {
			edit.after, err = candidate(d, key, request.payload)
			if err != nil {
				return nil, err
			}
		}
		latest, err := EntryVersion(ctx, tx, d.Dir, key)
		if err != nil {
			return nil, err
		}
		latest.Version += increments[key]
		if request.baseVersion != nil && *request.baseVersion != latest.Version {
			params := map[string]any{"key": key, "latest": latest.Version}
			if request.proposalExecutionID != "" {
				params["reload_required"] = increments[key] != 0
				var paths []string
				for _, change := range Changes(effectiveYAML(s.root, d, key), edit.after) {
					paths = append(paths, change.Path)
				}
				params["changed_fields"] = paths
			}
			return nil, refusal(http.StatusConflict, "conflict", "该条目已有新版本，请刷新后重试", params)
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

// batchWrite owns the database session and the tentative changes of one
// publication. Its session locks outlive both short database transactions.
type batchWrite struct {
	service  *Service
	domain   catalog.Domain
	dirs     []string
	writer   *pgx.Conn
	proposal bool
	scan     *scanPlan
	edits    []pendingEdit

	oldActive func()
	undos     []func() error
	activated bool
	published bool
	keepFiles bool
}

func (s *Service) commitBatch(ctx context.Context, d catalog.Domain, requests []editRequest, actor, note string, entry *entryDetail) (result batchResult, err error) {
	result = batchResult{Items: []batchItem{}, Apply: d.Apply, Warnings: []Issue{}}
	if d.Key == nil {
		return result, notEditable()
	}
	if len(requests) == 0 {
		return result, nil
	}

	// Use the same order for process and database locks. A local scan of a
	// dependency must not take the last pool connection while we publish.
	dependency := requests[0].dependency
	dirs := []string{d.Dir}
	if dependency != nil && dependency.Dir != d.Dir {
		dirs = append(dirs, dependency.Dir)
		slices.Sort(dirs)
	}
	for _, dir := range dirs {
		unlock := catalog.Lock(dir)
		defer unlock()
	}
	proposal := requests[0].proposalExecutionID != ""
	if !proposal {
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	writer, err := s.writerSession(ctx, dirs)
	if err != nil {
		return result, err
	}
	w := batchWrite{service: s, domain: d, dirs: dirs, writer: writer, proposal: proposal}
	// A rollback may need to replace a disconnected session.
	defer func() { closeWriter(w.writer) }()
	var related []string
	if dependency != nil {
		other, err := domain(dependency.Dir)
		if err != nil {
			return result, err
		}
		if sha(effectiveYAML(s.root, other, dependency.Key)) != dependency.SHA256 {
			return result, refusal(http.StatusConflict, "dependency_changed", "依赖的目录参数已变更，请重载后重新回测并提交审批", nil)
		}
		related = append(related, other.Dir)
	}
	if err := w.plan(ctx, requests); err != nil || len(w.edits) == 0 {
		return result, err
	}
	edits := w.edits
	tmp, err := s.stage(d, edits, related...)
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tmp)
	_, buildErr := d.Build(tmp)
	problems, warnings := catalog.SplitIssues(buildErr)
	if len(problems) != 0 {
		return result, invalid(tmp, problems, warnings)
	}
	if dependency != nil && dependency.CandidateYAML != "" &&
		string(effectiveYAML(tmp, d, edits[0].key)) != dependency.CandidateYAML {
		return result, refusal(http.StatusConflict, "candidate_changed",
			"合并下层文件后的有效规则与回测不一致，请核对并补齐规则内容后重新提交审批", nil)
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

	if err := w.writer.Ping(ctx); err != nil {
		return result, err
	}
	w.oldActive = catalog.ActiveSnapshot(d.Dir)
	w.undos = make([]func() error, 0, len(edits))
	defer func() {
		if !w.keepFiles {
			err = w.revert(ctx, err)
		}
	}()
	for _, edit := range edits {
		if s.beforeWriteUI != nil {
			if err := s.beforeWriteUI(edit.key); err != nil {
				return result, err
			}
		}
		undo, err := replaceUI(s.root, d.Dir, edit.key, edit.previous, edit.after)
		w.undos = append(w.undos, undo)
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
			w.activated = true
		}
		if err := d.PublishActive(ctx); err != nil {
			return result, err
		}
		w.published = true
	}
	if err := w.record(ctx, actor, note, &result); err != nil {
		return result, err
	}
	w.keepFiles = true
	// Without an external publisher, expose the new runtime value only after commit.
	if activate != nil && !w.activated {
		activate()
	}
	catalog.ActivatedBy(d.Dir, actor, activate, warnings)
	result.Warnings = issuesAt(s.root, warnings)
	return result, nil
}

func (w *batchWrite) plan(ctx context.Context, requests []editRequest) error {
	tx, err := w.writer.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx)
	w.scan, err = w.service.planScan(ctx, tx, w.domain)
	if err != nil {
		return err
	}
	w.edits, err = w.service.prepareEdits(ctx, tx, w.domain, requests, w.scan)
	if err != nil || len(w.edits) != 0 {
		return err
	}
	// A skipped restore has no publication phase, but still syncs site files.
	if err := w.scan.apply(ctx, tx, w.domain.Dir); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// record commits the file fingerprints, history and audit in one transaction.
func (w *batchWrite) record(ctx context.Context, actor, note string, result *batchResult) error {
	tx, err := w.writer.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackTx(ctx, tx)

	// Reject intervening history changes even from an older, unlocked writer.
	current, err := fingerprints(ctx, tx, w.domain.Dir)
	if err != nil {
		return err
	}
	if !maps.Equal(current, w.scan.base) {
		return refusal(http.StatusConflict, "conflict", "目录已有新版本，请刷新后重试", nil)
	}
	if err := w.scan.apply(ctx, tx, w.domain.Dir); err != nil {
		return err
	}
	for _, edit := range w.edits {
		latest, err := EntryVersion(ctx, tx, w.domain.Dir, edit.key)
		if err != nil {
			return err
		}
		if latest.Version != edit.version-1 {
			return refusal(http.StatusConflict, "conflict", "该条目已有新版本，请刷新后重试",
				map[string]any{"key": edit.key, "latest": latest.Version})
		}
		if err := recordEdit(ctx, tx, w.domain.Dir, actor, note, edit); err != nil {
			return err
		}
		result.Items = append(result.Items, batchItem{Key: edit.key, Version: edit.version, Op: edit.op})
	}
	commitErr := tx.Commit(ctx)
	if commitErr == nil || !w.proposal {
		return commitErr
	}
	return w.confirmCommit(ctx, actor, commitErr)
}

// A live session still owns the lock and orders this check after COMMIT.
// A lost session requires fresh reconciliation under the same domain lock.
func (w *batchWrite) confirmCommit(ctx context.Context, actor string, commitErr error) error {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	e := w.edits[0]
	found, checkErr := proposalRecorded(check, w.writer, e.proposalExecutionID, w.domain.Dir, e.key, e.version, actor)
	if checkErr == nil {
		if found {
			return nil
		}
		return commitErr
	}
	w.keepFiles = true // Do not undo a possibly committed edit.
	w.service.log.Error("catalog commit result unavailable", "category", w.domain.Dir, "error", checkErr)
	return refusal(http.StatusServiceUnavailable, "outcome_unknown", "无法确认目录提交结果，请核对实际配置", nil)
}

// If the session disconnected after replacing files, regain the same locks
// and verify no newer writer committed before attempting compensation.
func (w *batchWrite) ensureRollbackLock(ctx context.Context) error {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if w.writer.Ping(check) == nil {
		return nil
	}
	closeWriter(w.writer)
	replacement, err := w.service.writerSession(check, w.dirs)
	if err != nil {
		return err
	}
	w.writer = replacement
	current, err := fingerprints(check, w.writer, w.domain.Dir)
	if err != nil {
		return err
	}
	if !maps.Equal(current, w.scan.base) {
		return errors.New("catalog updated after writer disconnected")
	}
	return nil
}

func (w *batchWrite) revert(ctx context.Context, cause error) error {
	if len(w.undos) != 0 {
		if err := w.ensureRollbackLock(ctx); err != nil {
			w.service.log.Error("catalog rollback ownership lost", "category", w.domain.Dir, "error", err)
			return refusal(http.StatusServiceUnavailable, "outcome_unknown", "无法安全回撤目录，请核对实际配置", nil)
		}
	}
	var revert error
	for i := len(w.undos) - 1; i >= 0; i-- {
		revert = errors.Join(revert, w.undos[i]())
	}
	if w.activated {
		if w.oldActive != nil {
			w.oldActive()
		} else {
			restore, buildErr := w.domain.Build(w.service.root)
			problems, _ := catalog.SplitIssues(buildErr)
			if problems.Err() == nil && restore != nil {
				restore()
			}
			revert = errors.Join(revert, problems.Err())
		}
	}
	if w.published && revert == nil {
		revert = w.domain.PublishActive(context.WithoutCancel(ctx))
	}
	if revert == nil {
		return cause
	}
	w.service.log.Error("catalog write could not be fully reverted", "category", w.domain.Dir, "error", revert)
	if w.proposal {
		return refusal(http.StatusServiceUnavailable, "outcome_unknown", "目录回撤未完成，请核对实际配置", nil)
	}
	return fmt.Errorf("%w（回撤失败：%v）", cause, revert)
}

func recordEdit(ctx context.Context, tx pgx.Tx, dir, actor, note string, edit pendingEdit) error {
	before := lastUI(edit.previous)
	path := uiPath(edit.key)
	row := versionRow{
		Category: dir, Key: edit.key, Version: edit.version, Op: edit.op, Source: "ui", Layer: "ui", File: path,
		Before: nullableYAML(before.data), After: nullableYAML(edit.after), Actor: &actor, Note: note, RollbackOf: edit.rollbackOf,
		ProposalExecutionID: edit.proposalExecutionID,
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
	detail := map[string]any{"version": edit.version, "note": note}
	if edit.proposalExecutionID != "" {
		detail["execution_id"] = edit.proposalExecutionID
	}
	return auth.AuditDetailIn(ctx, tx, actor, "catalog."+edit.op, target(dir, edit.key), detail)
}

func target(dir, key string) string { return fmt.Sprintf("catalog:%s/%s", dir, key) }
