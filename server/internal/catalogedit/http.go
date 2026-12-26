package catalogedit

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/httpapi"
)

const api = "/api/v1/catalog"

func (s *Service) Register(r *httpapi.Router) {
	entries := api + "/{dir}/entries/{key}"
	r.Handle("GET "+api, "viewer", s.list)
	// The two-segment list and version routes overlap at /versions/entries in ServeMux.
	r.Handle("GET "+api+"/{dir}/{section}", "viewer", s.section)
	r.Handle("GET "+api+"/versions/{id}", "operator", s.version)
	r.Handle("GET "+entries, "viewer", s.entry)
	r.Handle("PUT "+entries, "operator", s.change("put"))
	r.Handle("POST "+entries+"/restore", "operator", s.change("restore"))
	r.Handle("POST "+entries+"/rollback", "operator", s.change("rollback"))
	r.Handle("POST "+api+"/{dir}/batch", "operator", s.batch)
	r.Handle("POST "+api+"/{dir}/validate", "operator", s.validate)
	r.Handle("GET "+entries+"/versions", "viewer", s.versions)
	r.Handle("GET "+entries+"/versions/{id}/preview-rollback", "viewer", s.previewRollback)
	r.Handle("GET "+entries+"/compare", "viewer", s.compare)
	r.Handle("POST "+api+"/{dir}/reload", "operator", s.reload)
	r.Handle("POST "+api+"/{dir}/try", "operator", s.try)
}

func domain(dir string) (catalog.Domain, error) {
	if d, ok := catalog.Lookup(dir); ok {
		return d, nil
	}
	return catalog.Domain{}, refusal(http.StatusNotFound, "not_found", "目录类别不存在", nil)
}

func editableDomain(dir string) (catalog.Domain, error) {
	d, err := domain(dir)
	if err == nil && d.Key == nil {
		err = notEditable()
	}
	return d, err
}

func canWrite(user auth.User, d catalog.Domain) bool {
	role := d.WriteRole
	if role == "" {
		role = "operator"
	}
	return user.Can("operator") && user.Can(role)
}

func writableDomain(dir string, user auth.User, requireEditable bool) (catalog.Domain, error) {
	d, err := domain(dir)
	if err != nil {
		return d, err
	}
	if !canWrite(user, d) {
		return d, refusal(http.StatusForbidden, "forbidden", "没有权限修改此目录类别", nil)
	}
	if requireEditable && d.Key == nil {
		return d, notEditable()
	}
	return d, nil
}

func (s *Service) answer(w http.ResponseWriter, r *http.Request, value any, err error) {
	var refused *apiError
	var publication *catalog.PublishError
	switch {
	case err == nil:
		httpapi.WriteJSON(w, http.StatusOK, value)
	case errors.As(err, &publication):
		httpapi.WriteErrorParams(w, publication.Status, publication.Code, publication.Message, publication.Params)
	case catalog.IsPublishFailure(err):
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "catalog.publish_failed", err.Error())
	case errors.As(err, &refused) && refused.params != nil:
		httpapi.WriteErrorParams(w, refused.status, refused.code, refused.message, refused.params)
	case refused != nil:
		httpapi.WriteErrorCode(w, refused.status, refused.code, refused.message)
	default:
		s.log.Error("catalog request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		httpapi.WriteErrorCode(w, http.StatusInternalServerError, "catalog.internal", "处理目录请求失败")
	}
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, user auth.User) {
	items := []map[string]any{}
	for _, d := range catalog.Domains() {
		unlock := catalog.Lock(d.Dir)
		entries, err := readEntries(s.root, d)
		status := catalog.Status(d.Dir)
		unlock()
		if err != nil {
			s.answer(w, r, nil, err)
			return
		}
		ui := 0
		for _, e := range entries {
			if e.UI != nil {
				ui++
			}
		}
		if status.Warnings == nil {
			status.Warnings = []string{}
		}
		items = append(items, map[string]any{
			"dir": d.Dir, "name": d.Name, "editable": d.Key != nil, "apply_mode": d.Apply,
			"can_edit": d.Key != nil && canWrite(user, d), "fields": append([]catalog.FieldRule{}, d.Fields...),
			"loaded_at": optionalTime(status.LoadedAt), "last_error": status.LastError,
			"last_error_at": optionalTime(status.LastErrorAt), "warnings": status.Warnings,
			"entries": len(entries), "ui_entries": ui,
		})
	}
	s.answer(w, r, map[string]any{"items": items}, nil)
}

func (s *Service) section(w http.ResponseWriter, r *http.Request, _ auth.User) {
	dir, section := r.PathValue("dir"), r.PathValue("section")
	if section != "entries" {
		s.answer(w, r, nil, refusal(http.StatusNotFound, "not_found", "目录接口不存在", nil))
		return
	}
	d, err := domain(dir)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	unlock := catalog.Lock(dir)
	defer unlock()
	entries, err := readEntries(s.root, d)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	latest, err := LatestVersions(r.Context(), s.pool, dir)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	type item struct {
		Key    string   `json:"key"`
		Source string   `json:"source"`
		Layers []string `json:"layers"`
		VersionInfo
	}
	items := make([]item, 0, len(entries))
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		e := entries[key]
		items = append(items, item{Key: key, Source: e.source(), Layers: e.names(), VersionInfo: latest[key]})
	}
	s.answer(w, r, map[string]any{"items": items}, nil)
}

