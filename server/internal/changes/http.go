package changes

import (
	"net/http"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Register adds the change-record API. All routes are operator; closing is further limited to the
// creator or an admin (CloseRecord). Error codes use the "change." prefix.
//
//	POST /api/v1/changes             NewRecord  -> Record (201)
//	GET  /api/v1/changes?status=     -          -> {"items": []Record}
//	GET  /api/v1/changes/{id}        -          -> Detail
//	POST /api/v1/changes/{id}/close  Close      -> Record
//
// Linking a terminal window to a change happens in the existing POST /api/v1/terminal/requests,
// which gains an optional "change_id" field (the terminal module calls CanLink).
func (m *Module) Register(r *httpapi.Router) {
	r.Handle("POST /api/v1/changes", "operator", m.createHTTP)
	r.Handle("GET /api/v1/changes", "operator", m.listHTTP)
	r.Handle("GET /api/v1/changes/{id}", "operator", m.getHTTP)
	r.Handle("POST /api/v1/changes/{id}/close", "operator", m.closeHTTP)
}

func (m *Module) createHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {} // TODO(codex)
func (m *Module) listHTTP(w http.ResponseWriter, r *http.Request, user auth.User)   {} // TODO(codex)
func (m *Module) getHTTP(w http.ResponseWriter, r *http.Request, user auth.User)    {} // TODO(codex)
func (m *Module) closeHTTP(w http.ResponseWriter, r *http.Request, user auth.User)  {} // TODO(codex)
