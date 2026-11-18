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
	"mime"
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
// GET. Environment variables in pod specs are removed from an answer before it leaves the machine
// (scrubList). The zero value (no APIURL) answers every request with edgeproto.KubeErrNotConfigured.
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

// NewKubeProxy checks apiURL (https://, or http:// for a lab, with a host and no path, query or
// user; "" is allowed and means not configured) and returns the proxy. tokenFile and caFile are not
// read here. Agent.Run warns about an http:// address.
func NewKubeProxy(apiURL, tokenFile, caFile string) (*KubeProxy, error) {
	apiURL = strings.TrimSpace(apiURL)
	if apiURL != "" {
		u, err := url.Parse(apiURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(apiURL, "#") {
			return nil, errors.New("--kube-api 需要是只含主机和端口的 https:// 地址（实验环境也可用 http://），如 https://10.0.0.1:6443")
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
// KubeReadable or KubeAcceptable does not accept (the path must be absolute and clean; the query is
// parsed with url.ParseQuery) with the error edgeproto.KubeErrNotAllowed, sends one GET to APIURL +
// path (Accept from the params, default application/json; Authorization: Bearer <token file>;
// redirects are not followed) under kubeDeadline, reads at most edgeproto.KubeMaxBody of the
// answer, removes environment variables and managed fields from a list of pods or workloads
// (scrubList; an answer it cannot parse is KubeErrUnreachable, never sent uncleaned), gzips it
// when it is larger than 64 KiB, and returns an edgeproto.KubeGetResult. An answer still larger
// than edgeproto.KubeMaxFrameBody is the error KubeErrTooLarge; a request that got no answer is
// KubeErrUnreachable + ": " + the error text without the URL. Error texts never contain the token.
func (k *KubeProxy) Get(ctx context.Context, raw json.RawMessage) (any, error) {
	if k == nil || k.APIURL == "" {
		return nil, reasonError{edgeproto.ReasonNotApplicable, edgeproto.KubeErrNotConfigured}
	}
	var p edgeproto.KubeGetParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	notAllowed := reasonError{edgeproto.ReasonNotGranted, edgeproto.KubeErrNotAllowed}
	if !strings.HasPrefix(p.Path, "/") || path.Clean(p.Path) != p.Path {
		return nil, notAllowed
	}
	query, err := url.ParseQuery(p.Query)
	if err != nil || !edgeproto.KubeReadable(p.Path, query) || !edgeproto.KubeAcceptable(p.Accept) {
		return nil, notAllowed
	}
	target, err := url.Parse(k.APIURL)
	if err != nil {
		return nil, reasonError{edgeproto.ReasonNotApplicable, edgeproto.KubeErrNotConfigured}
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
	contentType := resp.Header.Get("Content-Type")
	if resp.StatusCode == http.StatusOK && scrubbed[edgeproto.KubeListResource(p.Path)] && isJSON(contentType) {
		if body, err = scrubList(body); err != nil {
			return nil, errors.New(edgeproto.KubeErrUnreachable + ": 无法解析 API 服务器的回答")
		}
	}
	result := edgeproto.KubeGetResult{Status: resp.StatusCode, ContentType: contentType, Body: body}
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

// scrubbed are the lists whose objects carry a pod spec, which scrubList cleans.
var scrubbed = map[string]bool{
	"pods": true, "deployments": true, "statefulsets": true, "daemonsets": true,
	"replicasets": true, "jobs": true, "cronjobs": true,
}

func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/json"
}

// scrubList removes from a list answer what must not, or need not, leave the machine: env and
// envFrom of every container, init container and ephemeral container in the pod spec of every
// object (a pod's spec, a workload's spec.template.spec, a CronJob's
// spec.jobTemplate.spec.template.spec), and metadata.managedFields. It handles a plain list
// (items[*]) and a server-side Table (rows[*].object; the cells stay as they are). Numbers are kept
// as written (UseNumber). A body that is not a JSON object is an error, so nothing is forwarded
// uncleaned.
func scrubList(body []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var list map[string]any
	if err := dec.Decode(&list); err != nil {
		return nil, err
	}
	if list == nil {
		return nil, errors.New("not a JSON object")
	}
	if items, ok := list["items"].([]any); ok {
		for _, item := range items {
			scrubObject(item)
		}
	}
	if rows, ok := list["rows"].([]any); ok {
		for _, r := range rows {
			if row, ok := r.(map[string]any); ok {
				scrubObject(row["object"])
			}
		}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(list); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// scrubObject cleans one API object in place; what is not shaped like one is left alone.
func scrubObject(v any) {
	obj, ok := v.(map[string]any)
	if !ok {
		return
	}
	if meta, ok := obj["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
	}
	spec := child(obj, "spec")
	scrubPodSpec(spec)                                                                        // Pod
	scrubPodSpec(child(child(spec, "template"), "spec"))                                      // Deployment, StatefulSet, DaemonSet, ReplicaSet, Job
	scrubPodSpec(child(child(child(child(spec, "jobTemplate"), "spec"), "template"), "spec")) // CronJob
}

// child returns m[key] when it is an object, else nil.
func child(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	c, _ := m[key].(map[string]any)
	return c
}

func scrubPodSpec(spec map[string]any) {
	if spec == nil {
		return
	}
	for _, key := range []string{"containers", "initContainers", "ephemeralContainers"} {
		containers, _ := spec[key].([]any)
		for _, c := range containers {
			if container, ok := c.(map[string]any); ok {
				delete(container, "env")
				delete(container, "envFrom")
			}
		}
	}
}
