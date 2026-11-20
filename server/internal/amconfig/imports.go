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

	s.publishMu.Lock()
	s.paused++
	s.publishMu.Unlock()
	paused := true
	defer func() {
		if paused {
			s.publishMu.Lock()
			s.paused--
			s.publishMu.Unlock()
		}
	}()

	var id int64
	var channelIDs []int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		channelIDs, err = s.channels.ImportChannels(ctx, tx, result.Channels, actor)
		if err != nil {
			return err
		}
		id, err = s.store.Save(ctx, tx, result.Residual, importRecord{
			Kind: "import", Status: "applying", Source: in.Source, Note: in.Note,
			CreatedBy: actor, Report: result.Report, ChannelIDs: channelIDs,
		})
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, "alertmanager.config.import", "alertmanager.config", map[string]any{"id": id})
	})
	if err != nil {
		return 0, err
	}

	var entries []importEntry
	note := importNote(id)
	for _, batch := range plan.batches {
		if len(batch.edits) == 0 {
			continue
		}
		var versions map[string]catalogedit.VersionInfo
		versions, err = catalogedit.LatestVersions(ctx, s.pool, batch.dir)
		if err != nil {
			break
		}
		var applied []catalogedit.Applied
		applied, err = s.catalog.Apply(ctx, batch.dir, batch.edits, actor, note)
		if err != nil {
			break
		}
		for _, item := range applied {
			before := versions[item.Key].Version
			if before+1 != item.Version {
				// commitBatch can record a site file change before recording our edit.
				before = item.Version - 1
			}
			entries = append(entries, importEntry{entryKey: entryKey{Dir: batch.dir, Key: item.Key}, Before: before, After: item.Version})
		}
	}
	if err == nil {
		err = s.store.setImportStatus(ctx, s.pool, id, "applied", entries)
	}
	if err == nil {
		s.publishMu.Lock()
		s.paused--
		err = s.publish(ctx)
		if err == nil {
			paused = false
		} else {
			s.paused++
		}
		s.publishMu.Unlock()
		if err == nil {
			return id, nil
		}
	}

	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer stop()
	revertErr := s.revertEntries(cleanup, entries, actor, fmt.Sprintf("撤回 Alertmanager 配置导入 #%d", id), true)
	deleteErr := pgx.BeginFunc(cleanup, s.pool, func(tx pgx.Tx) error {
		return s.channels.DeleteImportedChannels(cleanup, tx, channelIDs, actor)
	})
	statusErr := s.store.setImportStatus(cleanup, s.pool, id, "failed", entries)
	s.publishMu.Lock()
	s.paused--
	paused = false
	publishErr := s.publish(cleanup)
	s.publishMu.Unlock()
	if revertErr != nil || deleteErr != nil || statusErr != nil || publishErr != nil {
		s.log.Error("Alertmanager 配置导入撤回失败", "id", id, "entries", revertErr,
			"channels", deleteErr, "status", statusErr, "publish", publishErr)
	}
	return 0, err
}

func (s *Service) revertEntries(ctx context.Context, entries []importEntry, actor, note string, bestEffort bool) error {
	var failure error
	for end := len(entries); end > 0; {
		dir := entries[end-1].Dir
		var edits []catalogedit.Edit
		for end > 0 && entries[end-1].Dir == dir {
			end--
			entry := entries[end]
			edits = append(edits, catalogedit.Edit{Key: entry.Key, Restore: entry.Before == 0, RollbackTo: entry.Before})
		}
		if _, err := s.catalog.Apply(ctx, dir, edits, actor, note); err != nil {
			if !bestEffort {
				return err
			}
			failure = errors.Join(failure, err)
		}
	}
	return failure
}

