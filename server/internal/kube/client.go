package kube

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

// errWrite is what readOnly answers anything but a GET with. It never happens: it is the proof
// that this module cannot change a cluster.
var errWrite = errors.New("kube: only GET requests are allowed")

// errOtherHost is what readOnly answers a request for another host with: the credentials of a
// cluster go to its own address only.
var errOtherHost = errors.New("kube: request for another host refused")

// readOnly is the transport every cluster client is built on: it passes GET requests for host to
// next and refuses every other method, and every other host, without sending anything. client-go
// applies WrapTransport innermost (transport.HTTPWrappersForConfig), so readOnly sees the request
// after the bearer token was added and is the last check before the wire.
type readOnly struct {
	host string // canonicalHost of the cluster's address
	next http.RoundTripper
}

func (t readOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet {
		return nil, errWrite
	}
	if req.URL == nil || canonicalHost(req.URL) != t.host {
		return nil, errOtherHost
	}
	return t.next.RoundTrip(req)
}

// bodyLimit caps what a direct cluster's answer may put in memory at the Edge's limit.
type bodyLimit struct{ next http.RoundTripper }

func (t bodyLimit) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > edgeproto.KubeMaxBody {
		resp.Body.Close()
		return nil, newReason("too_large", nil)
	}
	resp.Body = &limitedBody{ReadCloser: resp.Body}
	return resp, nil
}

type limitedBody struct {
	io.ReadCloser
	read int
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.read += n; b.read > edgeproto.KubeMaxBody {
		b.ReadCloser.Close()
		return 0, newReason("too_large", nil)
	}
	return n, err
}

