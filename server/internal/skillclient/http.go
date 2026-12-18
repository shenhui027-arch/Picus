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
	if err := checkCall(t.Component, call); err != nil {
		return err
	}
	limit := skilltool.DefaultOutputKB << 10
	if bounded, ok := out.(interface{ Remaining() int }); ok {
		limit = bounded.Remaining()
	}
	switch {
	case discoverySchedulerHTTP(t.Component) && call.Request.HTTP != nil:
		limit = min(limit, discoveryOutputLimit(t.Component, call.Request.HTTP.Path))
	case mysqlTopologyHTTP(t.Component) && call.Request.HTTP != nil:
		limit = min(limit, topologyLimit(t.Component, call.Request.HTTP.Path))
	case t.Component == "nginx":
		limit = min(limit, 4<<10)
	case (t.Component == "elasticsearch" || t.Component == "rabbitmq") && call.Request.HTTP != nil:
		limit = min(limit, searchMessagingOutputLimit(t.Component, call.Request.HTTP))
	case t.Component == "haproxy" && call.Request.HTTP != nil && call.Request.HTTP.Path == skilltool.HAProxyProcessRoute:
		limit = min(limit, 16<<10)
	}
	var reply httpReply
	var err error
	if prefetched := t.nginxPrefetch; prefetched != nil && skilltool.CheckRequest(t.Component, call.Request) == nil {
		// 探测与 stub_status 使用同一响应。每个 Target 只把这次探测交给一个操作。
		reply, err = prefetched.reply, prefetched.err
		t.nginxPrefetch = nil
		if len(reply.body) > limit {
			reply.body, reply.cut = reply.body[:limit], true
		}
	} else if t.Component == "eureka" && call.Request.HTTP != nil && call.Request.HTTP.Path == skilltool.EurekaStatus {
		reply, _, err = getEurekaStatus(ctx, t, call.Traits["eureka_major"], limit)
	} else {
		reply, err = getHTTP(ctx, t, call.Request.HTTP, limit)
	}
	byteCut := reply.cut
	if err != nil {
		if byteCut {
			markTruncated(out)
		}
		return err
	}
	if t.Component == "zookeeper-admin" {
		if err := checkZooKeeperHTTP(t, reply); err != nil {
			return err
		}
	}
	if t.Component == "haproxy" && call.Request.HTTP.Path == skilltool.HAProxyProcessRoute {
		t.responseVersion = httpVersion(reply, t.Info.HTTP, t.Component)
	}
	if t.Component == "elasticsearch" || t.Component == "rabbitmq" {
		return outputError(t, ctx, writeSearchMessagingHTTP(out, t.Component, call.Request.HTTP, reply, call.rowLimit()))
	}
	if mysqlTopologyHTTP(t.Component) {
		return outputError(t, ctx, writeTopologyHTTP(out, t, call.Request.HTTP.Path, reply, call.rowLimit()))
	}
	if discoverySchedulerHTTP(t.Component) {
		return outputError(t, ctx, writeDiscoveryHTTP(out, t, call.Request.HTTP, reply, call.rowLimit()))
	}
	return outputError(t, ctx, writeComponentHTTP(out, t.Component, call.Request.HTTP, reply.body, call.rowLimit(), byteCut))
}

func checkZooKeeperHTTP(t *Target, reply httpReply) error {
	if reply.cut {
		return nil
	}
	var response struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(reply.body, &response); err != nil {
		return Errorf(KindProtocol, "invalid ZooKeeper AdminServer response")
	}
	if response.Error != "" {
		return Errorf(KindServer, "%s", t.Redact(response.Error))
	}
	return nil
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
	if discoverySchedulerHTTP(t.Component) {
		detected, err := driver.Version(ctx, t)
		if err != nil {
			return "", err
		}
		return probeSummary(t, "诊断接口可读", "版本", detected), nil
	}
	spec := t.Info.HTTP
	var lastErr error
	for _, path := range append([]string{spec.ProbePath}, spec.ProbeFallbacks...) {
		reply, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path}, httpVersionLimit(t.Component, spec))
		if err != nil {
			lastErr = err
			continue
		}
		var version Detected
		if path == httpVersionPath(spec) {
			version = httpDetected(reply, spec, t.Component)
			if mysqlTopologyHTTP(t.Component) {
				if reply.status >= 400 {
					return "", Errorf(KindServer, "HTTP %d: %s", reply.status, topologyHTTPError(t, reply))
				}
				version = withTopologyTraits(ctx, t, version)
			}
		} else if httpVersionPath(spec) != "" {
			version, _ = driver.Version(ctx, t)
		}
		return probeSummary(t, fmt.Sprintf("GET %s 返回 %d", path, reply.status), "版本", version), nil
	}
	return "", lastErr
}

