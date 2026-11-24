package devices_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// TestEnrollmentTokenUses: a multi-use token enrolls that many machines and no more, and the
// limits on uses and lifetime are enforced.
func TestEnrollmentTokenUses(t *testing.T) {
	e := setup(t, t.TempDir())
	for _, body := range []map[string]int{{"uses": 0}, {"uses": 1001}, {"ttl_hours": 2}, {"uses": 2, "ttl_hours": 721}} {
		if status, _ := e.do("POST", "/api/v1/devices/enrollment-tokens", e.adminCookie, body); status != http.StatusBadRequest {
			t.Errorf("%v: %d, want 400", body, status)
		}
	}
	status, resp := e.do("POST", "/api/v1/devices/enrollment-tokens", e.adminCookie, map[string]int{"uses": 2, "ttl_hours": 24})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, resp)
	}
	var out struct{ Token string }
	if err := json.Unmarshal(resp, &out); err != nil {
		t.Fatal(err)
	}
	token := out.Token
	want := []int{http.StatusCreated, http.StatusCreated, http.StatusUnauthorized}
	runtimes := []string{"host", "k8s", "host"}
	var enrolled []int64
	for i, w := range want {
		f := facts("shared-node")
		f.EdgeRuntime = runtimes[i]
		status, body := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: token, Facts: f})
		if status != w {
			t.Fatalf("enrollment %d: %d %s, want %d", i+1, status, body, w)
		}
		if status == http.StatusCreated {
			var enrollment edgeproto.EnrollResponse
			if err := json.Unmarshal(body, &enrollment); err != nil {
				t.Fatal(err)
			}
			enrolled = append(enrolled, enrollment.DeviceID)
		}
	}
	if n := e.count(`SELECT count(*) FROM devices`); n != 2 {
		t.Errorf("devices = %d, want 2", n)
	}
	if enrolled[0] == enrolled[1] {
		t.Fatal("same-named Edges share a device ID")
	}
	for i, id := range enrolled {
		host, err := e.mod.FindToolHost(t.Context(), "device:"+itoa(id), devices.ToolHostTarget{PreferHost: true})
		if err != nil || host.ID != id || host.EdgeRuntime != runtimes[i] || host.Online {
			t.Fatalf("ID lookup = %+v, %v, want device %d (%s, offline)", host, err, id, runtimes[i])
		}
	}
	if _, err := e.mod.FindToolHost(t.Context(), "shared-node", devices.ToolHostTarget{PreferHost: true}); !errors.Is(err, devices.ErrToolHostOffline) {
		t.Fatalf("lookup with both Edges offline: %v", err)
	}
}

// A token that leaked can be found and revoked: the list never shows the token itself, and a
// revoked token enrolls nobody.
func TestEnrollmentTokenRevoke(t *testing.T) {
	e := setup(t, t.TempDir())
	_, resp := e.do("POST", "/api/v1/devices/enrollment-tokens", e.adminCookie, map[string]int{"uses": 5, "ttl_hours": 24})
	var created struct {
		ID    int64
		Token string
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == 0 || created.Token == "" {
		t.Fatalf("create: %s", resp)
	}
	if status, _ := e.do("GET", "/api/v1/devices/enrollment-tokens", e.viewerCookie, nil); status != http.StatusForbidden {
		t.Errorf("viewer lists tokens: %d", status)
	}
	status, list := e.do("GET", "/api/v1/devices/enrollment-tokens", e.adminCookie, nil)
	if status != http.StatusOK || !strings.Contains(string(list), `"max_uses":5`) || strings.Contains(string(list), created.Token) {
		t.Errorf("list: %d %s", status, list)
	}
	path := "/api/v1/devices/enrollment-tokens/" + itoa(created.ID)
	if status, _ := e.do("DELETE", path, e.viewerCookie, nil); status != http.StatusForbidden {
		t.Errorf("viewer revokes: %d", status)
	}
	if status, body := e.do("DELETE", path, e.adminCookie, nil); status != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", status, body)
	}
	if status, _ := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: created.Token, Facts: facts("late-node")}); status != http.StatusUnauthorized {
		t.Errorf("enrollment with a revoked token: %d", status)
	}
	if status, _ := e.do("DELETE", path, e.adminCookie, nil); status != http.StatusNotFound {
		t.Errorf("second revoke: %d", status)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.enrollment_token.revoke'`); n != 1 {
		t.Errorf("revoke audit entries = %d", n)
	}
}

// The manifest is handed to signed-in administrators only, and what it installs comes from the
// platform's configuration: nothing in the request can name another image or server.
func TestDaemonSetManifestNeedsAdmin(t *testing.T) {
	e := setup(t, t.TempDir())
	const path = "/api/v1/devices/edge/daemonset.yaml?image=evil.example%2Fedge&server=https%3A%2F%2Fevil.example"
	for _, cookie := range []string{"", e.viewerCookie} {
		if status, _ := e.do("GET", path, cookie, nil); status != http.StatusUnauthorized && status != http.StatusForbidden {
			t.Errorf("cookie %q: %d", cookie, status)
		}
	}
	status, body := e.do("GET", path, e.adminCookie, nil)
	text := string(body)
	if status != http.StatusOK || strings.Contains(text, "evil.example") ||
		!strings.Contains(text, "registry.example.com/picus-edge:1.0") || !strings.Contains(text, "https://picus.example.com") {
		t.Errorf("manifest: %d %s", status, text)
	}
}
