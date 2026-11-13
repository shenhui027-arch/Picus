package edge

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
)

// In-cluster defaults of the ServiceAccount files, used when the Edge runs as a pod.
const (
	DefaultKubeTokenFile = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	DefaultKubeCAFile    = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"

	kubeDeadline = 18 * time.Second // one forwarded request; shorter than the server's wait

	// kubeGzipAbove is the answer size from which the body travels gzip-compressed.
	kubeGzipAbove = 64 << 10
)

// KubeProxy forwards the platform's read-only requests to the one Kubernetes API server the
// machine's owner configured. The platform chooses neither the address nor the credentials: it
// sends a path and a query, and only those edgeproto.KubeReadable accepts are forwarded, always as
// GET. The zero value (no APIURL) answers every request with edgeproto.KubeErrNotConfigured.
type KubeProxy struct {
	// APIURL is the API server, "https://10.0.0.1:6443"; set from --kube-api.
	APIURL string
	// TokenFile holds the bearer token; it is read on every request, because a projected
	// ServiceAccount token is rotated. Empty or missing: no Authorization header is sent.
	TokenFile string
	// CAFile holds the PEM roots the API server's certificate must chain to. Empty or missing: the
	// system roots. Certificate verification is never switched off.
	CAFile string

	mu     sync.Mutex
	client *http.Client // built on first use
}

// NewKubeProxy checks apiURL (https:// or http:// with a host and no path, query or user; "" is
// allowed and means not configured) and returns the proxy. tokenFile and caFile are not read here.
func NewKubeProxy(apiURL, tokenFile, caFile string) (*KubeProxy, error) {
	apiURL = strings.TrimSpace(apiURL)
	if apiURL != "" {
		u, err := url.Parse(apiURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(apiURL, "#") {
			return nil, errors.New("--kube-api 需要是 https:// 开头、只含主机和端口的地址，如 https://10.0.0.1:6443")
		}
		apiURL = u.Scheme + "://" + u.Host
	}
	return &KubeProxy{APIURL: apiURL, TokenFile: tokenFile, CAFile: caFile}, nil
}

// httpClient returns the client, building it on first use. Redirects are never followed and the
// certificate is always verified, against CAFile when it exists.
func (k *KubeProxy) httpClient() (*http.Client, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.client != nil {
		return k.client, nil
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if k.CAFile != "" {
		pem, err := os.ReadFile(k.CAFile)
		switch {
		case err == nil:
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, errors.New(edgeproto.KubeErrUnreachable + ": CA 文件里没有有效的 PEM 证书")
			}
			tlsConfig.RootCAs = pool
		case errors.Is(err, os.ErrNotExist):
			// the system roots
		default:
			return nil, errors.New(edgeproto.KubeErrUnreachable + ": 读取 CA 文件失败")
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // the owner named the one address to reach
	transport.TLSClientConfig = tlsConfig
	k.client = &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return k.client, nil
}

// token reads the bearer token; a missing or unreadable file means none.
func (k *KubeProxy) token() string {
	if k.TokenFile == "" {
		return ""
	}
	raw, err := os.ReadFile(k.TokenFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// Get answers edgeproto.MethodKubeGet. It decodes edgeproto.KubeGetParams, refuses what
// KubeReadable does not accept (the path must be absolute and clean; the query is parsed with
// url.ParseQuery) with the error edgeproto.KubeErrNotAllowed, sends one GET to APIURL + path
// (Accept from the params, default application/json; Authorization: Bearer <token file>; redirects
// are not followed) under kubeDeadline, reads at most edgeproto.KubeMaxBody of the answer, gzips it
// when it is larger than 64 KiB, and returns an edgeproto.KubeGetResult. An answer still larger
// than edgeproto.KubeMaxFrameBody is the error KubeErrTooLarge; a request that got no answer is
// KubeErrUnreachable + ": " + the error text without the URL. Error texts never contain the token.
func (k *KubeProxy) Get(ctx context.Context, raw json.RawMessage) (any, error) {
	if k == nil || k.APIURL == "" {
		return nil, errors.New(edgeproto.KubeErrNotConfigured)
	}
	var p edgeproto.KubeGetParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	notAllowed := errors.New(edgeproto.KubeErrNotAllowed)
	if !strings.HasPrefix(p.Path, "/") || path.Clean(p.Path) != p.Path {
		return nil, notAllowed
	}
	query, err := url.ParseQuery(p.Query)
	if err != nil || !edgeproto.KubeReadable(p.Path, query) {
		return nil, notAllowed
	}
	target, err := url.Parse(k.APIURL)
	if err != nil {
		return nil, errors.New(edgeproto.KubeErrNotConfigured)
	}
	// Setting Path (not concatenating strings) escapes whatever a name holds, so nothing in it can
	// become a query or another path.
	target.Path = p.Path
	target.RawQuery = query.Encode()

	client, err := k.httpClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, kubeDeadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, notAllowed
	}
	accept := p.Accept
	if accept == "" {
		accept = "application/json"
	}
	req.Header.Set("Accept", accept)
	if token := k.token(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(edgeproto.KubeErrUnreachable + ": " + withoutURL(err).Error())
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, edgeproto.KubeMaxBody+1))
	if err != nil {
		return nil, errors.New(edgeproto.KubeErrUnreachable + ": " + withoutURL(err).Error())
	}
	if len(body) > edgeproto.KubeMaxBody {
		return nil, errors.New(edgeproto.KubeErrTooLarge)
	}
	result := edgeproto.KubeGetResult{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Body: body}
	if len(body) > kubeGzipAbove {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(body); err != nil {
			return nil, errors.New(edgeproto.KubeErrTooLarge)
		}
		if err := zw.Close(); err != nil {
			return nil, errors.New(edgeproto.KubeErrTooLarge)
		}
		result.Body, result.Gzip = buf.Bytes(), true
	}
	if len(result.Body) > edgeproto.KubeMaxFrameBody {
		return nil, errors.New(edgeproto.KubeErrTooLarge)
	}
	return result, nil
}
