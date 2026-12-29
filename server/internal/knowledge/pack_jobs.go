package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

type packProgress struct {
	Done        int    `json:"done"`
	Total       int    `json:"total"`
	CurrentPath string `json:"current_path"`
}

type packImportResult struct {
	New             int                 `json:"new"`
	Updated         int                 `json:"updated"`
	Skipped         int                 `json:"skipped"`
	Conflicts       int                 `json:"conflicts"`
	Failed          int                 `json:"failed"`
	Deleted         int                 `json:"deleted"`
	VectorsInserted int64               `json:"vectors_inserted"`
	VectorsDecision string              `json:"vectors_decision"`
	Failures        []packImportFailure `json:"failures"`
}

type packImportFailure struct {
	Path        string         `json:"path"`
	Error       string         `json:"error"`
	ErrorCode   string         `json:"error_code,omitempty"`
	ErrorParams map[string]any `json:"error_params,omitempty"`
}

func (r *packImportResult) failDocument(filePath string, err error) bool {
	var ue *userError
	if !errors.As(err, &ue) {
		return false
	}
	r.Failed++
	if len(r.Failures) < 100 {
		failure := packImportFailure{Path: filePath, Error: ue.message, ErrorCode: "knowledge.pack_document_invalid"}
		if ue.code != "" {
			failure.ErrorCode, failure.ErrorParams = ue.code, ue.params
		}
		r.Failures = append(r.Failures, failure)
	}
	return true
}

type packImportJob struct {
	ID          int64             `json:"id"`
	State       string            `json:"state"`
	PackID      string            `json:"pack_id"`
	Origin      string            `json:"origin"`
	Plan        packPlan          `json:"plan"`
	Progress    packProgress      `json:"progress"`
	Result      *packImportResult `json:"result,omitempty"`
	Error       string            `json:"error"`
	ErrorCode   string            `json:"error_code,omitempty"`
	ErrorParams map[string]any    `json:"error_params,omitempty"`
	Mirror      bool              `json:"mirror"`
	CreatedBy   string            `json:"created_by"`
	CreatedAt   time.Time         `json:"created_at"`
	StartedAt   *time.Time        `json:"started_at"`
	FinishedAt  *time.Time        `json:"finished_at"`
	checked     checkedPackPlan
}

const packJobColumns = `id, state, pack_id, origin, plan, progress, result, error, mirror, created_by, created_at, started_at, finished_at`

func scanPackJob(row pgx.Row) (packImportJob, error) {
	var job packImportJob
	var plan, progress, result []byte
	err := row.Scan(&job.ID, &job.State, &job.PackID, &job.Origin, &plan, &progress, &result,
		&job.Error, &job.Mirror, &job.CreatedBy, &job.CreatedAt, &job.StartedAt, &job.FinishedAt)
	if err != nil {
		return job, err
	}
	if err := json.Unmarshal(plan, &job.checked); err != nil {
		return job, err
	}
	job.Plan = job.checked.packPlan
	if err := json.Unmarshal(progress, &job.Progress); err != nil {
		return job, err
	}
	if string(result) != "{}" {
		var stored *struct {
			packImportResult
			ErrorCode   string         `json:"error_code"`
			ErrorParams map[string]any `json:"error_params"`
		}
		if err := json.Unmarshal(result, &stored); err != nil {
			return job, err
		}
		if stored != nil {
			job.Result = &stored.packImportResult
			job.ErrorCode, job.ErrorParams = stored.ErrorCode, stored.ErrorParams
			for i := range job.Result.Failures {
				if job.Result.Failures[i].ErrorCode == "" {
					job.Result.Failures[i].ErrorCode = "knowledge.pack_document_invalid"
				}
			}
		}
	}
	if job.State == "interrupted" {
		job.ErrorCode, job.ErrorParams = "knowledge.pack_interrupted", nil
	} else if job.State == "failed" && job.ErrorCode == "" {
		job.ErrorCode = "knowledge.pack_failed"
	}
	return job, nil
}