func (httpDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	if discoverySchedulerHTTP(t.Component) {
		return discoverHTTPVersion(ctx, t)
	}
	spec := t.Info.HTTP
	path := httpVersionPath(spec)
	if path == "" {
		return Detected{}, nil
	}
	reply, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path}, httpVersionLimit(t.Component, spec))
	if spec.VersionHeader != "" && t.Component == "nginx" && reply.status != 0 && ctx.Err() == nil {
		t.nginxPrefetch = &httpPrefetch{reply: reply, err: err}
	}
	if err != nil {
		return Detected{}, err
	}
	detected := httpDetected(reply, spec, t.Component)
	if t.Component == "orchestrator" || t.Component == "mysqlrouter" && detected.Raw != "" {
		return withTopologyTraits(ctx, t, detected), nil
	}
	if detected.Raw == "" && spec.VersionHeader == "" && spec.VersionPattern == "" {
		return Detected{}, Errorf(KindProtocol, "HTTP version response has no %s field", spec.VersionField)
	}
	return detected, nil
}

func httpDetected(reply httpReply, spec *skilltool.HTTPSpec, component string) Detected {
	if component == "orchestrator" {
		return Detected{Raw: orchestratorVersion(reply)}
	}
	detected := Detected{Raw: httpVersion(reply, spec, component)}
	if component == "elasticsearch" && detected.Raw != "" {
		switch httpVersionField(reply.body, "version.distribution") {
		case "", "elasticsearch":
			detected.Traits = map[string]string{"flavor": "elasticsearch"}
		case "opensearch":
			detected.Traits = map[string]string{"flavor": "opensearch"}
		}
	}
	return detected
}

func httpVersionPath(spec *skilltool.HTTPSpec) string {
	if spec.VersionPath == "" && (spec.VersionHeader != "" || spec.VersionPattern != "") {
		return spec.ProbePath
	}
	return spec.VersionPath
}

func httpVersionLimit(component string, spec *skilltool.HTTPSpec) int {
	switch component {
	case "nginx":
		return 4 << 10
	case "haproxy":
		return 16 << 10
	}
	if spec.VersionPattern != "" {
		return 1 << 20
	}
	return skilltool.DefaultOutputKB << 10
}