// canonicalHost is u's host in lower case with its port, the scheme's default when it has none:
// "k8s.example:443" for https://K8s.example.
func canonicalHost(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// noRedirect is the CheckRedirect of every cluster's http.Client: a 3xx is returned as it is (and
// client-go turns it into an error). client-go v0.33 sets no CheckRedirect of its own
// (rest.HTTPClientFor builds a plain http.Client), so net/http would follow up to ten redirects,
// and the bearer RoundTripper (transport.bearerAuthRoundTripper) puts Authorization back on every
// request, the redirected one to another host included, after net/http stripped it. readOnly's host
// check would stop such a request too; this keeps it from being made at all.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// credentials is what a direct cluster's client authenticates with. It is stored sealed
// (sealPurpose) as JSON; it is never logged and never returned by an API.
type credentials struct {
	Token      string `json:"token,omitempty"`
	CA         []byte `json:"ca,omitempty"`          // PEM; empty: the system roots
	ClientCert []byte `json:"client_cert,omitempty"` // PEM
	ClientKey  []byte `json:"client_key,omitempty"`  // PEM
	Insecure   bool   `json:"insecure,omitempty"`    // the kubeconfig said insecure-skip-tls-verify
}

// newReason builds a *Reason; params may be nil.
func newReason(code string, params map[string]any) *Reason {
	return &Reason{Code: code, Params: params}
}

// parseKubeconfig reads the cluster address and credentials of one context (contextName, or
// current-context when it is "") out of a kubeconfig. Only what is written inline is accepted:
// certificate-authority-data, client-certificate-data, client-key-data, token, and
// insecure-skip-tls-verify. A kubeconfig that would make the platform run a program or read its
// own disk is refused with a *Reason: an exec plugin or auth-provider ("kubeconfig_exec"), a
// reference to a file (certificate-authority, client-certificate, client-key, tokenFile:
// "kubeconfig_file"), a proxy-url ("kubeconfig_proxy"), username/password basic auth
// ("kubeconfig_basic"), impersonation (as, as-uid, as-groups, as-user-extra:
// "kubeconfig_impersonation"; the platform would read as somebody else). Other failures:
// "kubeconfig_invalid" (not parseable, or the context, cluster or user it names is missing),
// "kubeconfig_no_auth" (neither token nor client certificate). The server address goes through cleanAPIURL.
//
// Use k8s.io/client-go/tools/clientcmd (clientcmd.Load) to parse, and inspect the api.Config
// yourself; do not build a rest.Config from it with clientcmd, which would honour exec plugins.
func parseKubeconfig(raw, contextName string) (apiURL string, creds credentials, err error) {
	invalid := newReason("kubeconfig_invalid", nil)
	cfg, err := clientcmd.Load([]byte(raw))
	if err != nil || cfg == nil {
		return "", credentials{}, invalid
	}
	name := strings.TrimSpace(contextName)
	if name == "" {
		name = cfg.CurrentContext
	}
	kctx := cfg.Contexts[name]
	if name == "" || kctx == nil {
		return "", credentials{}, invalid
	}
	cluster := cfg.Clusters[kctx.Cluster]
	user := cfg.AuthInfos[kctx.AuthInfo]
	if cluster == nil || user == nil {
		return "", credentials{}, invalid
	}
	switch {
	case user.Exec != nil || user.AuthProvider != nil:
		return "", credentials{}, newReason("kubeconfig_exec", nil)
	case cluster.CertificateAuthority != "" || user.ClientCertificate != "" || user.ClientKey != "" || user.TokenFile != "":
		return "", credentials{}, newReason("kubeconfig_file", nil)
	case cluster.ProxyURL != "":
		return "", credentials{}, newReason("kubeconfig_proxy", nil)
	case user.Username != "" || user.Password != "":
		return "", credentials{}, newReason("kubeconfig_basic", nil)
	case user.Impersonate != "" || user.ImpersonateUID != "" || len(user.ImpersonateGroups) > 0 || len(user.ImpersonateUserExtra) > 0:
		return "", credentials{}, newReason("kubeconfig_impersonation", nil)
	}
	apiURL, err = cleanAPIURL(cluster.Server)
	if err != nil {
		return "", credentials{}, err
	}
	creds = credentials{
		Token:    strings.TrimSpace(user.Token),
		Insecure: cluster.InsecureSkipTLSVerify,
	}
	if len(cluster.CertificateAuthorityData) > 0 {
		creds.CA = cluster.CertificateAuthorityData
	}
	if len(user.ClientCertificateData) > 0 && len(user.ClientKeyData) > 0 {
		creds.ClientCert, creds.ClientKey = user.ClientCertificateData, user.ClientKeyData
	}
	if creds.Token == "" && creds.ClientCert == nil {
		return "", credentials{}, newReason("kubeconfig_no_auth", nil)
	}
	return apiURL, creds, nil
}

// cleanAPIURL accepts an https:// (or http://, for a lab) address with a host and nothing else
// (no user, query or fragment), and returns it without a trailing slash. Otherwise a *Reason
// "invalid_url".
func cleanAPIURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if raw == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", newReason("invalid_url", nil)
	}
	return strings.TrimRight(raw, "/"), nil
}

// clients keeps one clientset per cluster, rebuilt when the cluster's row changes (updated_at).
type clients struct {
	m  *Module
	mu sync.Mutex
	// byID caches by cluster id; an entry whose updatedAt differs from the row's is replaced.
	byID map[int64]*clusterClient

	slotsMu sync.Mutex
	// edgeSlots bounds the requests in flight through one Edge, by device id: every cluster behind
	// that Edge (and every draft tested through it) shares the same edgeParallel slots.
	edgeSlots map[int64]chan struct{}
}

// clusterClient is the way to one cluster.
type clusterClient struct {
	row row
	set kubernetes.Interface
	// slots bounds the requests in flight: the Edge's shared slots for an edge cluster, nil
	// (unbounded) for a direct one.
	slots chan struct{}
}

func newClients(m *Module) *clients {
	return &clients{m: m, byID: map[int64]*clusterClient{}, edgeSlots: map[int64]chan struct{}{}}
}