func (s *store) packJob(ctx context.Context, id int64) (packImportJob, error) {
	return scanPackJob(s.pool.QueryRow(ctx, `SELECT `+packJobColumns+` FROM knowledge_import_jobs WHERE id = $1`, id))
}

func (m *Module) packFilename(id int64) string {
	// Neither an archive path nor a database path is used for filesystem operations.
	return filepath.Join(m.dataDir, "kb-import", strconv.FormatInt(id, 10)+".tar.gz")
}

func (m *Module) removePackFile(id int64) {
	if err := os.Remove(m.packFilename(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.log.Warn("remove knowledge import pack", "job", id, "error", err)
	}
}

func (m *Module) recoverPackJobs(ctx context.Context) error {
	rows, err := m.store.pool.Query(ctx, `UPDATE knowledge_import_jobs SET state = 'interrupted',
		error = '平台重启，导入已中断，请重新上传', finished_at = now() WHERE state = 'running' RETURNING id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		m.removePackFile(id)
	}
	return nil
}

func (m *Module) expirePackJobs(ctx context.Context) error {
	rows, err := m.store.pool.Query(ctx, `DELETE FROM knowledge_import_jobs
		WHERE state = 'checked' AND created_at < now() - interval '1 hour' RETURNING id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		m.removePackFile(id)
	}
	return nil
}

type packRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func packJobStateError() error {
	return userErrorCode("knowledge.pack_job_state", "导入任务状态已变化，请重新查看或上传")
}

func (m *Module) startPackJob(ctx context.Context, id int64, mirror bool, actor string) (packImportJob, error) {
	m.packMu.Lock()
	defer m.packMu.Unlock()
	if m.packClosed || m.packCtx.Err() != nil {
		return packImportJob{}, userErrorCode("knowledge.pack_stopping", "平台正在停止，请稍后重新上传")
	}
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		return packImportJob{}, err
	}
	defer tx.Rollback(ctx)
	job, err := scanPackJob(tx.QueryRow(ctx, `SELECT `+packJobColumns+` FROM knowledge_import_jobs WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return job, err
	}
	if job.State != "checked" || job.checked.ManifestHash == "" {
		return job, packJobStateError()
	}
	progress := packProgress{Total: job.Plan.Documents.New + job.Plan.Documents.Update + job.Plan.Documents.Same + job.Plan.Documents.Conflict}
	raw, err := json.Marshal(progress)
	if err != nil {
		return job, err
	}
	job, err = scanPackJob(tx.QueryRow(ctx, `UPDATE knowledge_import_jobs SET state = 'running', mirror = $2,
		started_at = now(), progress = $3 WHERE id = $1 RETURNING `+packJobColumns, id, mirror, raw))
	if err != nil {
		return job, err
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, "knowledge.import", job.PackID,
		map[string]any{"state": "running", "pack_id": job.PackID, "origin": job.Origin, "mirror": mirror, "job": id}); err != nil {
		return job, err
	}
	if err := tx.Commit(ctx); err != nil {
		return job, err
	}
	// Keep the request's audit source, but cancellation belongs to the module and the job.
	workCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(m.packCtx, cancel)
	run := &packRun{cancel: cancel, done: make(chan struct{})}
	m.packRuns[id] = run
	m.packWG.Add(1)
	go func() {
		defer m.packWG.Done()
		defer func() {
			stop()
			cancel()
			m.packMu.Lock()
			delete(m.packRuns, id)
			close(run.done)
			m.packMu.Unlock()
		}()
		result, err := m.executePackJob(workCtx, job, actor)
		m.finishPackJob(workCtx, job, result, err, actor)
	}()
	return job, nil
}

func (conn *indexSession) savePackProgress(ctx context.Context, id int64, progress packProgress) error {
	raw, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	tag, err := conn.Exec(ctx, `UPDATE knowledge_import_jobs SET progress = $2 WHERE id = $1 AND state = 'running'`, id, raw)
	if err == nil && tag.RowsAffected() == 0 {
		return context.Canceled
	}
	return err
}

func packResultDetail(result packImportResult) map[string]any {
	return map[string]any{"new": result.New, "updated": result.Updated, "skipped": result.Skipped,
		"conflicts": result.Conflicts, "failed": result.Failed, "deleted": result.Deleted,
		"vectors_inserted": result.VectorsInserted, "vectors_decision": result.VectorsDecision}
}

func (m *Module) finishPackJob(workCtx context.Context, job packImportJob, result packImportResult, workErr error, actor string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(workCtx), 15*time.Second)
	defer cancel()
	state, message := "done", ""
	var code string
	var params map[string]any
	if workErr != nil {
		state, message, code = "failed", "导入失败", "knowledge.pack_failed"
		var ue *userError
		if errors.As(workErr, &ue) {
			message = ue.message
			if ue.code != "" {
				code, params = ue.code, ue.params
			}
		}
		if m.packCtx.Err() != nil {
			state, message = "interrupted", "平台停止，导入已中断，请重新上传"
			code, params = "", nil
		}
		m.log.Warn("import knowledge pack", "job", job.ID, "error", workErr)
	}
	err := func() error {
		tx, err := m.store.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		var current string
		if err := tx.QueryRow(ctx, `SELECT state FROM knowledge_import_jobs WHERE id = $1 FOR UPDATE`, job.ID).Scan(&current); err != nil {
			return err
		}
		if current == "cancelled" {
			state, message = "cancelled", ""
			code, params = "", nil
		} else if current != "running" {
			return packJobStateError()
		}
		raw, err := json.Marshal(struct {
			packImportResult
			ErrorCode   string         `json:"error_code,omitempty"`
			ErrorParams map[string]any `json:"error_params,omitempty"`
		}{result, code, params})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE knowledge_import_jobs SET state = $2, result = $3, error = $4,
			finished_at = now() WHERE id = $1`, job.ID, state, raw, message); err != nil {
			return err
		}
		detail := packResultDetail(result)
		detail["pack_id"], detail["origin"], detail["state"], detail["job"] = job.PackID, job.Origin, state, job.ID
		if err := auth.AuditDetailIn(ctx, tx, actor, "knowledge.import", job.PackID, detail); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		m.log.Error("finish knowledge import", "job", job.ID, "error", err)
		return
	}
	if state == "done" || state == "failed" || state == "cancelled" || state == "interrupted" {
		m.removePackFile(job.ID)
	}
	m.searchStatus.Store(nil)
	if m.packCtx.Err() == nil {
		m.wakeIndexer()
	}
}