func httpVersion(reply httpReply, spec *skilltool.HTTPSpec, component string) string {
	body := reply.body
	if spec.VersionHeader != "" {
		body = []byte(reply.header.Get(spec.VersionHeader))
	}
	if spec.VersionPattern != "" {
		if match := regexp.MustCompile(spec.VersionPattern).FindSubmatch(body); len(match) == 2 {
			return strings.TrimPrefix(string(match[1]), "v")
		}
		return ""
	}
	if spec.VersionHeader != "" {
		return strings.TrimSpace(string(body))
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

type httpReply struct {
	body   []byte
	header http.Header
	status int
	cut    bool
}

type httpPrefetch struct {
	reply httpReply
	err   error
}

// httpResponsePolicy 在读取受限响应后解释组件的状态码、业务错误及错误正文。
type httpResponsePolicy struct {
	acceptStatus func(httpReply) bool
	checkResult  func(httpReply) error
	errorText    func(httpReply) string
}

func (p httpResponsePolicy) check(t *Target, reply httpReply) error {
	if reply.status >= 200 && reply.status < 300 || p.acceptStatus != nil && p.acceptStatus(reply) {
		if p.checkResult != nil {
			return p.checkResult(reply)
		}
		return nil
	}
	kind := KindServer
	if reply.status == http.StatusUnauthorized || reply.status == http.StatusForbidden {
		kind = KindAuth
	}
	message := "HTTP " + strconv.Itoa(reply.status)
	if p.errorText != nil {
		if detail := strings.TrimSpace(p.errorText(reply)); detail != "" {
			message += ": " + t.Redact(maskDiagnosticText(detail))
		}
	}
	return &Error{Kind: kind, Msg: message}
}

func getHTTP(ctx context.Context, t *Target, request *skilltool.HTTPRequest, limit int) (httpReply, error) {
	return getHTTPWithAccept(ctx, t, request, limit, "")
}

func getHTTPWithAccept(ctx context.Context, t *Target, request *skilltool.HTTPRequest, limit int, accept string) (httpReply, error) {
	if v := skilltool.CheckRequest(t.Component, skilltool.Request{HTTP: request}); v != nil {
		return httpReply{}, v
	}
	path := request.Path
	if t.Component == "mysqlrouter" && t.Username == "" {
		return httpReply{}, Errorf(KindAuth, "MySQL Router REST requires a registered Basic user")
	}
	if t.Component == "orchestrator" {
		if err := checkOrchestratorInstance(ctx, t, path); err != nil {
			return httpReply{}, err
		}
	}
	rawQuery := upstreamHTTPQuery(t.Component, request).Encode()
	switch t.Component {
	case "nginx", "haproxy":
		preset, query, ok := skilltool.StatusEndpoint(t.Component, t.StatusPath, t.StatsURI)
		if !ok {
			return httpReply{}, Errorf(KindConfig, "invalid registered HTTP status endpoint")
		}
		path, rawQuery = preset, query
		if t.Component == "haproxy" {
			suffix := ";norefresh;scope=_none"
			if request.Path == skilltool.HAProxyCSVRoute {
				suffix = ";csv"
				if scope := request.Query["scope"]; scope != "" {
					suffix += ";scope=" + scope
				}
			}
			if rawQuery != "" {
				rawQuery += suffix // HAProxy 直接按原串匹配 stats URI 和后缀。
			} else {
				path += suffix
			}
		}
	case "loki":
		if path == "/ingester/ring" {
			path = "/ring"
		}
	}
	if discoverySchedulerHTTP(t.Component) {
		prefix, ok := skilltool.HTTPContextPath(t.Component, t.ContextPath)
		if !ok {
			return httpReply{}, Errorf(KindConfig, "invalid registered HTTP context path")
		}
		switch t.Component {
		case "nacos":
			path = strings.TrimPrefix(path, skilltool.NacosContext)
		case "dolphinscheduler":
			path = strings.TrimPrefix(path, skilltool.DolphinSchedulerContext)
		}
		path = prefix + path
	}
	switch {
	case accept != "":
	case t.Component == "eureka" && request.Path == "/":
		accept = "text/html"
	case t.Component == "dolphinscheduler" && strings.HasSuffix(request.Path, "/actuator/prometheus"):
		accept = "text/plain"
	case t.Component == "elasticsearch" && request.Path == "/_nodes/hot_threads":
		accept = "text/plain"
	case t.Component == "loki" && request.Path == "/config":
		accept = "application/yaml"
	case t.Component == "tempo" && yamlConfigResponse(t.Component, request.Path):
		accept = "*/*"
	case htmlStatusResponse(t.Component, request.Path), t.Component == "nginx", t.Component == "haproxy":
		accept = "text/html, text/plain"
	default:
		accept = "application/json"
	}
	reply, err := exchangeHTTP(ctx, t, http.MethodGet, path, rawQuery, accept, nil, limit)
	if t.Info.HTTP.VersionHeader != "" {
		t.responseVersion = httpVersion(reply, t.Info.HTTP, t.Component)
	}
	if err != nil {
		return reply, err
	}
	if (t.Component == "elasticsearch" || t.Component == "rabbitmq") && path == t.Info.HTTP.VersionPath {
		t.responseVersion = httpVersion(reply, t.Info.HTTP, t.Component)
	}
	if t.Component == "nacos" && (request.Path == skilltool.NacosLegacyState || request.Path == skilltool.NacosAdminState) {
		t.responseVersion = nacosHTTPVersion(request.Path, reply)
	}
	if mysqlTopologyHTTP(t.Component) && (path == t.Info.HTTP.VersionPath || t.Component == "orchestrator" && path == "/api/status") {
		if version := httpDetected(reply, t.Info.HTTP, t.Component).Raw; version != "" {
			t.responseVersion = version
		}
	}
	policy := httpResponsePolicy{errorText: func(reply httpReply) string {
		if discoverySchedulerHTTP(t.Component) {
			return discoveryErrorText(t, reply)
		}
		if mysqlTopologyHTTP(t.Component) {
			return topologyHTTPError(t, reply)
		}
		return httpErrorText(t.Component, request, reply)
	}}
	switch t.Component {
	case "nacos", "eureka", "dolphinscheduler":
		policy.acceptStatus = func(reply httpReply) bool { return discoveryHealthResult(request.Path, reply) }
		policy.checkResult = func(reply httpReply) error { return checkDiscoveryResult(t, request.Path, reply) }
	case "mysqlrouter", "orchestrator":
		policy.acceptStatus = func(reply httpReply) bool { return topologyHealthResult(t.Component, request.Path, reply) }
	case "nginx":
		policy.checkResult = checkNginxStatus
	case "elasticsearch", "rabbitmq":
		policy.acceptStatus = func(reply httpReply) bool {
			return searchMessagingResult(t.Component, request.Path, reply)
		}
	}
	return reply, policy.check(t, reply)
}

var nginxStatus = regexp.MustCompile(`\A\s*Active connections:\s*[0-9]+[ \t]*\r?\n[ \t]*server accepts handled requests[ \t]*\r?\n[ \t]*[0-9]+[ \t]+[0-9]+[ \t]+[0-9]+[ \t]*\r?\n[ \t]*Reading:[ \t]*[0-9]+[ \t]+Writing:[ \t]*[0-9]+[ \t]+Waiting:[ \t]*[0-9]+\s*\z`)

func checkNginxStatus(reply httpReply) error {
	if reply.cut || !nginxStatus.Match(reply.body) {
		return Errorf(KindProtocol, "invalid nginx stub_status response")
	}
	return nil
}

func httpErrorText(component string, request *skilltool.HTTPRequest, reply httpReply) string {
	if component == "elasticsearch" || component == "rabbitmq" {
		return searchMessagingErrorText(component, request, reply)
	}
	var preview bytes.Buffer
	switch {
	case htmlStatusResponse(component, request.Path):
		_ = writeComponentHTTP(&preview, component, request, reply.body, skilltool.MaxRows, reply.cut)
	case (component == "nginx" || component == "haproxy") && bytes.HasPrefix(bytes.TrimSpace(reply.body), []byte("<")):
		return htmlDiagnosticText(completeHTTPText(reply.body, reply.cut))
	case !sensitiveHTTPResponse(component, request.Path):
		_ = writeHTTPBody(&preview, reply.body, skilltool.MaxRows, reply.cut)
	case !reply.cut:
		var envelope struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if decodeHTTPJSON(reply.body, &envelope) {
			for _, detail := range []string{envelope.Message, envelope.Error} {
				if detail != "" && !strings.ContainsAny(detail, "\r\n") {
					return detail
				}
			}
		}
	}
	return preview.String()
}

// exchangeHTTP 只连接登记地址。方法、路径和查询串由已校验请求或驱动常量生成。
func exchangeHTTP(ctx context.Context, t *Target, method, path, rawQuery, accept string, data io.Reader, limit int) (httpReply, error) {
	address := t.Endpoints[0]
	host, _, _ := net.SplitHostPort(address)
	cfg, secure, err := TLSConfig(t, host, "disable")
	if err != nil {
		return httpReply{}, err
	}
	u := url.URL{Scheme: "http", Host: address, Path: path, RawQuery: rawQuery}
	if t.Component == "rabbitmq" {
		if escaped := rabbitMQEscapedPath(path); escaped != path {
			u.Path, u.RawPath = strings.ReplaceAll(escaped, "%2F", "/"), escaped
		}
	}
	if t.Component == "docker" {
		if address != skilltool.DockerSocket {
			return httpReply{}, Errorf(KindNotRegistered, "Docker requires the preset local socket")
		}
		u.Host = "docker"
	} else if secure {
		u.Scheme = "https"
	}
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
	req, err := http.NewRequestWithContext(ctx, method, u.String(), data)
	if err != nil {
		return httpReply{}, t.failure(ctx, err, KindConfig)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "picus-edge")
	if data != nil {
		if t.Component == "etcd" {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		}
	}
	switch t.Info.HTTP.Auth {
	case skilltool.HTTPAuthAccessToken:
		if t.Password != "" {
			req.Header.Set("accessToken", t.Password)
		}
	case skilltool.HTTPAuthToken:
		if t.Password != "" {
			req.Header.Set("token", t.Password)
		}
	case skilltool.HTTPAuthCredentials, skilltool.HTTPAuthBasic:
		if t.Username != "" {
			req.SetBasicAuth(t.Username, t.Password)
			t.AddSecret(base64.StdEncoding.EncodeToString([]byte(t.Username + ":" + t.Password)))
		} else if t.Info.HTTP.Auth == skilltool.HTTPAuthCredentials && t.Password != "" {
			req.Header.Set("Authorization", "Bearer "+t.Password)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpReply{}, t.failure(ctx, err, KindConnect)
	}
	defer resp.Body.Close()
	reply := httpReply{status: resp.StatusCode, header: resp.Header}
	if reply.status >= 300 && reply.status < 400 {
		if location, err := resp.Location(); err == nil && location.Hostname() != "" {
			return reply, &Error{Kind: KindServer,
				Msg: "HTTP " + strconv.Itoa(reply.status) + "：服务端要求跳转到 " + location.Hostname() + "，按规定不跟随"}
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return reply, t.failure(ctx, err, KindProtocol)
	}
	reply.cut = len(body) > limit
	reply.body = body[:min(len(body), limit)]
	return reply, nil
}
