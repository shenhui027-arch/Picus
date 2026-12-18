package amconfig

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"picus/internal/alertpolicy"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
)

const (
	policyDir   = "notification-policies"
	inhibitDir  = "inhibit-rules"
	intervalDir = "time-intervals"

	maxConfigSize = 1 << 20
)

type importRequest struct {
	Source string  `json:"source"`
	YAML   *string `json:"yaml"`
	Digest string  `json:"digest"`
	Note   string  `json:"note"`
}

type importBatch struct {
	dir   string
	edits []catalogedit.Edit
}

type importPlan struct {
	removes []entryKey
	keeps   []entryKey
	batches [4]importBatch
}

func (s *Service) prepareImport(ctx context.Context, in importRequest, confirm bool) (*ImportResult, string, error) {
	var input string
	switch in.Source {
	case "text":
		if in.YAML == nil {
			return nil, "", problem(http.StatusBadRequest, "invalid_input", "请填写 Alertmanager 配置 YAML")
		}
		input = *in.YAML
	case "alertmanager":
		if in.YAML != nil {
			return nil, "", problem(http.StatusBadRequest, "invalid_input", "从 Alertmanager 读取时无需填写 YAML")
		}
		var err error
		input, err = s.runningConfig(ctx)
		if err != nil {
			return nil, "", problem(http.StatusBadGateway, "alertmanager_unreachable", "无法读取 Alertmanager 的运行配置")
		}
	default:
		return nil, "", problem(http.StatusBadRequest, "invalid_input", "请选择粘贴 YAML 或从 Alertmanager 读取配置")
	}
	if len(input) > maxConfigSize || strings.TrimSpace(input) == "" {
		return nil, "", problem(http.StatusBadRequest, "invalid_input", "Alertmanager 配置不能为空，且不能超过 1 MiB")
	}
	sum := sha256.Sum256([]byte(input))
	digest := hex.EncodeToString(sum[:])
	if confirm && digest != in.Digest {
		return nil, "", problem(http.StatusConflict, "preview_stale", "Alertmanager 配置已变化，请重新预览")
	}
	refs, err := s.channels.AlertmanagerChannelRefs(ctx)
	if err != nil {
		return nil, "", err
	}
	result, err := Import(input, refs)
	if err != nil {
		return nil, "", problem(http.StatusUnprocessableEntity, "config_invalid", err.Error())
	}
	return result, digest, nil
}

func (s *Service) planImport(result *ImportResult) (importPlan, error) {
	plan := importPlan{
		removes: []entryKey{}, keeps: []entryKey{},
		batches: [4]importBatch{{dir: intervalDir}, {dir: inhibitDir}, {dir: policyDir}, {dir: intervalDir}},
	}
	for _, interval := range result.Intervals {
		// The Alertmanager interval types use YAML-specific encoding for ranges and locations.
		data, err := yaml.Marshal(interval)
		if err != nil {
			return plan, problem(http.StatusUnprocessableEntity, "import_invalid", "无法编码导入的静默时段")
		}
		value, err := catalogedit.YAMLValue(data)
		if err != nil {
			return plan, problem(http.StatusUnprocessableEntity, "import_invalid", "无法读取导入的静默时段")
		}
		plan.batches[0].edits = append(plan.batches[0].edits, catalogedit.Edit{Key: interval.Name, Value: value})
	}
	for _, entry := range result.Inhibits {
		plan.batches[1].edits = append(plan.batches[1].edits, catalogedit.Edit{Key: entry.Name, Value: entry})
	}
	for _, entry := range result.Policies {
		plan.batches[2].edits = append(plan.batches[2].edits, catalogedit.Edit{Key: entry.Name, Value: entry})
	}

	intervals := slices.Clone(result.Intervals)
	for i, batch := range plan.batches[:3] {
		ui, file, err := s.catalog.Layered(batch.dir)
		if err != nil {
			return plan, err
		}
		imported := make(map[string]bool, len(batch.edits))
		for _, edit := range batch.edits {
			imported[edit.Key] = true
		}
		restoreIndex := i
		if batch.dir == intervalDir {
			restoreIndex = 3
		}
		for _, key := range ui {
			if !imported[key] {
				plan.removes = append(plan.removes, entryKey{Dir: batch.dir, Key: key})
				plan.batches[restoreIndex].edits = append(plan.batches[restoreIndex].edits, catalogedit.Edit{Key: key, Restore: true})
			}
		}
		for _, key := range file {
			if !imported[key] {
				plan.keeps = append(plan.keeps, entryKey{Dir: batch.dir, Key: key})
			}
		}
		if batch.dir == intervalDir {
			d, _ := catalog.Lookup(intervalDir)
			builtins, err := d.Builtin()
			if err != nil {
				return plan, err
			}
			below := make(map[string]bool, len(builtins)+len(file))
			for _, doc := range builtins {
				below[doc.Key] = true
			}
			for _, key := range file {
				below[key] = true
			}
			if active := alertpolicy.ActiveIntervals(); active != nil {
				for _, entry := range active.Entries {
					// Build checks interval references by name. A lower layer survives a UI restore.
					if !imported[entry.Name] && (!slices.Contains(ui, entry.Name) || below[entry.Name]) {
						intervals = append(intervals, entry)
					}
				}
			}
		}
	}
	if _, err := alertpolicy.Build(result.Policies, intervals); err != nil {
		return plan, problem(http.StatusUnprocessableEntity, "import_invalid", err.Error())
	}
	return plan, nil
}

