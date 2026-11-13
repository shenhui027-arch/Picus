package edge

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/edgeproto"
)

// kubeServer is a TLS API server stand-in; its certificate is written to a CA file for the proxy.
func kubeServer(t *testing.T, handler http.HandlerFunc) (srv *httptest.Server, caFile, tokenFile string) {
	t.Helper()
	srv = httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	caFile = filepath.Join(dir, "ca.crt")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caFile, block, 0o600); err != nil {
		t.Fatal(err)
	}
	tokenFile = filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("sa-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, caFile, tokenFile
}

func kubeGet(t *testing.T, k *KubeProxy, p edgeproto.KubeGetParams) (edgeproto.KubeGetResult, error) {
	t.Helper()
	raw, _ := json.Marshal(p)
	out, err := k.Get(context.Background(), raw)
	if err != nil {
		return edgeproto.KubeGetResult{}, err
	}
	return out.(edgeproto.KubeGetResult), nil
}

func TestKubeProxyForwardsAllowedRequests(t *testing.T) {
	var seen atomic.Value
	srv, caFile, tokenFile := kubeServer(t, func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Method + " " + r.URL.RequestURI() + " " + r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"kind":"Status","code":403}`))
	})
	k, err := NewKubeProxy(srv.URL, tokenFile, caFile)
	if err != nil {
		t.Fatal(err)
	}
	res, err := kubeGet(t, k, edgeproto.KubeGetParams{Path: "/api/v1/namespaces/default/pods", Query: "limit=250"})
	if err != nil {
		t.Fatal(err)
	}
	if got := seen.Load(); got != "GET /api/v1/namespaces/default/pods?limit=250 Bearer sa-token" {
		t.Fatalf("server saw %q", got)
	}
	if res.Status != http.StatusForbidden || res.ContentType != "application/json" || res.Gzip || string(res.Body) != `{"kind":"Status","code":403}` {
		t.Fatalf("result %+v", res)
	}
}

func TestKubeProxyRefusesWithoutSending(t *testing.T) {
	var calls atomic.Int32
	srv, caFile, tokenFile := kubeServer(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	k, err := NewKubeProxy(srv.URL, tokenFile, caFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []edgeproto.KubeGetParams{
		{Path: "/api/v1/secrets"},
		{Path: "/api/v1/namespaces/default/configmaps"},
		{Path: "/api/v1/namespaces/default/pods/api-0/exec", Query: "command=sh"},
		{Path: "/api/v1/pods", Query: "watch=true"},
		{Path: "/api/v1/namespaces/default/pods/api-0/log", Query: "follow=true"},
		{Path: "/api/v1/namespaces/x/../../secrets"},
		{Path: "api/v1/pods"},
		{Path: "/api/v1/pods", Query: "limit=250&allowWatchBookmarks=true"},
		{Path: "/api/v1/pods", Accept: "application/vnd.kubernetes.protobuf"},
	} {
		_, err := kubeGet(t, k, p)
		if err == nil || err.Error() != edgeproto.KubeErrNotAllowed {
			t.Errorf("%+v: err = %v, want %s", p, err, edgeproto.KubeErrNotAllowed)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("%d refused requests reached the API server", n)
	}
}

// A pod spec as an API server writes it: env and envFrom in every kind of container.
const podWithEnv = `{"metadata":{"name":"api-0","managedFields":[{"manager":"kubectl"}]},
 "spec":{"containers":[{"name":"app","image":"app:1","env":[{"name":"DB_PASSWORD","value":"test-password"}],"envFrom":[{"secretRef":{"name":"db-creds"}}]}],
  "initContainers":[{"name":"init","env":[{"name":"INIT_TOKEN","value":"init-value"}]}],
  "ephemeralContainers":[{"name":"debug","env":[{"name":"DEBUG_KEY","value":"debug-value"}]}]},
 "status":{"phase":"Running"}}`

func TestKubeProxyRemovesEnvironment(t *testing.T) {
	answers := map[string]string{
		"/api/v1/pods": `{"kind":"PodList","metadata":{"continue":"next"},"items":[` + podWithEnv + `]}`,
		"/api/v1/namespaces/default/pods": `{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{"continue":"next"},
			"columnDefinitions":[{"name":"Name","type":"string"},{"name":"Status","type":"string"}],
			"rows":[{"cells":["api-0","CrashLoopBackOff"],"object":` + podWithEnv + `}]}`,
		"/apis/batch/v1/cronjobs": `{"kind":"CronJobList","items":[{"metadata":{"name":"nightly"},"spec":{"jobTemplate":{"spec":{"template":{"spec":
			{"containers":[{"name":"job","env":[{"name":"DB_PASSWORD","value":"test-password"}]}]}}}}}}]}`,
	}
	srv, caFile, tokenFile := kubeServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answers[r.URL.Path]))
	})
	k, err := NewKubeProxy(srv.URL, tokenFile, caFile)
	if err != nil {
		t.Fatal(err)
	}
	for path := range answers {
		p := edgeproto.KubeGetParams{Path: path, Query: "limit=250"}
		if strings.Contains(answers[path], "Table") {
			p.Query, p.Accept = "limit=250&includeObject=Object", edgeproto.KubeAcceptTable
		}
		res, err := kubeGet(t, k, p)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		body := string(res.Body)
		for _, leaked := range []string{"DB_PASSWORD", "test-password", "db-creds", "INIT_TOKEN", "init-value", "DEBUG_KEY", "debug-value", "managedFields"} {
			if strings.Contains(body, leaked) {
				t.Errorf("%s: answer still holds %q: %s", path, leaked, body)
			}
		}
		var parsed map[string]any
		if err := json.Unmarshal(res.Body, &parsed); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if strings.Contains(path, "pods") && !strings.Contains(body, `"continue":"next"`) {
			t.Errorf("%s: list metadata lost: %s", path, body)
		}
		if strings.Contains(answers[path], "Table") && !strings.Contains(body, `"cells":["api-0","CrashLoopBackOff"]`) {
			t.Errorf("%s: cells changed: %s", path, body)
		}
		if strings.Contains(path, "pods") && !strings.Contains(body, `"image":"app:1"`) {
			t.Errorf("%s: more than the environment was removed: %s", path, body)
		}
	}
}

func TestKubeProxyNotConfigured(t *testing.T) {
	raw, _ := json.Marshal(edgeproto.KubeGetParams{Path: "/api/v1/pods"})
	for _, k := range []*KubeProxy{{}, mustProxy(t, "")} {
		if _, err := k.Get(context.Background(), raw); err == nil || err.Error() != edgeproto.KubeErrNotConfigured {
			t.Errorf("err = %v, want %s", err, edgeproto.KubeErrNotConfigured)
		}
	}
	// The agent answers kube.get even without a proxy, so the server can tell "not configured" from an old Edge.
	a := &Agent{}
	a.defaults()
	fn, ok := a.methods[edgeproto.MethodKubeGet]
	if !ok {
		t.Fatal("kube.get is not registered")
	}
	if _, err := fn(context.Background(), raw); err == nil || !strings.HasPrefix(err.Error(), edgeproto.KubeErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
}

func mustProxy(t *testing.T, apiURL string) *KubeProxy {
	t.Helper()
	k, err := NewKubeProxy(apiURL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return k
}
