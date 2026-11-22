package skillclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"picus/internal/skilltool"
)

type httpDriver struct{}

func init() { Register(httpDriver{}) }

func (httpDriver) Protocol() string { return skilltool.ProtocolHTTP }

func (httpDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	body, _, err := getHTTP(ctx, t, call.Request.HTTP)
	if err != nil || len(body) == 0 {
		return err
	}
	trimmed := bytes.TrimSpace(body)
	if json.Valid(trimmed) {
		if trimmed[0] == '[' {
			decoder := json.NewDecoder(bytes.NewReader(trimmed))
			_, _ = decoder.Token()
			for decoder.More() {
				var item json.RawMessage
				if err := decoder.Decode(&item); err != nil {
					return t.failure(ctx, err, KindProtocol)
				}
				if err := writeJSON(out, item); err != nil {
					return outputError(t, ctx, err)
				}
			}
			return nil
		}
		return outputError(t, ctx, writeJSON(out, trimmed))
	}
	return outputError(t, ctx, finishOutput(out, body))
}

func writeJSON(out io.Writer, data []byte) error {
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		return err
	}
	buf.WriteByte('\n')
	return finishOutput(out, buf.Bytes())
}

func (driver httpDriver) Probe(ctx context.Context, t *Target) (string, error) {
	spec := t.Info.HTTP
	path := spec.ProbePath
	body, status, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path})
	if err != nil {
		return "", err
	}
	var version string
	if path == spec.VersionPath {
		version = httpVersionField(body, spec.VersionField)
	} else {
		version, _ = driver.Version(ctx, t)
	}
	return probeSummary(t, fmt.Sprintf("GET %s 返回 %d", path, status), "版本", version), nil
}

func (httpDriver) Version(ctx context.Context, t *Target) (string, error) {
	spec := t.Info.HTTP
	if spec.VersionPath == "" || spec.VersionField == "" {
		return "", nil
	}
	body, _, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: spec.VersionPath})
	if err != nil {
		return "", err
	}
	version := httpVersionField(body, spec.VersionField)
	if version == "" {
		return "", Errorf(KindProtocol, "HTTP version response has no %s field", spec.VersionField)
	}
	return version, nil
}

func httpVersionField(body []byte, field string) string {
	var fields map[string]json.RawMessage
	var version string
	if field != "" && json.Unmarshal(body, &fields) == nil && json.Unmarshal(fields[field], &version) == nil {
		return strings.TrimSpace(version)
	}
	return ""
}

func getHTTP(ctx context.Context, t *Target, request *skilltool.HTTPRequest) ([]byte, int, error) {
	address := t.Endpoints[0]
	host, _, _ := net.SplitHostPort(address)
	cfg, secure, err := TLSConfig(t, host, "disable")
	if err != nil {
		return nil, 0, err
	}
	u := url.URL{Scheme: "http", Host: address, Path: request.Path}
	if secure {
		u.Scheme = "https"
	}
	query := make(url.Values, len(request.Query))
	for key, value := range request.Query {
		query.Set(key, value)
	}
	u.RawQuery = query.Encode()
	transport := &http.Transport{
		DialContext: func(dctx context.Context, network, address string) (net.Conn, error) {
			return t.Dialer.dialContext(ctx, dctx, network, address)
		},
		TLSClientConfig: cfg, DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, t.failure(ctx, err, KindConfig)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "picus-edge")
	if t.Info.HTTP.Auth == skilltool.HTTPAuthCredentials {
		if t.Username != "" {
			req.SetBasicAuth(t.Username, t.Password)
			t.AddSecret(base64.StdEncoding.EncodeToString([]byte(t.Username + ":" + t.Password)))
		} else if t.Password != "" {
			req.Header.Set("Authorization", "Bearer "+t.Password)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, t.failure(ctx, err, KindConnect)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kind := KindServer
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			kind = KindAuth
		}
		// Redact before taking the preview, in case the body echoes the authentication header.
		limit := 300
		for _, secret := range t.Secrets() {
			limit = max(limit, len(secret)+300)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)))
		if err != nil {
			return nil, resp.StatusCode, t.failure(ctx, err, KindProtocol)
		}
		preview := t.redacted(string(body))
		preview = strings.ToValidUTF8(preview[:min(len(preview), 300)], "")
		return nil, resp.StatusCode, Errorf(kind, "HTTP %d: %s", resp.StatusCode, preview)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, t.Dialer.budget+1))
	if err != nil {
		return nil, resp.StatusCode, t.failure(ctx, err, KindProtocol)
	}
	if int64(len(body)) > t.Dialer.budget {
		return nil, resp.StatusCode, (&budgetConn{dialer: t.Dialer}).budgetError()
	}
	return body, resp.StatusCode, nil
}

