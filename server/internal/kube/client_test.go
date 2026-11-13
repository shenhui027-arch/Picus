package kube

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type countingTransport struct{ calls int }

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
}

func TestReadOnlyRefusesAnythingButGet(t *testing.T) {
	next := &countingTransport{}
	rt := readOnly{next: next}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, "CONNECT"} {
		req, _ := http.NewRequest(method, "https://k8s.example:6443/api/v1/namespaces/default/pods", nil)
		if _, err := rt.RoundTrip(req); !errors.Is(err, errWrite) {
			t.Errorf("%s: err = %v, want errWrite", method, err)
		}
	}
	if next.calls != 0 {
		t.Fatalf("%d refused requests reached the transport", next.calls)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://k8s.example:6443/api/v1/pods", nil)
	if _, err := rt.RoundTrip(req); err != nil || next.calls != 1 {
		t.Fatalf("GET: err = %v, calls = %d", err, next.calls)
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
