package skillclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/skilltool"
)

type clickHouseDriver struct{}

func init() { Register(clickHouseDriver{}) }

func (clickHouseDriver) Protocol() string { return skilltool.ProtocolClickHouse }

const (
	clickHouseFormat          = "TabSeparatedWithNames"
	clickHouseMaxRows         = 200
	clickHouseVersionQuery    = "SELECT version()"
	clickHouseReadonlyQuery   = "SELECT value FROM system.settings WHERE name = 'readonly' LIMIT 1"
	clickHouseReplicatedQuery = "SELECT count() FROM system.tables WHERE engine LIKE 'Replicated%' LIMIT 1"
)

var (
	clickHouseReplicaDelay    = regexp.MustCompile(`(?i)\b(?:absolute|relative|replica) delays?\b`)
	clickHouseException       = regexp.MustCompile(`(?m)^Code: [0-9]+\.[ \t]+DB::Exception\b`)
	clickHouseResponseVersion = regexp.MustCompile(`\(version ([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)\b`)
	clickHouseVersionNumber   = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$`)
	clickHouseAuthSQL         = regexp.MustCompile(`(?i)(\b(?:identified[ \t]+(?:with[ \t]+[a-z0-9_]+[ \t]+)?by|password|secret|token)[ \t]+|\b(?:mysql|postgresql|s3)[ \t]*\().*`)
	clickHouseLiteral         = regexp.MustCompile(`'(?:\\.|''|[^'\\])*(?:'|$)`)
)

func (clickHouseDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	if v := skilltool.CheckRequest(t.Component, call.Request); v != nil {
		return v
	}
	limit := skilltool.DefaultOutputKB << 10
	if bounded, ok := out.(interface{ Remaining() int }); ok {
		limit = bounded.Remaining()
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	rows := min(clickHouseMaxRows, call.rowLimit())
	var reply httpReply
	var err error
	if request := call.Request.HTTP; request != nil {
		reply, err = clickHouseGET(ctx, t, request, limit)
	} else {
		params := clickHouseParams(call.Traits["session_readonly"], rows, limit)
		reply, err = clickHousePOST(ctx, t, call.Request.SQL.Statement, params, limit)
	}
	if reply.cut {
		markTruncated(out)
	}
	if err != nil {
		return err
	}
	if call.Request.HTTP != nil {
		lines := clickHouseLines(reply)
		for i := range lines {
			lines[i] = maskClickHouseText(t.Redact(lines[i]))
		}
		if reply.status >= 300 {
			lines = append([]string{"HTTP " + strconv.Itoa(reply.status)}, lines...)
		}
		return outputError(t, ctx, writeHTTPTextRows(out, lines, rows, reply.cut))
	}
	return outputError(t, ctx, writeClickHouseRows(out, t, reply, rows))
}

func clickHouseParams(readonly string, rows, bytes int) url.Values {
	params := url.Values{"default_format": {clickHouseFormat}}
	if readonly == "1" {
		// profile readonly=1 拒绝 URL 会话设置。SQL LIMIT 及 Edge 超时、行数和字节上限仍生效。
		return params
	}
	for key, value := range map[string]string{
		"readonly": "1", "max_execution_time": "5", "timeout_overflow_mode": "throw",
		"max_result_rows": strconv.Itoa(rows), "max_result_bytes": strconv.Itoa(max(1, bytes)),
		"result_overflow_mode": "break", "max_block_size": strconv.Itoa(rows),
		"max_memory_usage": "500000000", "max_threads": "2", "max_rows_to_read": "100000000",
		"read_overflow_mode": "throw", "log_comment": "picus-skill",
	} {
		params.Set(key, value)
	}
	return params
}

func clickHouseGET(ctx context.Context, t *Target, request *skilltool.HTTPRequest, limit int) (httpReply, error) {
	reply, err := exchangeHTTP(ctx, t, http.MethodGet, request.Path, upstreamHTTPQuery(t.Component, request).Encode(), "text/plain", nil, limit)
	if err != nil {
		return reply, err
	}
	return reply, checkClickHouseReply(t, reply, func(reply httpReply) bool {
		// replicas_status 的 503 是副本延迟判断，正文仍是有效的诊断结果。
		return request.Path == "/replicas_status" && reply.status == http.StatusServiceUnavailable && clickHouseReplicaDelay.Match(reply.body)
	})
}

func clickHousePOST(ctx context.Context, t *Target, statement string, params url.Values, limit int) (httpReply, error) {
	reply, err := exchangeHTTP(ctx, t, http.MethodPost, "/", params.Encode(), "text/plain", strings.NewReader(statement), limit)
	if err != nil {
		return reply, err
	}
	return reply, checkClickHouseReply(t, reply, nil)
}

func checkClickHouseReply(t *Target, reply httpReply, acceptStatus func(httpReply) bool) error {
	offset := clickHouseException.FindIndex(reply.body)
	if offset != nil || reply.status >= 400 {
		errorBody := reply.body
		if offset != nil {
			errorBody = errorBody[offset[0]:]
		}
		if matches := clickHouseResponseVersion.FindAllSubmatch(errorBody, -1); len(matches) != 0 {
			t.responseVersion = string(matches[len(matches)-1][1])
		}
	}
	errorText := func(reply httpReply) string {
		body := completeHTTPText(reply.body, reply.cut)
		return maskClickHouseText(t.Redact(string(body)))
	}
	policy := httpResponsePolicy{
		acceptStatus: acceptStatus, errorText: errorText,
		checkResult: func(reply httpReply) error {
			code := reply.header.Get("X-ClickHouse-Exception-Code")
			if offset == nil && (code == "" || code == "0") {
				return nil
			}
			detail := "ClickHouse exception code " + code
			if offset != nil {
				reply.body = reply.body[offset[0]:]
				if text := errorText(reply); text != "" {
					detail = text
				}
			}
			return &Error{Kind: KindServer, Msg: "HTTP " + strconv.Itoa(reply.status) + ": " + strings.TrimSpace(detail)}
		},
	}
	return policy.check(t, reply)
}

func (d clickHouseDriver) Probe(ctx context.Context, t *Target) (string, error) {
	version, err := d.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "ClickHouse HTTP 查询成功", "版本", version), nil
}

