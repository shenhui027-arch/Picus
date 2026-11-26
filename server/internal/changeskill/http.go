package changeskill

import (
	"net/http"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Register adds the change skill API. Error codes use the "change_skill." prefix.
//
//	POST /api/v1/changes/{id}/skill-drafts   ExtractRequest  -> Draft (201)          operator
//	GET  /api/v1/change-skills?status=&change_id=  -        -> {"items": []Summary} operator
//	GET  /api/v1/change-skills/{id}          -               -> Draft                operator
//	PUT  /api/v1/change-skills/{id}          UpdateRequest   -> Draft                operator (author)
//	POST /api/v1/change-skills/{id}/publish  PublishRequest  -> Draft                admin (not author)
//	POST /api/v1/change-skills/{id}/archive  ArchiveRequest  -> Draft                operator (admin, or author of a draft)
//
// Errors:
//
//	400 change_skill.invalid_id / invalid_status / invalid_body / invalid_text (NUL in a string)
//	404 change_skill.not_found, change_skill.change_not_found
//	409 change_skill.change_open        the change is not closed yet
//	409 change_skill.no_component       no catalog entry for the component
//	409 change_skill.no_model           no default chat model is configured
//	502 change_skill.proposal_failed    the model call failed or its answer could not be read
//	403 change_skill.edit_forbidden     not the author
//	403 change_skill.self_publish       the author tried to publish
//	403 change_skill.archive_forbidden  not admin, or not the author of a draft
//	409 change_skill.not_draft          published or archived already
//	409 change_skill.digest_changed     the draft changed since the reviewer loaded it
//	409 change_skill.name_taken         a skill of that name exists and is not from a change
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("POST /api/v1/changes/{id}/skill-drafts", "operator", m.extractHTTP)
	r.Handle("GET /api/v1/change-skills", "operator", m.listHTTP)
	r.Handle("GET /api/v1/change-skills/{id}", "operator", m.getHTTP)
	r.Handle("PUT /api/v1/change-skills/{id}", "operator", m.updateHTTP)
	r.Handle("POST /api/v1/change-skills/{id}/publish", "admin", m.publishHTTP)
	r.Handle("POST /api/v1/change-skills/{id}/archive", "operator", m.archiveHTTP)
}

// The handlers follow internal/changes/http.go: parse the path id (positive int64, else
// invalid_id), httpapi.ReadJSON the body, reject NUL in strings, call the method, map errors with
// errors.Is to the codes listed on Register (pgx.ErrNoRows -> not_found; for extract, a missing
// change -> change_not_found), anything else httpapi.Fail. Messages are zh-CN like the changes
// package. PUT reads the body as raw JSON {"plan": ...} and passes the plan bytes through
// DecodePlan, so unknown fields become findings instead of a 400.

func (m *Module) extractHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): implement as documented above; 201 with the Draft.
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_skill.not_implemented", "尚未实现")
}

func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	// TODO(codex): status "", draft, published, archived (else invalid_status); change_id optional
	// positive integer (else invalid_id). 200 {"items": [...]} (an empty array, never null).
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_skill.not_implemented", "尚未实现")
}

func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): implement as documented above.
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_skill.not_implemented", "尚未实现")
}

func (m *Module) updateHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): implement as documented above (body at most 256 KiB).
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_skill.not_implemented", "尚未实现")
}

func (m *Module) publishHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): digest required ("sha256:" + 64 hex, else invalid_body).
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_skill.not_implemented", "尚未实现")
}

func (m *Module) archiveHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	// TODO(codex): note optional, at most 2000 runes.
	httpapi.WriteErrorCode(w, http.StatusNotImplemented, "change_skill.not_implemented", "尚未实现")
}
