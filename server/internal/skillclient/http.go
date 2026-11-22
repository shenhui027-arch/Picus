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
	"regexp"
	"strconv"
	"strings"

	"picus/internal/skilltool"
)

type httpDriver struct{}

func init() { Register(httpDriver{}) }

func (httpDriver) Protocol() string { return skilltool.ProtocolHTTP }

func (httpDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	limit := skilltool.DefaultOutputKB << 10
	if bounded, ok := out.(interface{ Remaining() int }); ok {
		limit = bounded.Remaining()
	}
	body, _, byteCut, err := getHTTP(ctx, t, call.Request.HTTP, limit)
	if err != nil {
		if byteCut {
			markTruncated(out)
		}
		return err
	}
	if t.Component == "zookeeper-admin" && !byteCut {
		var response struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(body, &response); err != nil {
			return Errorf(KindProtocol, "invalid ZooKeeper AdminServer response")
		}
		if response.Error != "" {
			return Errorf(KindServer, "%s", t.Redact(response.Error))
		}
	}
	return outputError(t, ctx, writeComponentHTTP(out, t.Component, call.Request.HTTP, body, call.rowLimit(), byteCut))
}

func writeHTTPBody(out io.Writer, body []byte, limit int, byteCut bool) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 && !byteCut {
		return nil
	}
	if len(trimmed) > 0 {
		switch {
		case trimmed[0] == '[' && (byteCut || json.Valid(trimmed)):
			decoder := json.NewDecoder(bytes.NewReader(trimmed))
			_, _ = decoder.Token()
			for i := 0; decoder.More(); i++ {
				if i == limit {
					return truncateRows(out, limit)
				}
				var item json.RawMessage
				if err := decoder.Decode(&item); err != nil {
					if byteCut {
						break // Do not expose a partial, unmasked JSON item.
					}
					return err
				}
				if byteCut {
					// A partial number can decode at EOF. Require its closing delimiter in the response.
					rest := bytes.TrimSpace(trimmed[decoder.InputOffset():])
					if len(rest) == 0 || rest[0] != ',' && rest[0] != ']' {
						break
					}
				}
				if err := writeJSON(out, item); err != nil {
					return err
				}
			}
		case json.Valid(trimmed) && !byteCut:
			return writeJSON(out, trimmed)
		case trimmed[0] == '{' || trimmed[0] == '[':
			if !byteCut {
				return Errorf(KindProtocol, "invalid JSON response")
			}
		default:
			text := MaskConnectionStrings(string(body))
			if byteCut {
				// A connection string may have been cut before its @. Drop the last token.
				i := strings.LastIndexAny(text, " \t\r\n")
				text = text[:i+1]
			}
			if err := finishOutput(out, []byte(text)); err != nil {
				return err
			}
		}
	}
	if byteCut {
		markTruncated(out)
		return finishOutput(out, []byte("\n…（已达到字节上限）\n"))
	}
	return nil
}

func writeJSON(out io.Writer, data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(maskJSON(value))
}

func maskJSON(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, field := range v {
			if sensitiveConfigName(key) {
				v[key] = "***"
			} else {
				v[key] = maskJSON(field)
			}
		}
	case []any:
		for i, field := range v {
			v[i] = maskJSON(field)
		}
	case string:
		return MaskConnectionStrings(v)
	}
	return value
}

func (driver httpDriver) Probe(ctx context.Context, t *Target) (string, error) {
	spec := t.Info.HTTP
	var lastErr error
	for _, path := range append([]string{spec.ProbePath}, spec.ProbeFallbacks...) {
		body, status, _, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path}, httpVersionLimit(spec))
		if err != nil {
			lastErr = err
			continue
		}
		var version Detected
		if path == spec.VersionPath || spec.VersionPattern != "" && path == spec.ProbePath {
			version.Raw = httpVersion(body, spec, t.Component)
		} else if spec.VersionPath != "" {
			version, _ = driver.Version(ctx, t)
		}
		return probeSummary(t, fmt.Sprintf("GET %s 返回 %d", path, status), "版本", version), nil
	}
	return "", lastErr
}

func (httpDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	spec := t.Info.HTTP
	path := spec.VersionPath
	if spec.VersionPattern != "" {
		path = spec.ProbePath
	}
	if path == "" || spec.VersionField == "" && spec.VersionPattern == "" {
		return Detected{}, nil
	}
	body, _, _, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path}, httpVersionLimit(spec))
	if err != nil {
		return Detected{}, err
	}
	version := httpVersion(body, spec, t.Component)
	if version == "" && spec.VersionPattern == "" {
		return Detected{}, Errorf(KindProtocol, "HTTP version response has no %s field", spec.VersionField)
	}
	return Detected{Raw: version}, nil
}