func (s *Service) entry(w http.ResponseWriter, r *http.Request, _ auth.User) {
	d, err := domain(r.PathValue("dir"))
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	unlock := catalog.Lock(d.Dir)
	defer unlock()
	entries, err := readEntries(s.root, d)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	key := r.PathValue("key")
	layers, exists := entries[key]
	if !exists {
		s.answer(w, r, nil, refusal(http.StatusNotFound, "entry_not_found", "目录条目不存在", nil))
		return
	}
	version, err := EntryVersion(r.Context(), s.pool, d.Dir, key)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	result, err := detail(s.root, d, key, layers, version.Version)
	s.answer(w, r, result, err)
}

func (s *Service) change(op string) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, user auth.User) {
		d, err := writableDomain(r.PathValue("dir"), user, true)
		if err != nil {
			s.answer(w, r, nil, err)
			return
		}
		var in changeInput
		if !httpapi.ReadJSON(w, r, &in) {
			return
		}
		result, err := s.commit(r.Context(), d, r.PathValue("key"), op, user.Username, in)
		s.answer(w, r, result, err)
	}
}

func (s *Service) batch(w http.ResponseWriter, r *http.Request, user auth.User) {
	d, err := writableDomain(r.PathValue("dir"), user, true)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	var in struct {
		Items []struct {
			Key     string `json:"key"`
			Restore bool   `json:"restore"`
			payload
		} `json:"items"`
		Note         string         `json:"note"`
		BaseVersions map[string]int `json:"base_versions"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	requests := make([]editRequest, 0, len(in.Items))
	for _, item := range in.Items {
		request := editRequest{key: item.Key, op: "put", payload: item.payload}
		if in.BaseVersions != nil {
			base := in.BaseVersions[item.Key]
			request.baseVersion = &base
		}
		if item.Restore {
			if item.Value != nil || item.YAML != nil {
				s.answer(w, r, nil, refusal(http.StatusBadRequest, "invalid_input", "恢复条目时不能同时填写 value 或 yaml",
					map[string]any{"key": item.Key}))
				return
			}
			request.op, request.skipMissing = "restore", true
		}
		requests = append(requests, request)
	}
	result, err := s.commitBatch(r.Context(), d, requests, user.Username, in.Note, nil)
	s.answer(w, r, result, err)
}

type previewInput struct {
	Key string `json:"key"`
	payload
}

type validation struct {
	OK       bool     `json:"ok"`
	Errors   []Issue  `json:"errors"`
	Warnings []Issue  `json:"warnings"`
	Changes  []Change `json:"changes"`
}

func (s *Service) validate(w http.ResponseWriter, r *http.Request, user auth.User) {
	d, err := writableDomain(r.PathValue("dir"), user, true)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	var in previewInput
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	data, err := candidate(d, in.Key, in.payload)
	if refused, ok := err.(*apiError); ok && refused.status == http.StatusUnprocessableEntity {
		s.answer(w, r, validation{
			Errors: refused.params["errors"].([]Issue), Warnings: refused.params["warnings"].([]Issue), Changes: []Change{},
		}, nil)
		return
	}
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	unlock := catalog.Lock(d.Dir)
	defer unlock()
	before, err := savedUI(s.root, d.Dir, in.Key)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	tmp, err := s.stage(d, []pendingEdit{{key: in.Key, previous: before, after: data}})
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	defer os.RemoveAll(tmp)
	_, err = d.Build(tmp)
	problems, warnings := catalog.SplitIssues(err)
	s.answer(w, r, validation{
		OK: len(problems) == 0, Errors: issuesAt(tmp, problems), Warnings: issuesAt(tmp, warnings),
		Changes: Changes(lastUI(before).data, data),
	}, nil)
}

func (s *Service) versions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	d, err := domain(r.PathValue("dir"))
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	rows, err := s.pool.Query(r.Context(), "SELECT "+versionCols+" FROM catalog_versions WHERE category=$1 AND entry_key=$2 ORDER BY version DESC LIMIT 200",
		d.Dir, r.PathValue("key"))
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			s.answer(w, r, nil, err)
			return
		}
		v = redactedVersion(v)
		items = append(items, map[string]any{
			"id": v.ID, "version": v.Version, "op": v.Op, "source": v.Source, "layer": v.Layer, "file": v.File,
			"actor": v.Actor, "note": v.Note, "created_at": v.CreatedAt, "rollback_of": v.RollbackOf,
			"changes": Changes(yamlBytes(v.Before), yamlBytes(v.After)),
		})
	}
	s.answer(w, r, map[string]any{"items": items}, rows.Err())
}

func (s *Service) version(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.answer(w, r, nil, versionNotFound())
		return
	}
	v, err := getVersion(r.Context(), s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = versionNotFound()
	}
	v = redactedVersion(v)
	s.answer(w, r, struct {
		versionRow
		Changes []Change `json:"changes"`
	}{v, Changes(yamlBytes(v.Before), yamlBytes(v.After))}, err)
}

func (s *Service) scopedVersion(ctx context.Context, dir, key, rawID string) (versionRow, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return versionRow{}, versionNotFound()
	}
	v, err := getVersion(ctx, s.pool, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return v, err
	}
	if err != nil || v.Category != dir || v.Key != key {
		return v, versionNotFound()
	}
	return v, nil
}

func (s *Service) previewRollback(w http.ResponseWriter, r *http.Request, _ auth.User) {
	d, err := domain(r.PathValue("dir"))
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	unlock := catalog.Lock(d.Dir)
	defer unlock()
	key := r.PathValue("key")
	v, err := s.scopedVersion(r.Context(), d.Dir, key, r.PathValue("id"))
	if err == nil {
		err = checkRollbackLayer(v.Layer)
	}
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	entries, err := readEntries(s.root, d)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	var before []byte
	if ui := entries[key].UI; ui != nil {
		before = []byte(ui.YAML)
	}
	s.answer(w, r, map[string]any{"changes": Changes(redactYAML(d.Dir, before), yamlBytes(redactedVersion(v).After))}, nil)
}

func (s *Service) compare(w http.ResponseWriter, r *http.Request, _ auth.User) {
	dir, key, q := r.PathValue("dir"), r.PathValue("key"), r.URL.Query()
	from, err := s.scopedVersion(r.Context(), dir, key, q.Get("from"))
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	to, err := s.scopedVersion(r.Context(), dir, key, q.Get("to"))
	if err == nil && from.Layer != to.Layer {
		err = refusal(http.StatusConflict, "compare_layers", "只能比较同一层的版本", nil)
	}
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	from, to = redactedVersion(from), redactedVersion(to)
	s.answer(w, r, map[string]any{"changes": Changes(yamlBytes(from.After), yamlBytes(to.After))}, nil)
}

func (s *Service) reload(w http.ResponseWriter, r *http.Request, user auth.User) {
	d, err := writableDomain(r.PathValue("dir"), user, false)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	unlock := catalog.Lock(d.Dir)
	defer unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	count := 0
	if d.Key == nil {
		err = auth.AuditDetailIn(ctx, s.pool, user.Username, "catalog.reload", "catalog:"+d.Dir, map[string]any{"file_changes": count})
	} else if _, err = s.healLocked(ctx, d); err == nil {
		count, err = s.scanLocked(ctx, d, user.Username)
	}
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	warnings, reloadErr := catalog.ReloadLocked(s.root, d.Dir)
	if catalog.IsPublishFailure(reloadErr) {
		s.answer(w, r, nil, reloadErr)
		return
	}
	message := ""
	if reloadErr != nil {
		message = reloadErr.Error()
	}
	s.answer(w, r, map[string]any{"file_changes": count, "warnings": issuesAt(s.root, warnings), "error": message}, nil)
}

func (s *Service) try(w http.ResponseWriter, r *http.Request, user auth.User) {
	d, err := writableDomain(r.PathValue("dir"), user, false)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	if d.Try == nil {
		s.answer(w, r, nil, refusal(http.StatusNotFound, "try_unsupported", "此类别暂不支持试用", nil))
		return
	}
	if d.Key == nil {
		s.answer(w, r, nil, notEditable())
		return
	}
	var in struct {
		previewInput
		Input json.RawMessage `json:"input"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	data, err := candidate(d, in.Key, in.payload)
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	unlock := catalog.Lock(d.Dir)
	before, err := savedUI(s.root, d.Dir, in.Key)
	var tmp string
	if err == nil {
		tmp, err = s.stage(d, []pendingEdit{{key: in.Key, previous: before, after: data}})
	}
	unlock()
	if err != nil {
		s.answer(w, r, nil, err)
		return
	}
	defer os.RemoveAll(tmp)
	result, err := d.Try(tmp, in.Input)
	var input *catalog.TryInputError
	var issues catalog.Errors
	_, field := catalogField(err)
	switch {
	case field || errors.As(err, &issues):
		if problems, warnings := catalog.SplitIssues(err); len(problems) > 0 {
			err = invalid(tmp, problems, warnings)
		}
	case errors.As(err, &input):
		err = refusal(http.StatusBadRequest, "try_input", input.Message, map[string]any{"field": input.Field})
	case errors.Is(err, catalog.ErrTryTimeout):
		err = refusal(http.StatusGatewayTimeout, "try_timeout", "试运行超时", nil)
	}
	s.answer(w, r, map[string]any{"result": result}, err)
}