// slotsOf returns the slots of the Edge on deviceID, made on first use.
func (c *clients) slotsOf(deviceID int64) chan struct{} {
	c.slotsMu.Lock()
	defer c.slotsMu.Unlock()
	slots := c.edgeSlots[deviceID]
	if slots == nil {
		slots = make(chan struct{}, edgeParallel)
		c.edgeSlots[deviceID] = slots
	}
	return slots
}

// forget drops the cached client of a cluster (after an update or delete).
func (c *clients) forget(id int64) {
	c.mu.Lock()
	delete(c.byID, id)
	c.mu.Unlock()
}

// of returns the client of the cluster in r, building it when there is none for this version of
// the row. Errors are *Reason ("secret_unreadable", "failed").
func (c *clients) of(r row) (*clusterClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cached := c.byID[r.ID]
	if cached == nil || !cached.row.UpdatedAt.Equal(r.UpdatedAt) {
		var creds credentials
		if r.Mode == "direct" {
			var err error
			if creds, err = c.m.openCredentials(r.Credentials); err != nil {
				return nil, err
			}
		}
		built, err := c.m.build(r, creds)
		if err != nil {
			return nil, err
		}
		c.byID[r.ID] = built
		cached = built
	}
	// The client is shared; the row (last test, version) is the caller's, which may be newer.
	out := *cached
	out.row = r
	return &out, nil
}

// openCredentials opens the sealed credentials of a direct cluster; failure is "secret_unreadable".
func (m *Module) openCredentials(sealed []byte) (credentials, error) {
	var creds credentials
	if len(sealed) == 0 {
		return creds, newReason("secret_unreadable", nil)
	}
	plain, err := m.box.Open(sealPurpose, sealed)
	if err != nil || json.Unmarshal(plain, &creds) != nil {
		return credentials{}, newReason("secret_unreadable", nil)
	}
	return creds, nil
}

// build makes the client of a cluster that is not necessarily saved (the settings form tests a
// draft before saving it):
//
//   - direct: rest.Config{Host: r.APIURL, BearerToken, TLSClientConfig from creds (CAData,
//     CertData, KeyData, Insecure), Timeout: requestTimeout, WrapTransport: readOnly{bodyLimit}}; QPS 20, Burst 40.
//   - edge: rest.Config{Host: "http://edge.invalid", Transport: readOnly{edgeTransport{...}}}
//     and the Edge's shared slots (clients.slotsOf).
//
// Either way readOnly only lets GETs to the configured host through, and the http.Client never
// follows a redirect (noRedirect). The content type stays JSON (the Edge allowlist and gzip are
// built for it). Both paths cap each answer at edgeproto.KubeMaxBody.
func (m *Module) build(r row, creds credentials) (*clusterClient, error) {
	cfg := &rest.Config{
		QPS:     20,
		Burst:   40,
		Timeout: requestTimeout,
		ContentConfig: rest.ContentConfig{
			ContentType:        runtime.ContentTypeJSON,
			AcceptContentTypes: runtime.ContentTypeJSON,
		},
	}
	out := &clusterClient{row: r}
	switch r.Mode {
	case "direct":
		cfg.Host = r.APIURL
		host, err := hostOf(r.APIURL)
		if err != nil {
			return nil, err
		}
		// An address nobody answers fails in dialTimeout, not after the whole requestTimeout.
		// SafeDialControl blocks link-local, unspecified and cloud metadata endpoints at socket creation,
		// and a no-op Proxy function prevents client-go from falling back to HTTP_PROXY/HTTPS_PROXY
		// (client-go treats a nil rest.Config.Proxy as http.ProxyFromEnvironment).
		dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second, Control: httpapi.SafeDialControl}
		cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			if h, _, splitErr := net.SplitHostPort(address); splitErr == nil {
				if addr, parseErr := netip.ParseAddr(h); parseErr == nil {
					if checkErr := httpapi.CheckDialAddr(net.IP(addr.AsSlice())); checkErr != nil {
						return nil, checkErr
					}
				}
			}
			return dialer.DialContext(ctx, network, address)
		}
		cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
		cfg.BearerToken = creds.Token
		cfg.TLSClientConfig = rest.TLSClientConfig{
			Insecure: creds.Insecure,
			CertData: creds.ClientCert,
			KeyData:  creds.ClientKey,
		}
		if !creds.Insecure {
			// client-go refuses roots together with insecure; insecure needs none.
			cfg.TLSClientConfig.CAData = creds.CA
		}
		cfg.WrapTransport = func(next http.RoundTripper) http.RoundTripper {
			return readOnly{host: host, next: bodyLimit{next}}
		}
	case "edge":
		if r.DeviceID == nil {
			return nil, newReason("failed", map[string]any{"detail": "no device"})
		}
		cfg.Host = "http://edge.invalid"
		host, _ := hostOf(cfg.Host)
		cfg.Transport = readOnly{host: host, next: edgeTransport{devices: m.devices, deviceID: *r.DeviceID}}
		out.slots = m.clients.slotsOf(*r.DeviceID)
	default:
		return nil, newReason("failed", map[string]any{"detail": "unknown mode"})
	}
	// What kubernetes.NewForConfig does, with the redirect policy set on the shared http.Client.
	cfg.UserAgent = rest.DefaultKubernetesUserAgent()
	httpClient, err := rest.HTTPClientFor(cfg)
	if err != nil {
		// The text can name the address but never the credentials.
		return nil, newReason("failed", map[string]any{"detail": cut(err.Error())})
	}
	client := *httpClient // never change http.DefaultClient, which HTTPClientFor may return
	client.CheckRedirect = noRedirect
	set, err := kubernetes.NewForConfigAndClient(cfg, &client)
	if err != nil {
		return nil, newReason("failed", map[string]any{"detail": cut(err.Error())})
	}
	out.set = set
	return out, nil
}