func (s *Service) importConfig(ctx context.Context, in importRequest, actor string) (int64, error) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	defer s.changeDone(actor) // Runs after paused is decremented and before importMu is released.

	if err := s.checkPending(ctx); err != nil {
		return 0, err
	}
	result, _, err := s.prepareImport(ctx, in, true)
	if err != nil {
		return 0, err
	}
	// Written to the bundled Alertmanager, a hidden secret would be sent as the literal "<secret>".
	if len(result.Warnings) != 0 && s.mode() == "bundled" {
		return 0, problem(http.StatusConflict, "hidden_secrets", "从运行中的 Alertmanager 读到的配置隐藏了透传接收器的密钥，写给自带的 Alertmanager 后它们将无法投递；请上传含密钥的原始文件")
	}
	plan, err := s.planImport(result)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()
	release := s.pausePublication()
	defer release()

	row := importRecord{Kind: "import", Status: "applying", Source: in.Source, Note: in.Note, CreatedBy: actor, Report: result.Report}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		row.ChannelIDs, err = s.channels.ImportChannels(ctx, tx, result.Channels, actor)
		if err != nil {
			return err
		}
		row.ID, err = s.store.Save(ctx, tx, result.Residual, row)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, "alertmanager.config.import", "alertmanager.config", map[string]any{"id": row.ID})
	})
	if err != nil {
		return 0, err
	}

	note := importNote(row.ID)
	for _, batch := range plan.batches {
		if len(batch.edits) == 0 {
			continue
		}
		if s.beforeCatalogBatch != nil {
			if err = s.beforeCatalogBatch("import", batch.dir); err != nil {
				break
			}
		}
		if _, err = s.catalog.Apply(ctx, batch.dir, batch.edits, actor, note); err != nil {
			break
		}
	}
	if err == nil {
		err = s.completeOperation(ctx, row.ID, note, result.Residual, nil)
	}
	if err != nil {
		s.compensateAfterFailure(ctx, row, actor)
		return 0, err
	}
	return row.ID, nil
}

func (s *Service) checkPending(ctx context.Context) error {
	pending, err := s.store.hasPending(ctx)
	if err == nil && pending {
		return problem(http.StatusConflict, "import_pending", "有未完成的 Alertmanager 配置导入或回滚，请先处理")
	}
	return err
}

func notPending() error {
	return problem(http.StatusConflict, "not_pending", "该 Alertmanager 配置记录没有待撤回的操作")
}

func (s *Service) resolveImport(ctx context.Context, id int64, accept bool, actor string) error {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	defer s.changeDone(actor) // Runs after paused is decremented and before importMu is released.

	row, err := s.store.pendingOperation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return notPending()
	}
	if err != nil {
		return err
	}
	release := s.pausePublication()
	defer release()

	attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	issue, err := s.compensateOperation(attempt, row, actor, revertRetry)
	cancel()
	if err != nil && issue == nil {
		return err
	}
	if err != nil && !accept {
		failure := problem(http.StatusConflict, "revert_incomplete", "Alertmanager 配置撤回未完成，请核对冲突后重试或确认保留现状")
		failure.Params = map[string]any{"revert_issue": issue}
		return failure
	}

	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer stop()
	if err != nil {
		if err := pgx.BeginFunc(finish, s.pool, func(tx pgx.Tx) error {
			var acceptedIssue *revertIssue
			err := tx.QueryRow(finish, `UPDATE alertmanager_residual SET status='failed'
				WHERE id=$1 AND status='applying' RETURNING revert_issue`, id).Scan(&acceptedIssue)
			if errors.Is(err, pgx.ErrNoRows) {
				return notPending()
			}
			if err != nil {
				return err
			}
			return auth.AuditDetailIn(finish, tx, actor, "alertmanager.config.revert_accept", "alertmanager.config",
				map[string]any{"id": id, "revert_issue": acceptedIssue})
		}); err != nil {
			return err
		}
	}
	s.publishAfterRevert(finish, id)
	return nil
}