func (m *Module) cancelPackJob(ctx context.Context, id int64, actor string) (packImportJob, error) {
	m.packMu.Lock()
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		m.packMu.Unlock()
		return packImportJob{}, err
	}
	defer tx.Rollback(ctx)
	job, err := scanPackJob(tx.QueryRow(ctx, `SELECT `+packJobColumns+` FROM knowledge_import_jobs WHERE id = $1 FOR UPDATE`, id))
	if err == nil && job.State != "checked" && job.State != "running" {
		err = packJobStateError()
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE knowledge_import_jobs SET state = 'cancelled', finished_at = now() WHERE id = $1`, id)
	}
	if err == nil {
		err = auth.AuditDetailIn(ctx, tx, actor, "knowledge.import", job.PackID,
			map[string]any{"state": "cancelled", "pack_id": job.PackID, "origin": job.Origin, "job": id})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	run := m.packRuns[id]
	if err == nil && run != nil {
		run.cancel()
	}
	m.packMu.Unlock()
	if err != nil {
		return job, err
	}
	if run != nil {
		select {
		case <-run.done:
		case <-ctx.Done():
			return job, ctx.Err()
		}
	}
	m.removePackFile(id)
	return m.store.packJob(ctx, id)
}

func (m *Module) stopPackJobs(ctx context.Context) {
	m.packMu.Lock()
	m.packClosed = true
	m.packCancel()
	m.packMu.Unlock()
	done := make(chan struct{})
	go func() {
		m.packWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		m.log.Warn("knowledge imports still stopping", "error", ctx.Err())
	}
}