// hostOf is canonicalHost of an address; one without a host is "invalid_url".
func hostOf(apiURL string) (string, error) {
	u, err := url.Parse(apiURL)
	if err != nil || u.Host == "" {
		return "", newReason("invalid_url", nil)
	}
	return canonicalHost(u), nil
}

// do runs fn with one of the client's slots (when it has any) under requestTimeout.
func (c *clusterClient) do(ctx context.Context, fn func(ctx context.Context) error) error {
	if c.slots != nil {
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return fn(ctx)
}

const maxDetail = 300

// cut shortens an error text to maxDetail characters.
func cut(s string) string {
	if len(s) <= maxDetail {
		return s
	}
	r := []rune(s)
	if len(r) > maxDetail {
		r = r[:maxDetail]
	}
	return string(r)
}

// reasonOf turns an error from client-go or the Edge transport into a Reason (see the code table
// on Reason). resource names what was being listed ("pods"), for "forbidden".
//
//   - a *Reason passes through;
//   - apierrors.IsUnauthorized -> unauthorized; IsForbidden -> forbidden{resource};
//   - x509 / tls errors (errors.As for x509.UnknownAuthorityError, x509.HostnameError,
//     x509.CertificateInvalidError, *tls.CertificateVerificationError) -> tls{detail};
//   - net errors, context.DeadlineExceeded, url.Error wrapping a dial failure -> unreachable{detail};
//   - an apierrors.StatusError with a 5xx or 429 -> unavailable{status};
//   - a 404 while listing resource with no object name in the status details (the cluster does not
//     serve the resource, such as batch/v1 cronjobs on an old version) -> resource_unsupported{resource};
//     a 404 for a named object (a pod that is gone) -> failed{detail}; a 404 with resource "" (GET
//     /version) falls through to not_kubernetes;
//   - an apierrors.StatusError with any other code (other 4xx, a 3xx that was not followed), or a
//     body that is not a Kubernetes answer -> not_kubernetes{status};
//   - anything else -> failed{detail}.
//
// detail is the error text cut to 300 characters. It must not contain credentials: client-go
// errors do not, and the Edge transport's errors are codes.
func reasonOf(err error, resource string) *Reason {
	if err == nil {
		return nil
	}
	var reason *Reason
	if errors.As(err, &reason) {
		return reason
	}
	if apierrors.IsUnauthorized(err) {
		return newReason("unauthorized", nil)
	}
	if apierrors.IsForbidden(err) {
		return newReason("forbidden", map[string]any{"resource": resource})
	}
	// The request URL is noise for the user; keep the cause.
	text := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		text = ue.Err.Error()
	}
	detail := map[string]any{"detail": cut(text)}

	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &invalid) ||
		errors.As(err, &verification) || errors.As(err, &record) {
		return newReason("tls", detail)
	}

	var status *apierrors.StatusError
	if errors.As(err, &status) {
		code := int(status.ErrStatus.Code)
		switch {
		case code >= 500 || code == http.StatusTooManyRequests:
			return newReason("unavailable", map[string]any{"status": code})
		case code == http.StatusNotFound && resource != "":
			if d := status.ErrStatus.Details; d != nil && d.Name != "" {
				return newReason("failed", map[string]any{"detail": cut(status.ErrStatus.Message)})
			}
			return newReason("resource_unsupported", map[string]any{"resource": resource})
		}
		return newReason("not_kubernetes", map[string]any{"status": code})
	}
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &typeErr) ||
		runtime.IsMissingKind(err) || runtime.IsMissingVersion(err) || runtime.IsNotRegisteredError(err) {
		// client-go only decodes the body of a 2xx, and every request here is a GET.
		return newReason("not_kubernetes", map[string]any{"status": http.StatusOK})
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, httpapi.ErrBlockedDial) {
		return newReason("unreachable", detail)
	}
	// url.Error itself is a net.Error; only what it wraps tells a network failure.
	inner := err
	if ue != nil {
		inner = ue.Err
	}
	var netErr net.Error
	if inner != nil && errors.As(inner, &netErr) {
		return newReason("unreachable", detail)
	}
	return newReason("failed", detail)
}