func (s *Service) pausePublication() func() {
	s.publishMu.Lock()
	s.paused++
	s.publishMu.Unlock()
	return func() {
		s.publishMu.Lock()
		s.paused--
		s.publishMu.Unlock()
	}
}

// Keep the record applying until the catalog edits, publication and final database transaction succeed.
func (s *Service) completeOperation(ctx context.Context, id int64, note, residual string, finish func(pgx.Tx) error) error {
	entries, err := s.store.writtenEntries(ctx, note)
	if err != nil {
		return err
	}
	if err := func() error {
		s.publishMu.Lock()
		defer s.publishMu.Unlock()
		s.paused--
		defer func() { s.paused++ }()
		return s.publish(ctx, &residual)
	}(); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		return s.store.setImportStatus(ctx, tx, id, "applied", entries)
	})
}

func (s *Service) rollbackImport(ctx context.Context, id int64, actor string) (int64, error) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	defer s.changeDone(actor) // Runs after paused is decremented and before importMu is released.

	if err := s.checkPending(ctx); err != nil {
		return 0, err
	}
	target, err := s.store.rollbackTarget(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, problem(http.StatusConflict, "not_latest", "只能回滚最近一次已应用且尚未回滚的导入")
	}
	if err != nil {
		return 0, err
	}
	conflicts, err := s.entryConflicts(ctx, target.Entries)
	if err != nil {
		return 0, err
	}
	channels, err := s.channels.ImportedChannelConflicts(ctx, target.ChannelIDs)
	if err != nil {
		return 0, err
	}
	if len(conflicts) != 0 || len(channels) != 0 {
		return 0, rollbackConflict(conflicts, channels)
	}
	residual, _, err := s.store.latestBefore(ctx, id)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()
	release := s.pausePublication()
	defer release()

	row := importRecord{
		Kind: "rollback", Status: "applying", Source: target.Source, CreatedBy: actor,
		Note: fmt.Sprintf("回滚 Alertmanager 配置导入 #%d", id), RollbackOf: &id,
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		row.ID, err = s.store.Save(ctx, tx, residual, row)
		return err
	})
	if err != nil {
		return 0, err
	}

	note := rollbackNote(row.ID)
	issue, err := s.revertEntries(ctx, target.Entries, actor, note, revertRollback)
	if len(issue.Conflicts) != 0 {
		err = rollbackConflict(issue.Conflicts, nil)
	}
	var kept []int64
	if err == nil {
		err = s.completeOperation(ctx, row.ID, note, residual, func(tx pgx.Tx) error {
			var err error
			kept, err = s.channels.RetireImportedChannels(ctx, tx, target.ChannelIDs, actor, fmt.Sprintf("#%d", id))
			if err != nil {
				return err
			}
			if len(kept) != 0 {
				return errRevertIncomplete
			}
			if _, err := tx.Exec(ctx, "UPDATE alertmanager_residual SET rolled_back_at=now() WHERE id=$1", id); err != nil {
				return err
			}
			return auth.AuditDetailIn(ctx, tx, actor, "alertmanager.config.rollback", "alertmanager.config",
				map[string]any{"id": row.ID, "rollback_of": id})
		})
	}
	if err != nil {
		s.compensateAfterFailure(ctx, row, actor)
		if len(kept) != 0 {
			channels, err := s.channels.ImportedChannelConflicts(ctx, kept)
			if err != nil {
				return 0, err
			}
			return 0, rollbackConflict(nil, channels)
		}
		return 0, err
	}
	return row.ID, nil
}

func rollbackConflict(entries []entryKey, channels []ChannelConflict) error {
	if entries == nil {
		entries = []entryKey{}
	}
	if channels == nil {
		channels = []ChannelConflict{}
	}
	failure := problem(http.StatusConflict, "rollback_conflict", "导入写入的目录条目或渠道已有变更，无法回滚")
	failure.Params = map[string]any{"entries": entries, "channels": channels}
	return failure
}

