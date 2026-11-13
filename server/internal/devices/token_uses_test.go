package devices_test

import (
	"encoding/json"
	"net/http"
	"testing"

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
	for i, w := range want {
		if status, body := e.do("POST", "/api/v1/devices/enroll", "", edgeproto.EnrollRequest{Token: token, Facts: facts("node-" + itoa(int64(i)))}); status != w {
			t.Errorf("enrollment %d: %d %s, want %d", i+1, status, body, w)
		}
	}
	if n := e.count(`SELECT count(*) FROM devices`); n != 2 {
		t.Errorf("devices = %d, want 2", n)
	}
}