// test checks a connection end to end: GET /version (Discovery().ServerVersion()), then a list of
// one namespace, one node and one pod (Limit: 1) to see that the account may read; the first
// failure is the result ("forbidden" names the resource). It never returns an error: a failure is
// a TestResult with OK false.
func (m *Module) test(ctx context.Context, c *clusterClient) TestResult {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()

	var result TestResult
	started := time.Now()
	// The same GET /version as Discovery().ServerVersion(), but bound to ctx.
	err := c.do(ctx, func(ctx context.Context) error {
		raw, err := c.set.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
		if err != nil {
			return err
		}
		var info version.Info
		if err := json.Unmarshal(raw, &info); err != nil {
			return err
		}
		if info.GitVersion == "" {
			return newReason("not_kubernetes", map[string]any{"status": http.StatusOK})
		}
		result.Version = info.GitVersion
		return nil
	})
	result.LatencyMS = time.Since(started).Milliseconds()
	if err != nil {
		result.Reason = reasonOf(err, "")
		return result
	}

	one := metav1.ListOptions{Limit: 1}
	checks := []struct {
		resource string
		list     func(ctx context.Context) error
	}{
		{resNamespaces, func(ctx context.Context) error {
			_, err := c.set.CoreV1().Namespaces().List(ctx, one)
			return err
		}},
		{resNodes, func(ctx context.Context) error {
			_, err := c.set.CoreV1().Nodes().List(ctx, one)
			return err
		}},
		{resPods, func(ctx context.Context) error {
			_, err := c.set.CoreV1().Pods("").List(ctx, one)
			return err
		}},
	}
	for _, check := range checks {
		if err := c.do(ctx, check.list); err != nil {
			result.Reason = reasonOf(err, check.resource)
			return result
		}
	}
	result.OK = true
	return result
}