func (s *Service) entryConflicts(ctx context.Context, entries []importEntry) ([]entryKey, error) {
	versions := make(map[string]map[string]versionMark)
	var conflicts []entryKey
	for _, entry := range entries {
		if versions[entry.Dir] == nil {
			latest, err := s.store.latestMarks(ctx, entry.Dir)
			if err != nil {
				return nil, err
			}
			versions[entry.Dir] = latest
		}
		if versions[entry.Dir][entry.Key].Version != entry.After {
			conflicts = append(conflicts, entry.entryKey)
		}
	}
	return conflicts, nil
}

// Notes identify the exact writes of an operation and of its compensation across restarts.
func importNote(id int64) string   { return fmt.Sprintf("导入 Alertmanager 配置 #%d", id) }
func rollbackNote(id int64) string { return fmt.Sprintf("回滚 Alertmanager 配置 #%d", id) }
func revertNote(id int64) string   { return fmt.Sprintf("撤回 Alertmanager 配置操作 #%d", id) }

var errRevertIncomplete = errors.New("Alertmanager 配置撤回未完成")

type revertMode int

const (
	revertRollback revertMode = iota
	revertCompensate
	revertRetry
)

func (s *Service) revertEntries(ctx context.Context, entries []importEntry, actor, note string, mode revertMode) (revertIssue, error) {
	compensating := mode != revertRollback
	issue := revertIssue{Conflicts: []entryKey{}, Failed: []entryKey{}, KeptChannels: []ChannelConflict{}}
	var failure error
	for end := len(entries); end > 0; {
		dir := entries[end-1].Dir
		start := end - 1
		for start > 0 && entries[start-1].Dir == dir {
			start--
		}
		batch := entries[start:end]
		end = start
		latest, err := s.store.latestMarks(ctx, dir)
		if err != nil {
			failure = errors.Join(failure, err)
			for _, entry := range batch {
				issue.Failed = append(issue.Failed, entry.entryKey)
			}
			if !compensating {
				break
			}
			continue
		}
		var edits []catalogedit.Edit
		for _, entry := range slices.Backward(batch) {
			mark := latest[entry.Key]
			if compensating && mark.Note == note && mark.Version > entry.After {
				continue
			}
			if mark.Version != entry.After {
				var restored bool
				if mode == revertRetry {
					restored, err = s.store.matchesWrittenEntry(ctx, entry, mark.Version)
					if err != nil {
						failure = errors.Join(failure, err)
						issue.Failed = append(issue.Failed, entry.entryKey)
						continue
					}
				}
				if !restored {
					issue.Conflicts = append(issue.Conflicts, entry.entryKey)
					continue
				}
			}
			edits = append(edits, catalogedit.Edit{
				Key: entry.Key, Restore: entry.Before == 0, RollbackTo: entry.Before, BaseVersion: &mark.Version,
			})
		}
		if !compensating && len(issue.Conflicts) != 0 {
			break
		}
		if len(edits) == 0 {
			continue
		}
		if !compensating && s.beforeCatalogBatch != nil {
			if err := s.beforeCatalogBatch("rollback", dir); err != nil {
				return issue, err
			}
		}
		if _, err := s.catalog.Apply(ctx, dir, edits, actor, note); err != nil {
			failure = errors.Join(failure, err)
			var refused *catalog.PublishError
			var conflictKey string
			if errors.As(err, &refused) && refused.Code == "catalog.conflict" {
				conflictKey, _ = refused.Params["key"].(string)
			}
			for _, edit := range edits {
				key := entryKey{Dir: dir, Key: edit.Key}
				if key.Key == conflictKey {
					issue.Conflicts = append(issue.Conflicts, key)
				} else {
					issue.Failed = append(issue.Failed, key)
				}
			}
			if !compensating {
				break
			}
		}
	}
	return issue, failure
}

func (s *Service) compensateAfterFailure(ctx context.Context, row importRecord, actor string) {
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer stop()
	if _, err := s.compensateOperation(cleanup, row, actor, revertCompensate); err != nil {
		s.log.Warn("Alertmanager 配置操作仍待撤回", "id", row.ID)
		return
	}
	s.publishAfterRevert(cleanup, row.ID)
}

func (s *Service) publishAfterRevert(ctx context.Context, id int64) {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	s.paused--
	defer func() { s.paused++ }()
	if err := s.publish(ctx, nil); err != nil {
		s.log.Warn("撤回后下发 Alertmanager 配置失败", "id", id, "error", err)
	}
}

