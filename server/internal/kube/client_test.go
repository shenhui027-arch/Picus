package kube

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

type countingTransport struct{ calls int }

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
}

func TestReadOnlyRefusesAnythingButGet(t *testing.T) {
	next := &countingTransport{}
	rt := readOnly{host: "k8s.example:6443", next: next}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, "CONNECT"} {
		req, _ := http.NewRequest(method, "https://k8s.example:6443/api/v1/namespaces/default/pods", nil)
		if _, err := rt.RoundTrip(req); !errors.Is(err, errWrite) {
			t.Errorf("%s: err = %v, want errWrite", method, err)
		}
	}
	if next.calls != 0 {
		t.Fatalf("%d refused requests reached the transport", next.calls)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://K8s.example:6443/api/v1/pods", nil)
	if _, err := rt.RoundTrip(req); err != nil || next.calls != 1 {
		t.Fatalf("GET: err = %v, calls = %d", err, next.calls)
	}
	for _, other := range []string{"https://k8s.example/api/v1/pods", "https://evil.example:6443/api/v1/pods"} {
		req, _ := http.NewRequest(http.MethodGet, other, nil)
		if _, err := rt.RoundTrip(req); !errors.Is(err, errOtherHost) {
			t.Errorf("%s: err = %v, want errOtherHost", other, err)
		}
	}
	if next.calls != 1 {
		t.Fatalf("a request for another host reached the transport")
	}
}