func httpVersionLimit(spec *skilltool.HTTPSpec) int {
	if spec.VersionPattern != "" {
		return 1 << 20
	}
	return skilltool.DefaultOutputKB << 10
}

func httpVersion(body []byte, spec *skilltool.HTTPSpec, component string) string {
	if spec.VersionPattern != "" {
		if match := regexp.MustCompile(spec.VersionPattern).FindSubmatch(body); len(match) == 2 {
			return strings.TrimPrefix(string(match[1]), "v")
		}
		return ""
	}
	version := httpVersionField(body, spec.VersionField)
	if component == "tempo" {
		version = strings.TrimPrefix(version, "v")
	}
	return version
}

func httpVersionField(body []byte, field string) string {
	for key := range strings.SplitSeq(field, ".") {
		var object map[string]json.RawMessage
		if key == "" || json.Unmarshal(body, &object) != nil {
			return ""
		}
		body = object[key]
	}
	var version string
	if json.Unmarshal(body, &version) == nil {
		return strings.TrimSpace(version)
	}
	return ""
}

func getHTTP(ctx context.Context, t *Target, request *skilltool.HTTPRequest, limit int) ([]byte, int, bool, error) {
	if v := skilltool.CheckRequest(t.Component, skilltool.Request{HTTP: request}); v != nil {
		return nil, 0, false, v
	}
	address := t.Endpoints[0]
	host, _, _ := net.SplitHostPort(address)
	cfg, secure, err := TLSConfig(t, host, "disable")
	if err != nil {
		return nil, 0, false, err
	}
	u := url.URL{Scheme: "http", Host: address, Path: request.Path}
	if t.Component == "loki" && request.Path == "/ingester/ring" {
		// Keep the catalog's role parameter while using Loki's ingester ring route.
		u.Path = "/ring"
	}
	if t.Component == "docker" {
		if address != skilltool.DockerSocket {
			return nil, 0, false, Errorf(KindNotRegistered, "Docker requires the preset local socket")
		}
		u.Host = "docker"
	} else if secure {
		u.Scheme = "https"
	}
	u.RawQuery = upstreamHTTPQuery(t.Component, request).Encode()
	transport := &http.Transport{
		DialContext: func(dctx context.Context, network, address string) (net.Conn, error) {
			if t.Component == "docker" {
				network, address = "unix", skilltool.DockerSocket
			}
			return t.Dialer.dialContext(ctx, dctx, network, address)
		},
		TLSClientConfig: cfg, DisableKeepAlives: true, Proxy: nil,
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, false, t.failure(ctx, err, KindConfig)
	}
	accept := "application/json"
	switch {
	case t.Component == "loki" && request.Path == "/config":
		accept = "application/yaml"
	case t.Component == "tempo" && yamlConfigResponse(t.Component, request.Path):
		accept = "*/*"
	case htmlStatusResponse(t.Component, request.Path):
		accept = "text/html, text/plain"
	}
	req.Header.Set("Accept", accept)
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
		return nil, 0, false, t.failure(ctx, err, KindConnect)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if location, err := resp.Location(); err == nil && location.Hostname() != "" {
			return nil, resp.StatusCode, false, &Error{Kind: KindServer,
				Msg: "HTTP " + strconv.Itoa(resp.StatusCode) + "：服务端要求跳转到 " + location.Hostname() + "，按规定不跟随"}
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, resp.StatusCode, false, t.failure(ctx, err, KindProtocol)
	}
	byteCut := len(body) > limit
	body = body[:min(len(body), limit)]
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		kind := KindServer
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			kind = KindAuth
		}
		var preview bytes.Buffer
		if htmlStatusResponse(t.Component, request.Path) {
			_ = writeComponentHTTP(&preview, t.Component, request, body, skilltool.MaxRows, byteCut)
		} else if !sensitiveHTTPResponse(t.Component, request.Path) {
			_ = writeHTTPBody(&preview, body, skilltool.MaxRows, byteCut)
		} else if !byteCut {
			var envelope struct {
				Message string `json:"message"`
				Error   string `json:"error"`
			}
			if decodeHTTPJSON(body, &envelope) {
				for _, detail := range []string{envelope.Message, envelope.Error} {
					if detail != "" && !strings.ContainsAny(detail, "\r\n") {
						preview.WriteString(detail)
						break
					}
				}
			}
		}
		message := "HTTP " + strconv.Itoa(resp.StatusCode)
		if detail := strings.TrimSpace(preview.String()); detail != "" {
			message += ": " + t.Redact(maskDiagnosticText(detail))
		}
		return nil, resp.StatusCode, byteCut, &Error{Kind: kind, Msg: message}
	}
	return body, resp.StatusCode, byteCut, nil
}