func (s *Service) rollbackImport(ctx context.Context, id int64, actor string) (int64, error) {
	s.importMu.Lock()
	defer s.importMu.Unlock()

	row, err := s.store.rollbackTarget(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, problem(http.StatusConflict, "not_latest", "只能回滚最近一次已应用且尚未回滚的导入")
	}
	if err != nil {
		return 0, err
	}
	versions := make(map[string]map[string]catalogedit.VersionInfo)
	conflicts := []entryKey{}
	for _, entry := range row.Entries {
		if versions[entry.Dir] == nil {
			versions[entry.Dir], err = catalogedit.LatestVersions(ctx, s.pool, entry.Dir)
			if err != nil {
				return 0, err
			}
		}
		if versions[entry.Dir][entry.Key].Version != entry.After {
			conflicts = append(conflicts, entry.entryKey)
		}
	}
	if len(conflicts) != 0 {
		return 0, &catalog.PublishError{
			Status: http.StatusConflict, Code: codePrefix + "rollback_conflict", Message: "导入写入的目录条目已有更新，无法回滚",
			Params: map[string]any{"entries": conflicts},
		}
	}
	residual, _, err := s.store.latestBefore(ctx, id)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()

	s.publishMu.Lock()
	s.paused++
	s.publishMu.Unlock()
	paused := true
	defer func() {
		if paused {
			s.publishMu.Lock()
			s.paused--
			s.publishMu.Unlock()
		}
	}()

	note := fmt.Sprintf("回滚 Alertmanager 配置导入 #%d", id)
	if err := s.revertEntries(ctx, row.Entries, actor, note, false); err != nil {
		return 0, err
	}
	var rollbackID int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.channels.DeleteImportedChannels(ctx, tx, row.ChannelIDs, actor); err != nil {
			return err
		}
		var err error
		rollbackID, err = s.store.Save(ctx, tx, residual, importRecord{
			Kind: "rollback", Status: "applied", Source: row.Source, CreatedBy: actor, Note: note, RollbackOf: &id,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE alertmanager_residual SET rolled_back_at=now() WHERE id=$1", id); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, "alertmanager.config.rollback", "alertmanager.config",
			map[string]any{"id": rollbackID, "rollback_of": id})
	})
	if err != nil {
		return 0, err
	}

	s.publishMu.Lock()
	s.paused--
	paused = false
	err = s.publish(ctx)
	s.publishMu.Unlock()
	if err != nil {
		return 0, problem(http.StatusBadGateway, "am_rollback_publish_failed", "已回滚，但下发到 Alertmanager 失败")
	}
	return rollbackID, nil
}

// importNote marks the catalog versions an import writes, so a crashed one can be found and undone.
func importNote(id int64) string { return fmt.Sprintf("导入 Alertmanager 配置 #%d", id) }

// RecoverImports finishes the imports a stopped process left applying: the catalog entries they
// wrote (found by their version note) are put back, the channels they created are deleted, and the
// record is marked failed, with an audit row. Run at startup, before anyone can edit.
func (s *Service) RecoverImports(ctx context.Context) error {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	rows, err := s.pool.Query(ctx, `SELECT id, channel_ids FROM alertmanager_residual WHERE status = 'applying' ORDER BY id DESC`)
	if err != nil {
		return err
	}
	stuck, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		ID         int64
		ChannelIDs []int64
	}])
	if err != nil || len(stuck) == 0 {
		return err
	}

	s.publishMu.Lock()
	s.paused++
	s.publishMu.Unlock()
	var failures error
	for _, row := range stuck {
		rows, err := s.pool.Query(ctx, `SELECT category, entry_key, version FROM catalog_versions
			WHERE note = $1 ORDER BY id`, importNote(row.ID))
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		var entries []importEntry
		var entry importEntry
		_, err = pgx.ForEachRow(rows, []any{&entry.Dir, &entry.Key, &entry.After}, func() error {
			entry.Before = entry.After - 1
			entries = append(entries, entry)
			return nil
		})
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		revertErr := s.revertEntries(ctx, entries, "system", fmt.Sprintf("撤回中断的 Alertmanager 配置导入 #%d", row.ID), true)
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := s.channels.DeleteImportedChannels(ctx, tx, row.ChannelIDs, "system"); err != nil {
				return err
			}
			if err := s.store.setImportStatus(ctx, tx, row.ID, "failed", entries); err != nil {
				return err
			}
			detail := map[string]any{"id": row.ID, "entries": len(entries), "channels": len(row.ChannelIDs)}
			if revertErr != nil {
				detail["revert_error"] = revertErr.Error()
			}
			return auth.AuditDetailIn(ctx, tx, "system", "alertmanager.config.import_recover", "alertmanager.config", detail)
		})
		failures = errors.Join(failures, revertErr, err)
	}
	s.publishMu.Lock()
	s.paused--
	failures = errors.Join(failures, s.publish(ctx))
	s.publishMu.Unlock()
	return failures
}