// A direct cluster's client must not follow a redirect: client-go's bearer RoundTripper would put
// the token on the request to wherever the redirect points.
func TestDirectClientDoesNotFollowRedirects(t *testing.T) {
	var elsewhere atomic.Int32
	var leaked atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		leaked.Store(r.Header.Get("Authorization"))
	}))
	defer other.Close()
	var sawToken atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawToken.Store(r.Header.Get("Authorization") == "Bearer test-token")
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer api.Close()

	c, err := (&Module{}).build(row{Mode: "direct", APIURL: api.URL}, credentials{Token: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.set.CoreV1().Pods("").List(context.Background(), metav1.ListOptions{Limit: 1})
	if err == nil {
		t.Fatal("a redirect was taken for an answer")
	}
	if !sawToken.Load() {
		t.Fatal("the API server did not get the token")
	}
	if n := elsewhere.Load(); n != 0 {
		t.Fatalf("the redirect was followed %d times (Authorization %q)", n, leaked.Load())
	}
	if got := reasonOf(err, resPods); got.Code != "not_kubernetes" {
		t.Fatalf("reason %+v", got)
	}
}

// A direct cluster's answer is cut off at the same size the Edge tunnel carries, whatever it is for.
func TestDirectAnswerOverTheBodyLimitIsTooLarge(t *testing.T) {
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"PodList","apiVersion":"v1","items":[],"padding":"`))
		for i := 0; i <= edgeproto.KubeMaxBody>>20; i++ {
			if _, err := w.Write(chunk); err != nil {
				return // the client hung up at the limit
			}
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	defer api.Close()

	c, err := (&Module{}).build(row{Mode: "direct", APIURL: api.URL}, credentials{Token: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.set.CoreV1().Pods("").List(ctx, metav1.ListOptions{Limit: 1}); reasonOf(err, resPods).Code != "too_large" {
		t.Errorf("list: %v", err)
	}
	if _, err := c.set.CoreV1().Pods("ns").GetLogs("p", &corev1.PodLogOptions{}).Do(ctx).Raw(); reasonOf(err, resPods).Code != "too_large" {
		t.Errorf("logs: %v", err)
	}
	if _, err := c.set.Discovery().ServerVersion(); reasonOf(err, "").Code != "too_large" {
		t.Errorf("version: %v", err)
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// kubeconfig builds a one-context kubeconfig; cluster and user are the indented fields of each.
func kubeconfig(cluster, user string) string {
	return `apiVersion: v1
kind: Config
current-context: lab
clusters:
- name: lab
  cluster:
    server: https://10.0.0.1:6443/
` + cluster + `
users:
- name: reader
  user:
` + user + `
contexts:
- name: lab
  context:
    cluster: lab
    user: reader
`
}

func reasonCode(err error) string {
	var r *Reason
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func TestParseKubeconfigAcceptsInlineCredentials(t *testing.T) {
	apiURL, creds, err := parseKubeconfig(kubeconfig(
		"    certificate-authority-data: "+b64("CA PEM"),
		"    token: secret-token"), "")
	if err != nil {
		t.Fatal(err)
	}
	if apiURL != "https://10.0.0.1:6443" || creds.Token != "secret-token" || string(creds.CA) != "CA PEM" || creds.Insecure {
		t.Fatalf("got %q %+v", apiURL, creds)
	}

	_, creds, err = parseKubeconfig(kubeconfig(
		"    insecure-skip-tls-verify: true",
		"    client-certificate-data: "+b64("CERT")+"\n    client-key-data: "+b64("KEY")), "lab")
	if err != nil {
		t.Fatal(err)
	}
	if string(creds.ClientCert) != "CERT" || string(creds.ClientKey) != "KEY" || !creds.Insecure || creds.Token != "" {
		t.Fatalf("got %+v", creds)
	}
}

func TestParseKubeconfigRefusesWhatWouldRunOrRead(t *testing.T) {
	cases := []struct {
		name, cluster, user, want string
	}{
		{"exec", "", "    exec:\n      apiVersion: client.authentication.k8s.io/v1\n      command: aws\n      args: [eks, get-token]", "kubeconfig_exec"},
		{"auth provider", "", "    auth-provider:\n      name: oidc", "kubeconfig_exec"},
		{"ca file", "    certificate-authority: /etc/k8s/ca.crt", "    token: t", "kubeconfig_file"},
		{"client cert file", "", "    client-certificate: /root/.kube/me.crt\n    client-key: /root/.kube/me.key", "kubeconfig_file"},
		{"token file", "", "    tokenFile: /var/run/token", "kubeconfig_file"},
		{"proxy", "    proxy-url: http://proxy.internal:3128", "    token: t", "kubeconfig_proxy"},
		{"basic", "", "    username: admin\n    password: secret", "kubeconfig_basic"},
		{"impersonation", "", "    token: t\n    as: system:admin", "kubeconfig_impersonation"},
		{"impersonated groups", "", "    token: t\n    as-groups: [system:masters]", "kubeconfig_impersonation"},
		{"no auth", "", "    {}", "kubeconfig_no_auth"},
	}
	for _, c := range cases {
		_, _, err := parseKubeconfig(kubeconfig(c.cluster, c.user), "")
		if got := reasonCode(err); got != c.want {
			t.Errorf("%s: code %q (err %v), want %q", c.name, got, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: error text carries a credential: %v", c.name, err)
		}
	}
	if _, _, err := parseKubeconfig(kubeconfig("", "    token: t"), "other"); reasonCode(err) != "kubeconfig_invalid" {
		t.Errorf("missing context: %v", err)
	}
}

func TestDirectClientBlocksSSRFAndIgnoresHTTPProxy(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")

	var apiHits atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"PodList","apiVersion":"v1","items":[]}`))
	}))
	defer api.Close()

	c, err := (&Module{}).build(row{Mode: "direct", APIURL: api.URL}, credentials{Token: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.set.CoreV1().Pods("").List(context.Background(), metav1.ListOptions{Limit: 1}); err != nil {
		t.Fatalf("direct list failed: %v", err)
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("direct client used HTTP_PROXY %d times", proxyHits.Load())
	}
	if apiHits.Load() != 1 {
		t.Fatalf("expected 1 direct hit, got %d", apiHits.Load())
	}

	for _, blocked := range []string{
		"http://169.254.169.254:6443",
		"http://100.100.100.200:6443",
		"http://0.0.0.0:6443",
	} {
		bc, err := (&Module{}).build(row{Mode: "direct", APIURL: blocked}, credentials{Token: "test-token"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = bc.set.CoreV1().Pods("").List(context.Background(), metav1.ListOptions{Limit: 1})
		if !errors.Is(err, httpapi.ErrBlockedDial) {
			t.Errorf("%s: err = %v, want httpapi.ErrBlockedDial", blocked, err)
		}
		if got := reasonOf(err, resPods); got == nil || got.Code != "unreachable" {
			t.Errorf("%s: reason = %+v, want unreachable", blocked, got)
		}
	}
}

func TestCacheCapsEntriesAndModuleStopCancelsBackgroundWork(t *testing.T) {
	c := newCache()
	c.maxEntries = 2
	for i := int64(1); i <= 4; i++ {
		key := cacheKey{cluster: i, resource: resPods}
		_, err := cached(context.Background(), c, key, func(context.Context) (listing[int], error) {
			return listing[int]{items: []int{int(i)}, at: time.Now()}, nil
		})
		if err != nil {
			t.Fatalf("key %d: %v", i, err)
		}
		time.Sleep(time.Millisecond)
	}
	c.mu.Lock()
	size := len(c.entries)
	c.mu.Unlock()
	if size > 2 {
		t.Fatalf("cache grew to %d entries, want <= 2", size)
	}

	m := New(nil, nil, nil, nil)
	started := make(chan struct{})
	cancelled := make(chan struct{})
	go func() {
		_, _ = cached(context.Background(), m.cache, cacheKey{cluster: 99, resource: resNodes}, func(ctx context.Context) (listing[int], error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return listing[int]{}, ctx.Err()
		})
	}()
	<-started

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	m.Stop(stopCtx)
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("background cache fetch was not cancelled by Module.Stop")
	}

	// New background fetches are rejected after Stop.
	_, err := cached(context.Background(), m.cache, cacheKey{cluster: 100, resource: resNodes}, func(context.Context) (listing[int], error) {
		return listing[int]{}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("after Stop: err = %v, want context.Canceled", err)
	}
}
