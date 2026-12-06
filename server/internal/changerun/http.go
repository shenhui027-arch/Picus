package changerun

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/changeskill"
	"picus/internal/httpapi"
)

// Register adds the change run API. Error codes use the "change_run." prefix.
//
//	GET  /api/v1/change-skills/{id}/run-options               -> RunOptions            operator
//	POST /api/v1/change-skills/{id}/runs        StartRequest  -> Run (201)             operator
//	GET  /api/v1/change-runs?status=&revision_id=             -> {"items": []Summary}  operator
//	GET  /api/v1/change-runs/{id}                             -> Run                   operator
//	POST /api/v1/change-runs/{id}/precheck                    -> Run                   operator (requester or admin)
//	POST /api/v1/change-runs/{id}/resume                      -> Run                   operator (requester or admin)
//	POST /api/v1/change-runs/{id}/group-approval              -> Run                   operator (requester)
//	POST /api/v1/change-runs/{id}/cancel        {"note"}      -> Run                   operator (requester or admin)
//	POST /api/v1/change-runs/{id}/rollback      {"note"}      -> Run                   operator
//	POST /api/v1/change-runs/{id}/steps/{step}/retry          -> Run                   operator (requester or admin)
//	POST /api/v1/change-runs/{id}/steps/{step}/resolve Resolution -> Run               operator (not the requester)
//	GET  /api/v1/change-runs/{id}/steps/{step}/op             -> edgeproto.ChangeReceipt operator
//
// Approving a step is not here: it is the approvals API (POST /api/v1/approvals/{id}/approve),
// console only, never by the run's requester.
//
// Errors:
//
//	400 change_run.invalid_id / invalid_body / invalid_text / invalid_status
//	404 change_run.not_found, change_run.revision_not_found
//	409 change_run.not_published, change_run.not_executable, change_run.digest_changed
//	400 change_run.bad_binding (with "role"), change_run.bad_params (with "param"), change_run.bad_version_pair
//	409 change_run.state                the run or step does not allow this now
//	409 change_run.not_eligible         fewer than 3 counted successes in this scope
//	409 change_run.nothing_to_group     every write step needs its own approval
//	403 change_run.not_requester        only the requester or an admin
//	403 change_run.self_resolve         the requester may not resolve an unknown step
//	409 change_run.resolution           contradicts the Edge's ledger
//	502 change_run.edge_unreachable     change.op could not be asked
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/change-skills/{id}/run-options", "operator", m.optionsHTTP)
	r.Handle("POST /api/v1/change-skills/{id}/runs", "operator", m.startHTTP)
	r.Handle("GET /api/v1/change-runs", "operator", m.listHTTP)
	r.Handle("GET /api/v1/change-runs/{id}", "operator", m.getHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/precheck", "operator", m.refreshHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/resume", "operator", m.resumeHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/group-approval", "operator", m.groupHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/cancel", "operator", m.cancelHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/rollback", "operator", m.rollbackHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/steps/{step}/retry", "operator", m.retryHTTP)
	r.Handle("POST /api/v1/change-runs/{id}/steps/{step}/resolve", "operator", m.resolveHTTP)
	r.Handle("GET /api/v1/change-runs/{id}/steps/{step}/op", "operator", m.opHTTP)
}

// RunOptions is what the start form needs for one published revision.
type RunOptions struct {
	RevisionID          int64                     `json:"revision_id"`
	SkillName           string                    `json:"skill_name"`
	Revision            int                       `json:"revision"`
	Digest              string                    `json:"content_digest"`
	Component           string                    `json:"component"`
	Kind                string                    `json:"kind"`
	RequiresVersionPair bool                      `json:"requires_version_pair"`
	VersionPairs        []changeskill.VersionPair `json:"version_pairs"`
	Roles               []changeskill.PlanRole    `json:"roles"`
	Params              []changeskill.PlanParam   `json:"params"`
	// Devices are every device with whether it could be bound: FeatureChange declared, actions on,
	// and the plan's actions allowed by its reported scope (Reasons otherwise).
	Devices []DeviceOption `json:"devices"`
	// Eligibility is per environment label already used with this revision (key "" = none).
	Eligibility map[string]Eligibility `json:"eligibility"`
}

// DeviceOption is one device of the start form.
type DeviceOption struct {
	ID       int64        `json:"id"`
	Name     string       `json:"name"`
	Online   bool         `json:"online"`
	Bindable bool         `json:"bindable"`
	Reasons  []HostReason `json:"reasons,omitempty"`
}

