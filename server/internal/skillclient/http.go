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

func (httpDriver) Run(ctx context.Context, t *Target, op Op, out io.Writer) error {
	if op.Builtin != skilltool.BuiltinHTTPGet {
		return Errorf(KindConfig, "HTTP operation is not supported")
	}
	body, _, err := getHTTP(ctx, t, op.BuiltinArgs)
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

func (httpDriver) Probe(ctx context.Context, t *Target) (string, error) {
	path := t.Info.HTTP.ProbePath
	body, status, err := getHTTP(ctx, t, map[string]string{"path": path})
	if err != nil {
		return "", err
	}
	label := fmt.Sprintf("GET %s 返回 %d", path, status)
	var version struct{ Version string }
	if json.Unmarshal(body, &version) == nil && version.Version != "" {
		label += "（版本 " + version.Version + "）"
	}
	return t.Sanitize(label), nil
}

func getHTTP(ctx context.Context, t *Target, args map[string]string) ([]byte, int, error) {
	if v := skilltool.CheckBuiltin(t.Component, skilltool.BuiltinHTTPGet, args); v != nil {
		return nil, 0, Errorf(KindConfig, "%s", v.Reason)
	}
	address := t.Endpoints[0]
	host, _, _ := net.SplitHostPort(address)
	cfg, secure, err := TLSConfig(t, host, "disable")
	if err != nil {
		return nil, 0, err
	}
	u := url.URL{Scheme: "http", Host: address, Path: args["path"]}
	if secure {
		u.Scheme = "https"
	}
	query := make(url.Values)
	for key, value := range args {
		if key != "path" {
			query.Set(key, value)
		}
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

