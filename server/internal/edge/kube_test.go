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