// Options returns the start form's data for revision id.
func (m *Module) Options(ctx context.Context, user auth.User, revisionID int64) (RunOptions, error) {
	var p changeskill.Published
	eligibility := map[string]Eligibility{}
	// ReadPublished locks the revision FOR SHARE, which PostgreSQL requires a read/write transaction for.
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		p, err = changeskill.ReadPublished(ctx, tx, revisionID)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (environment) environment, scope_key FROM change_runs
			WHERE revision_id=$1 ORDER BY environment, created_at DESC, id DESC`, revisionID)
		if err != nil {
			return err
		}
		type scope struct{ environment, key string }
		scopes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (scope, error) {
			var s scope
			err := row.Scan(&s.environment, &s.key)
			return s, err
		})
		if err != nil {
			return err
		}
		for _, s := range scopes {
			e, err := ReadEligibility(ctx, tx, s.key)
			if err != nil {
				return err
			}
			eligibility[s.environment] = e
		}
		return nil
	})
	if err != nil {
		return RunOptions{}, err
	}
	entry, ok := changeskill.Current().Component(p.Component)
	if !ok {
		return RunOptions{}, ErrNotExecutable
	}
	devices, err := m.devs.Devices(ctx)
	if err != nil {
		return RunOptions{}, err
	}
	values, kinds := map[string]string{}, map[string]string{}
	for _, param := range p.Plan.Params {
		values[param.Name], kinds[param.Name] = param.Default, param.Kind
	}
	options := RunOptions{RevisionID: p.ID, SkillName: p.SkillName, Revision: p.Revision, Digest: p.Digest,
		Component: p.Component, Kind: p.Plan.Kind, RequiresVersionPair: p.Plan.SwitchesVersion(),
		VersionPairs: append([]changeskill.VersionPair{}, p.Plan.VersionPairs...), Roles: p.Plan.Roles,
		Params: p.Plan.Params, Devices: make([]DeviceOption, 0, len(devices)), Eligibility: eligibility}
	for _, device := range devices {
		d := DeviceOption{ID: device.ID, Name: device.Name, Online: device.Status == "online"}
		scope := device.Facts.Scope
		if reason := deviceChangeReason(device); reason != "" {
			d.Reasons = append(d.Reasons, HostReason{Reason: reason})
		} else {
			roots := configRoots(entry, scope)
			for i, step := range p.Plan.Steps {
				if step.Action == "" {
					continue
				}
				params := resolveStepParams(step.Params, values, kinds, roots)
				complete := true
				for key, value := range step.Params {
					if key == "from_version" || key == "to_version" {
						continue // The version pair does not affect the host's package grant.
					}
					if strings.HasPrefix(value, "{{") && strings.HasSuffix(value, "}}") && params[key] == "" {
						complete = false
						break
					}
				}
				if complete {
					if why := scope.Check(step.Action, params); why != "" {
						d.Reasons = append(d.Reasons, HostReason{Reason: ReasonNotAllowed, Seq: i + 1, Detail: why})
					}
				}
			}
		}
		d.Bindable = len(d.Reasons) == 0
		options.Devices = append(options.Devices, d)
	}
	return options, nil
}

// The handlers follow internal/changeskill/http.go: parse path ids (positive int64, else
// change_run.invalid_id; {step} the same), httpapi.ReadJSON bodies, reject NUL in strings, call the
// method, map errors with errors.Is to the codes on Register (ErrNotFound / pgx.ErrNoRows ->
// not_found; changeskill.ErrNotPublished -> not_published; ...), anything else httpapi.Fail.
// Messages are zh-CN. Mutations return the run as Get shows it to the user.

func (m *Module) optionsHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeRunID(w, r.PathValue("id"))
	if !ok {
		return
	}
	options, err := m.Options(r.Context(), user, id)
	replyChangeRun(w, r, options, err, http.StatusOK, true)
}

func (m *Module) startHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := changeRunID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var in StartRequest
	if !readChangeJSON(w, r, &in) || !validChangeText(w, in.Digest, in.FromVersion, in.ToVersion, in.Environment, in.Note) {
		return
	}
	for role := range in.Bindings {
		if !validChangeText(w, role) {
			return
		}
	}
	for name, value := range in.Params {
		if !validChangeText(w, name, value) {
			return
		}
	}
	if utf8.RuneCountInString(in.Environment) > 64 || utf8.RuneCountInString(in.Note) > 500 {
		invalidChangeBody(w, "环境最多 64 个字符，说明最多 500 个字符")
		return
	}
	run, err := m.Start(r.Context(), user, id, in)
	replyChangeRun(w, r, run, err, http.StatusCreated, true)
}

func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	query := r.URL.Query()
	status := query.Get("status")
	switch status {
	case "", RunPrechecking, RunPrecheckFailed, RunReady, RunRunning, RunPaused, RunUnknown, RunFailed,
		RunSucceeded, RunCancelled, RunExpired, RunRollingBack, RunRolledBack, RunRollbackFailed, RunManual:
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_run.invalid_status", "运行状态无效")
		return
	}
	var revisionID int64
	if query.Has("revision_id") {
		var ok bool
		revisionID, ok = changeRunID(w, query.Get("revision_id"))
		if !ok {
			return
		}
	}
	items, err := m.List(r.Context(), status, revisionID)
	if items == nil {
		items = []Summary{}
	}
	replyChangeRun(w, r, map[string][]Summary{"items": items}, err, http.StatusOK, false)
}

func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	changeRunHTTP(w, r, user, m.Get)
}

func (m *Module) refreshHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	changeRunHTTP(w, r, user, m.Refresh)
}

func (m *Module) resumeHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	changeRunHTTP(w, r, user, m.Resume)
}

func (m *Module) groupHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	changeRunHTTP(w, r, user, m.RequestGroup)
}

func (m *Module) cancelHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	changeRunNoteHTTP(w, r, user, m.Cancel)
}

func (m *Module) rollbackHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	changeRunNoteHTTP(w, r, user, m.PlanRollback)
}

func (m *Module) retryHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, step, ok := changeRunStepIDs(w, r)
	if !ok {
		return
	}
	run, err := m.Retry(r.Context(), user, id, step)
	replyChangeRun(w, r, run, err, http.StatusOK, false)
}

func (m *Module) resolveHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, step, ok := changeRunStepIDs(w, r)
	if !ok {
		return
	}
	var in Resolution
	if !readChangeJSON(w, r, &in) || !validChangeText(w, in.Note, in.Outcome) {
		return
	}
	// An empty outcome asks Resolve to settle only a refusal confirmed by the Edge ledger.
	switch in.Outcome {
	case "", "succeeded", "failed", "not_run":
	default:
		invalidChangeBody(w, "核对结果须留空或为 succeeded、failed、not_run")
		return
	}
	if (in.Outcome != "" && strings.TrimSpace(in.Note) == "") || utf8.RuneCountInString(in.Note) > 500 {
		invalidChangeBody(w, "核对说明须为 1 到 500 个字符")
		return
	}
	run, err := m.Resolve(r.Context(), user, id, step, in)
	replyChangeRun(w, r, run, err, http.StatusOK, false)
}

func (m *Module) opHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, step, ok := changeRunStepIDs(w, r)
	if !ok {
		return
	}
	receipt, err := m.OpStatus(r.Context(), user, id, step)
	replyChangeRun(w, r, receipt, err, http.StatusOK, false)
}

func changeRunID(w http.ResponseWriter, raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_run.invalid_id", "编号无效")
		return 0, false
	}
	return id, true
}

func changeRunStepIDs(w http.ResponseWriter, r *http.Request) (id, step int64, ok bool) {
	if id, ok = changeRunID(w, r.PathValue("id")); !ok {
		return
	}
	step, ok = changeRunID(w, r.PathValue("step"))
	return
}

func changeRunHTTP(w http.ResponseWriter, r *http.Request, user auth.User, run func(context.Context, auth.User, int64) (Run, error)) {
	id, ok := changeRunID(w, r.PathValue("id"))
	if !ok {
		return
	}
	result, err := run(r.Context(), user, id)
	replyChangeRun(w, r, result, err, http.StatusOK, false)
}

func changeRunNoteHTTP(w http.ResponseWriter, r *http.Request, user auth.User, run func(context.Context, auth.User, int64, string) (Run, error)) {
	id, ok := changeRunID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	if r.Body != nil && r.Body != http.NoBody && !readChangeJSON(w, r, &in) {
		return
	}
	if !validChangeText(w, in.Note) {
		return
	}
	if utf8.RuneCountInString(in.Note) > 500 {
		invalidChangeBody(w, "说明最多 500 个字符")
		return
	}
	result, err := run(r.Context(), user, id, in.Note)
	replyChangeRun(w, r, result, err, http.StatusOK, false)
}

func validChangeText(w http.ResponseWriter, values ...string) bool {
	for _, value := range values {
		if strings.ContainsRune(value, 0) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_run.invalid_text", "文本不能包含空字符")
			return false
		}
	}
	return true
}

func invalidChangeBody(w http.ResponseWriter, message string) {
	httpapi.WriteErrorCode(w, http.StatusBadRequest, "change_run.invalid_body", message)
}

// Keep the shared body parser's bounds, strict fields and content type, translating its JSON error for this API.
func readChangeJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	wrapped := &changeBodyWriter{ResponseWriter: w}
	parsed := httpapi.ReadJSON(wrapped, r, into)
	if wrapped.invalid {
		invalidChangeBody(w, "请求体不是合法的 JSON")
	}
	return parsed
}

type changeBodyWriter struct {
	http.ResponseWriter
	invalid bool
}

func (w *changeBodyWriter) WriteHeader(status int) {
	if status == http.StatusBadRequest {
		w.invalid = true
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *changeBodyWriter) Write(p []byte) (int, error) {
	if w.invalid {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

var (
	errSelfResolve     = errors.New("requester cannot resolve an unknown step")
	errEdgeUnreachable = errors.New("cannot query Edge operation ledger")
)

var changeRunAPIErrors = []struct {
	err                error
	status             int
	code, text, detail string
}{
	{ErrNotFound, 404, "not_found", "技能运行不存在", ""},
	{ErrNotPublished, 409, "not_published", "技能修订尚未发布", ""},
	{ErrNotExecutable, 409, "not_executable", "技能包含不可执行的步骤", ""},
	{ErrDigestChanged, 409, "digest_changed", "技能内容已变更，请重新打开", ""},
	{ErrBadBinding, 400, "bad_binding", "角色绑定的设备不符合计划", "role"},
	{ErrBadParams, 400, "bad_params", "参数超出允许范围", "param"},
	{ErrBadVersionPair, 400, "bad_version_pair", "版本对不在技能计划中", ""},
	{ErrState, 409, "state", "当前运行状态不允许此操作", ""},
	{ErrNotEligible, 409, "not_eligible", "此范围还没有三次有效成功", ""},
	{ErrNothingToGroup, 409, "nothing_to_group", "所有写步骤均须单独审批", ""},
	{ErrNothingWritten, 409, "nothing_written", "这次运行没有改动过主机，不需要回滚", ""},
	{ErrNotRequester, 403, "not_requester", "当前用户无权执行此操作", ""},
	{errSelfResolve, 403, "self_resolve", "发起人不能核对自己运行的未知步骤", ""},
	{ErrResolution, 409, "resolution", "核对结果与 Edge 记录矛盾", ""},
	{errEdgeUnreachable, 502, "edge_unreachable", "无法查询主机 Edge 的操作记录", ""},
}

// ErrorCodes lists the suffixes translated under errors.change_run.
func ErrorCodes() []string {
	codes := []string{"invalid_id", "invalid_body", "invalid_text", "invalid_status", "revision_not_found"}
	for _, item := range changeRunAPIErrors {
		codes = append(codes, item.code)
	}
	return codes
}

func replyChangeRun(w http.ResponseWriter, r *http.Request, value any, err error, status int, revision bool) {
	if err == nil {
		httpapi.WriteJSON(w, status, value)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if revision {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "change_run.revision_not_found", "技能修订不存在")
			return
		}
		err = ErrNotFound
	} else if errors.Is(err, changeskill.ErrNotPublished) {
		err = ErrNotPublished
	}
	for _, item := range changeRunAPIErrors {
		if !errors.Is(err, item.err) {
			continue
		}
		if item.detail != "" {
			value, _ := strings.CutPrefix(err.Error(), item.err.Error())
			value = strings.TrimPrefix(value, ": ")
			httpapi.WriteErrorParams(w, item.status, "change_run."+item.code, item.text, map[string]any{item.detail: value})
		} else {
			httpapi.WriteErrorCode(w, item.status, "change_run."+item.code, item.text)
		}
		return
	}
	httpapi.Fail(slog.Default(), w, r, err)
}
