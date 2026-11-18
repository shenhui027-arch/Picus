package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

func (m *Module) registerPacks(r *httpapi.Router) {
	r.Handle("POST /api/v1/knowledge/export", "admin", m.exportPack)
	r.Handle("POST /api/v1/knowledge/import", "admin", m.uploadPack)
	r.Handle("GET /api/v1/knowledge/import", "admin", m.latestPackJob)
	r.Handle("GET /api/v1/knowledge/import/{id}", "admin", m.getPackJob)
	r.Handle("POST /api/v1/knowledge/import/{id}/start", "admin", m.startPack)
	r.Handle("POST /api/v1/knowledge/import/{id}/cancel", "admin", m.cancelPack)
}

func (m *Module) exportPack(w http.ResponseWriter, r *http.Request, user auth.User) {
	var req packExportRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	p, err := m.stageExport(r.Context(), req)
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	defer p.close()
	if err := m.auditExport(r.Context(), user.Username, p); err != nil {
		m.writePackError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="picus-knowledge-%s.tar.gz"`, m.now().In(m.loc).Format(time.DateOnly)))
	w.Header().Set("Cache-Control", "no-store")
	vectors := "none"
	if len(p.manifest.Files) == len(packNames) {
		vectors = "included"
	}
	w.Header().Set("X-Picus-Vectors", vectors)
	if err := p.write(w); err != nil {
		m.log.Warn("stream knowledge export", "pack", p.manifest.PackID, "error", err)
	}
}

func (m *Module) uploadPack(w http.ResponseWriter, r *http.Request, user auth.User) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/gzip" {
		m.writePackError(w, r, packInvalid())
		return
	}
	if m.dataDir == "" {
		m.writePackError(w, r, userErrorCode("knowledge.pack_storage", "知识库包存储目录不可用"))
		return
	}
	ctx := r.Context()
	if err := m.expirePackJobs(ctx); err != nil {
		m.writePackError(w, r, err)
		return
	}
	if err := os.MkdirAll(filepath.Join(m.dataDir, "kb-import"), 0700); err != nil {
		m.writePackError(w, r, err)
		return
	}
	var id int64
	if err := m.store.pool.QueryRow(ctx, `INSERT INTO knowledge_import_jobs (state, created_by) VALUES ('checked', $1) RETURNING id`, user.Username).Scan(&id); err != nil {
		m.writePackError(w, r, err)
		return
	}
	kept := false
	defer func() {
		if !kept {
			m.removePackFile(id)
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if _, err := m.store.pool.Exec(cleanup, `DELETE FROM knowledge_import_jobs WHERE id = $1`, id); err != nil {
				m.log.Error("remove rejected knowledge job", "job", id, "error", err)
			}
		}
	}()
	file, err := os.OpenFile(m.packFilename(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, importPackMax)
	_, copyErr := io.Copy(file, &packContextReader{ctx: ctx, r: r.Body})
	closeErr := file.Close()
	if closeErr != nil {
		m.writePackError(w, r, closeErr)
		return
	}
	if copyErr != nil {
		var tooLarge *http.MaxBytesError
		var storageError *os.PathError
		if errors.As(copyErr, &tooLarge) {
			httpapi.WriteErrorCode(w, http.StatusRequestEntityTooLarge, "knowledge.pack_too_large", "知识库包超过 8 GiB")
		} else if errors.As(copyErr, &storageError) {
			m.writePackError(w, r, copyErr)
		} else {
			m.writePackError(w, r, packInvalid())
		}
		return
	}
	input, err := os.Open(m.packFilename(id))
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	plan, read, checkErr := m.checkPack(ctx, input, packTrust{passphrase: r.Header.Get("X-Picus-Passphrase")})
	_ = input.Close()
	if checkErr != nil {
		if err := auth.AuditDetailIn(ctx, m.store.pool, user.Username, "knowledge.import", "rejected",
			map[string]any{"state": "rejected", "job": id}); err != nil {
			m.writePackError(w, r, err)
			return
		}
		m.writePackError(w, r, checkErr)
		return
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE knowledge_import_jobs SET file = $2, pack_id = $3, origin = $4, plan = $5
		WHERE id = $1 AND state = 'checked'`, id, m.packFilename(id), read.manifest.PackID, read.manifest.Origin, raw)
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		m.writePackError(w, r, packJobStateError())
		return
	}
	if err := auth.AuditDetailIn(ctx, tx, user.Username, "knowledge.import", read.manifest.PackID,
		map[string]any{"state": "checked", "pack_id": read.manifest.PackID, "origin": read.manifest.Origin, "plan": plan.packPlan, "job": id}); err != nil {
		m.writePackError(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		m.writePackError(w, r, err)
		return
	}
	kept = true
	job, err := m.store.packJob(ctx, id)
	if err != nil {
		m.writePackError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpapi.WriteJSON(w, http.StatusOK, job)
}

func packJobID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, pgx.ErrNoRows
	}
	return id, nil
}

func (m *Module) latestPackJob(w http.ResponseWriter, r *http.Request, _ auth.User) {
	job, err := scanPackJob(m.store.pool.QueryRow(r.Context(), `SELECT `+packJobColumns+` FROM knowledge_import_jobs
		WHERE file <> '' AND (state = 'running' OR (state = 'checked' AND created_at >= now() - interval '1 hour'))
		ORDER BY (state = 'running') DESC, id DESC LIMIT 1`))
	w.Header().Set("Cache-Control", "no-store")
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteJSON(w, http.StatusOK, nil)
	} else if err != nil {
		m.writePackError(w, r, err)
	} else {
		httpapi.WriteJSON(w, http.StatusOK, job)
	}
}

func (m *Module) getPackJob(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, err := packJobID(r)
	if err == nil {
		var job packImportJob
		job, err = m.store.packJob(r.Context(), id)
		if err == nil {
			w.Header().Set("Cache-Control", "no-store")
			httpapi.WriteJSON(w, http.StatusOK, job)
			return
		}
	}
	m.writePackError(w, r, err)
}

func (m *Module) startPack(w http.ResponseWriter, r *http.Request, user auth.User) {
	var req struct {
		Mirror bool `json:"mirror"`
	}
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	id, err := packJobID(r)
	if err == nil {
		var job packImportJob
		job, err = m.startPackJob(r.Context(), id, req.Mirror, user.Username)
		if err == nil {
			httpapi.WriteJSON(w, http.StatusAccepted, job)
			return
		}
	}
	m.writePackError(w, r, err)
}

func (m *Module) cancelPack(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := packJobID(r)
	if err == nil {
		var job packImportJob
		job, err = m.cancelPackJob(r.Context(), id, user.Username)
		if err == nil {
			httpapi.WriteJSON(w, http.StatusOK, job)
			return
		}
	}
	m.writePackError(w, r, err)
}

func (m *Module) writePackError(w http.ResponseWriter, r *http.Request, err error) {
	var ue *userError
	switch {
	case errors.As(err, &ue):
		status := http.StatusBadRequest
		if ue.code == "knowledge.pack_job_state" {
			status = http.StatusConflict
		}
		httpapi.WriteErrorParams(w, status, ue.code, ue.message, ue.params)
	case errors.Is(err, pgx.ErrNoRows):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.pack_job_not_found", "导入任务不存在或已过期")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
}