func (clickHouseDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	// 三条内部探测固定 SQL，均只读。只传格式，不更改真实会话 readonly 特征。
	params := url.Values{"default_format": {clickHouseFormat}}
	read := func(query string) (string, error) {
		reply, err := clickHousePOST(ctx, t, query, params, 4<<10)
		if err != nil {
			return "", err
		}
		if reply.cut {
			return "", Errorf(KindProtocol, "ClickHouse probe response is too large")
		}
		_, value, _ := strings.Cut(string(reply.body), "\n")
		return strings.TrimSpace(value), nil
	}
	version, err := read(clickHouseVersionQuery)
	if err != nil {
		return Detected{}, err
	}
	if !clickHouseVersionNumber.MatchString(version) {
		return Detected{}, Errorf(KindProtocol, "invalid ClickHouse version response")
	}
	traits := make(map[string]string)
	if readonly, err := read(clickHouseReadonlyQuery); err == nil && (readonly == "0" || readonly == "1" || readonly == "2") {
		traits["session_readonly"] = readonly
	}
	if n, err := read(clickHouseReplicatedQuery); err == nil {
		if count, err := strconv.ParseUint(n, 10, 64); err == nil {
			traits["replicated"] = "no"
			if count > 0 {
				traits["replicated"] = "yes"
			}
		}
	}
	return Detected{Raw: version, Traits: traits}, nil
}

func clickHouseLines(reply httpReply) []string {
	body := bytes.TrimSuffix(completeHTTPText(reply.body, reply.cut), []byte("\n"))
	if len(body) == 0 {
		return nil
	}
	return strings.Split(string(body), "\n")
}

var clickHouseUnescape = strings.NewReplacer(`\'`, "'", `\t`, "\t", `\n`, "\n", `\r`, "\r", `\\`, `\`)
var clickHouseEscape = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

func maskClickHouseText(text string) string {
	return maskDiagnosticText(clickHouseAuthSQL.ReplaceAllString(text, "${1}***"))
}

func writeClickHouseRows(out io.Writer, t *Target, reply httpReply, limit int) error {
	lines := clickHouseLines(reply)
	if len(lines) == 0 {
		if reply.cut {
			return httpByteCut(out)
		}
		return Errorf(KindProtocol, "ClickHouse response has no TSV header")
	}
	cols := strings.Split(lines[0], "\t")
	if err := finishOutput(out, []byte(lines[0]+"\n")); err != nil {
		return err
	}
	for i, line := range lines[1:] {
		if i == limit {
			return truncateRows(out, limit)
		}
		row := strings.Split(line, "\t")
		if len(row) != len(cols) {
			return Errorf(KindProtocol, "invalid ClickHouse TSV row")
		}
		nulls := make([]bool, len(row))
		for j := range row {
			nulls[j] = row[j] == `\N`
			row[j] = maskClickHouseText(t.Redact(clickHouseUnescape.Replace(row[j])))
			if strings.EqualFold(cols[j], "query") {
				row[j] = clickHouseLiteral.ReplaceAllString(row[j], "'***'")
			}
		}
		maskClickHouseSetting(cols, row)
		maskSQLRow(cols, row, false)
		for j := range row {
			if !nulls[j] || row[j] != `\N` {
				row[j] = clickHouseEscape.Replace(row[j])
			}
		}
		if err := finishOutput(out, []byte(strings.Join(row, "\t")+"\n")); err != nil {
			return err
		}
	}
	if reply.cut {
		return httpByteCut(out)
	}
	return nil
}

func maskClickHouseSetting(columns, row []string) {
	name, value := slices.Index(columns, "name"), slices.Index(columns, "value")
	if name < 0 || value < 0 {
		return
	}
	parts := strings.FieldsFunc(strings.ToLower(row[name]), func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	})
	if slices.Contains(parts, "key") {
		row[value] = "***"
	}
}
