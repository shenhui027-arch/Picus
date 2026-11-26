package changeskill

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"picus/internal/auth"
)

// The handlers map each refusal to its documented code (Register).
func TestHTTPErrorCodes(t *testing.T) {
	t.Skip("TODO(codex)")
	f := newFixture(t)
	m := f.module(fakeModels{restartPlan()}, Options{})
	draft, err := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(handler func(http.ResponseWriter, *http.Request, auth.User), user auth.User, method, body string, id int64) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("id", strconv.FormatInt(id, 10))
		w := httptest.NewRecorder()
		handler(w, r, user)
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Code
	}
	digest := `{"digest":"` + draft.ContentDigest + `"}`
	for _, tc := range []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request, auth.User)
		user    auth.User
		method  string
		body    string
		id      int64
		status  int
		code    string
	}{
		{"extract open change", m.extractHTTP, f.author, "POST", `{}`, f.openChangeID, 409, "change_skill.change_open"},
		{"extract missing change", m.extractHTTP, f.author, "POST", `{}`, f.changeID + 1000, 404, "change_skill.change_not_found"},
		{"extract unknown component", m.extractHTTP, f.author, "POST", `{"component":"oracle"}`, f.changeID, 409, "change_skill.no_component"},
		{"bad id", m.getHTTP, f.author, "GET", ``, 0, 400, "change_skill.invalid_id"},
		{"missing", m.getHTTP, f.author, "GET", ``, draft.ID + 1000, 404, "change_skill.not_found"},
		{"edit by another", m.updateHTTP, f.admin, "PUT", `{"plan":{}}`, draft.ID, 403, "change_skill.edit_forbidden"},
		{"self publish", m.publishHTTP, f.author, "POST", digest, draft.ID, 403, "change_skill.self_publish"},
		{"stale digest", m.publishHTTP, f.admin, "POST", `{"digest":"sha256:` + strings.Repeat("0", 64) + `"}`, draft.ID, 409, "change_skill.digest_changed"},
		{"malformed digest", m.publishHTTP, f.admin, "POST", `{"digest":"x"}`, draft.ID, 400, "change_skill.invalid_body"},
		{"archive by another operator", m.archiveHTTP, f.operator, "POST", `{}`, draft.ID, 403, "change_skill.archive_forbidden"},
		{"publish", m.publishHTTP, f.admin, "POST", digest, draft.ID, 200, ""},
		{"publish again", m.publishHTTP, f.admin, "POST", digest, draft.ID, 409, "change_skill.not_draft"},
	} {
		if status, code := call(tc.handler, tc.user, tc.method, tc.body, tc.id); status != tc.status || code != tc.code {
			t.Errorf("%s: %d %q, want %d %q", tc.name, status, code, tc.status, tc.code)
		}
	}
	// PUT with a script field is saved as a non-executable draft with a finding, not a 400.
	other, _ := m.Extract(f.ctx, f.author, f.changeID, ExtractRequest{})
	plan, _ := json.Marshal(other.Plan)
	body := `{"plan":` + strings.Replace(string(plan), `"steps":[{`, `"steps":[{"script":"id",`, 1) + `}`
	if status, _ := call(m.updateHTTP, f.author, "PUT", body, other.ID); status != 200 {
		t.Fatalf("update with script: %d", status)
	}
	if view, _ := m.Get(f.ctx, f.author, other.ID); view.Executable {
		t.Error("a plan with a script field is executable")
	}
}
