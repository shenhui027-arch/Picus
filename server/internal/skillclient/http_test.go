package skillclient

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/skilltool"
)

func testTarget(component, address string) *Target {
	info, _ := skilltool.LookupComponent(component)
	addresses := strings.Split(address, ",")
	return &Target{Component: component, Info: info, Endpoints: addresses, Timeout: 10 * time.Second,
		Dialer: NewDialer(addresses, 5*time.Second, defaultReadBudget)}
}

func TestHTTPDriver(t *testing.T) {
	for _, tc := range []struct {
		name, path, user, password, auth, want string
		kind                                   Kind
	}{
		{"array and bearer", "/pd/api/v1/stores", "", "test-token", "Bearer test-token", "{\"x\":1}\n{\"x\":2}\n", ""},
		{"basic", "/pd/api/v1/health", "test", "test-pass", "Basic " + base64.StdEncoding.EncodeToString([]byte("test:test-pass")), "{\"health\":true}\n", ""},
		{"unauthorized", "/pd/api/v1/leader", "", "test-token", "Bearer test-token", "", KindAuth},
		{"redirect", "/pd/api/v1/members", "", "", "", "", KindServer},
		{"forbidden path", "/pd/api/v1/admin", "", "", "", "", KindConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != tc.path || r.Header.Get("Authorization") != tc.auth ||
					r.Header.Get("Accept") != "application/json" || r.UserAgent() != "picus-edge" {
					t.Error("unexpected HTTP method, path, or headers")
				}
				switch r.URL.Path {
				case "/pd/api/v1/stores":
					_, _ = io.WriteString(w, "[ {\"x\": 1}, {\"x\": 2} ]")
				case "/pd/api/v1/health":
					_, _ = io.WriteString(w, " { \"health\": true } ")
				case "/pd/api/v1/leader":
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = fmt.Fprint(w, r.Header.Get("Authorization"))
				case "/pd/api/v1/members":
					http.Redirect(w, r, "/pd/api/v1/stores", http.StatusFound)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			target := testTarget("tidb-pd", server.Listener.Addr().String())
			target.Username, target.Password = tc.user, tc.password
			var out strings.Builder
			request := skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: tc.path}}
			var err error
			if v := skilltool.CheckRequest(target.Component, request); v != nil {
				err = Errorf(KindConfig, "%s", v.Reason)
			} else {
				err = (httpDriver{}).Run(ctx, target, Call{Request: request}, &out)
			}
			if tc.kind != "" {
				requireKind(t, err, tc.kind)
				if tc.password != "" && strings.Contains(err.Error(), tc.password) {
					t.Fatal("HTTP diagnostic disclosed the credential")
				}
			} else if err != nil || out.String() != tc.want {
				t.Fatalf("output %q, error %v", out.String(), err)
			}
			wantCalls := 1
			if tc.kind == KindConfig {
				wantCalls = 0
			}
			if int(count.Load()) != wantCalls {
				t.Errorf("received %d requests, want %d", count.Load(), wantCalls)
			}
		})
	}
}

func TestHTTPProbeVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pd/api/v1/version" {
			t.Errorf("unexpected probe path %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, "{\"version\":\"8.5.0\"}")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	target := testTarget("tidb-pd", server.Listener.Addr().String())
	label, err := (httpDriver{}).Probe(ctx, target)
	if err != nil || label != "GET /pd/api/v1/version 返回 200（版本 8.5.0）" {
		t.Fatalf("probe %q: %v", label, err)
	}
	if target.ProbedVersion() != "8.5.0" {
		t.Fatalf("probed version: %q", target.ProbedVersion())
	}
	if raw, err := (httpDriver{}).Version(ctx, target); err != nil || raw != "8.5.0" {
		t.Fatalf("raw version: %q, %v", raw, err)
	}
}