func (s *Service) compensateOperation(ctx context.Context, row importRecord, actor string, mode revertMode) (*revertIssue, error) {
	// A commit error can have an unknown outcome; never compensate an already applied record.
	var status string
	err := s.pool.QueryRow(ctx, "SELECT status FROM alertmanager_residual WHERE id=$1", row.ID).Scan(&status)
	if err == nil && status != "applying" {
		return nil, nil
	}
	note := importNote(row.ID)
	if row.Kind == "rollback" {
		note = rollbackNote(row.ID)
	}
	var entries []importEntry
	if err == nil {
		entries, err = s.store.writtenEntries(ctx, note)
	}
	issue := revertIssue{Conflicts: []entryKey{}, Failed: []entryKey{}, KeptChannels: []ChannelConflict{}}
	if err == nil {
		issue, err = s.revertEntries(ctx, entries, actor, revertNote(row.ID), mode)
	}
	var rebased []importEntry
	if err == nil && len(issue.Conflicts) == 0 && row.RollbackOf != nil {
		rebased, err = s.rebaseRollbackTarget(ctx, *row.RollbackOf, row.ID)
	}
	if err == nil && len(issue.Conflicts) == 0 && len(issue.Failed) == 0 {
		var kept []int64
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if row.RollbackOf != nil {
				if err := s.store.setImportStatus(ctx, tx, *row.RollbackOf, "applied", rebased); err != nil {
					return err
				}
			} else if len(row.ChannelIDs) != 0 {
				var err error
				kept, err = s.channels.RetireImportedChannels(ctx, tx, row.ChannelIDs, actor, fmt.Sprintf("#%d", row.ID))
				if err != nil {
					return err
				}
				if len(kept) != 0 {
					return errRevertIncomplete
				}
			}
			if err := s.store.setImportStatus(ctx, tx, row.ID, "failed", entries); err != nil {
				return err
			}
			return auth.AuditDetailIn(ctx, tx, actor, "alertmanager.config.import_recover", "alertmanager.config",
				map[string]any{"id": row.ID, "kind": row.Kind, "entries": len(entries), "channels": len(row.ChannelIDs)})
		})
		if len(kept) != 0 {
			channels, lookupErr := s.channels.ImportedChannelConflicts(ctx, kept)
			if len(channels) != 0 {
				issue.KeptChannels = channels
			}
			err = errors.Join(err, lookupErr)
		}
		if err == nil {
			return nil, nil
		}
	}
	issue.At = time.Now().UTC()
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var savedEntries any
	if entries != nil {
		savedEntries = entries
	}
	_, saveErr := s.pool.Exec(saveCtx, `UPDATE alertmanager_residual
		SET revert_issue=$2, entries=COALESCE($3::jsonb, entries) WHERE id=$1 AND status='applying'`, row.ID, issue, savedEntries)
	s.log.Error("Alertmanager 配置撤回未完成", "id", row.ID, "conflicts", issue.Conflicts, "failed", issue.Failed,
		"kept_channels", issue.KeptChannels, "error", err, "save_error", saveErr)
	failure := errors.Join(errRevertIncomplete, err, saveErr)
	if saveErr != nil {
		return nil, failure
	}
	return &issue, failure
}

// Compensation writes new catalog versions even though it restores the imported state.
func (s *Service) rebaseRollbackTarget(ctx context.Context, targetID, rollbackID int64) ([]importEntry, error) {
	target, err := s.store.rollbackTarget(ctx, targetID)
	if err != nil {
		return nil, err
	}
	written, err := s.store.writtenEntries(ctx, revertNote(rollbackID))
	if err != nil {
		return nil, err
	}
	versions := make(map[entryKey]int, len(written))
	for _, entry := range written {
		versions[entry.entryKey] = entry.After
	}
	for i, entry := range target.Entries {
		if v, ok := versions[entry.entryKey]; ok {
			target.Entries[i].After = v
		}
	}
	return target.Entries, nil
}

// RecoverImports compensates operations a stopped process left applying. Startup holds publication.
func (s *Service) RecoverImports(ctx context.Context) error {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	rows, err := s.pool.Query(ctx, `SELECT id, kind, rollback_of, channel_ids FROM alertmanager_residual
		WHERE status='applying' ORDER BY id DESC`)
	if err != nil {
		return err
	}
	var stuck []importRecord
	for rows.Next() {
		var row importRecord
		if err := rows.Scan(&row.ID, &row.Kind, &row.RollbackOf, &row.ChannelIDs); err != nil {
			rows.Close()
			return err
		}
		stuck = append(stuck, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var failures error
	for _, row := range stuck {
		_, err := s.compensateOperation(ctx, row, "system", revertCompensate)
		failures = errors.Join(failures, err)
	}
	return failures
}
