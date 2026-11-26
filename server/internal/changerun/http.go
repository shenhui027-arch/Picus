package changerun

import (
	"context"
	"errors"
	"net/http"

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
	RevisionID   int64                     `json:"revision_id"`
	SkillName    string                    `json:"skill_name"`
	Revision     int                       `json:"revision"`
	Digest       string                    `json:"content_digest"`
	Component    string                    `json:"component"`
	Kind         string                    `json:"kind"`
	VersionPairs []changeskill.VersionPair `json:"version_pairs"`
	Roles        []changeskill.PlanRole    `json:"roles"`
	Params       []changeskill.PlanParam   `json:"params"`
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
	// TODO(codex): ReadPublished in a read-only tx (ErrNotPublished), entry, m.devs.Devices; per
	// device: link features, Facts.Scope.Actions, Scope.Check for each write step's action with
	// the params resolved from defaults (unknown enum values skip the check). Eligibility: for each
	// distinct environment of earlier runs of this revision, ReadEligibility of the scope key those
	// runs used.
	return RunOptions{}, errors.New("TODO(codex): Options")
}

// The handlers follow internal/changeskill/http.go: parse path ids (positive int64, else
// change_run.invalid_id; {step} the same), httpapi.ReadJSON bodies, reject NUL in strings, call the
// method, map errors with errors.Is to the codes on Register (ErrNotFound / pgx.ErrNoRows ->
// not_found; changeskill.ErrNotPublished -> not_published; ...), anything else httpapi.Fail.
// Messages are zh-CN. Mutations return the run as Get shows it to the user.

func (m *Module) optionsHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) startHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): status must be one of the Run* statuses or empty (invalid_status).
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) refreshHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) resumeHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) groupHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) cancelHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) rollbackHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) retryHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) resolveHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): outcome one of succeeded / failed / not_run; note 1..500 chars.
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}

func (m *Module) opHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex)
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_run.not_implemented", "尚未实现")
}
