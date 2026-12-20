// Package agenttools holds the read-only tools the agent gives the model: metrics, logs, traces,
// service health, devices, incidents, the knowledge base and the topology.
//
// The tools do not talk to Prometheus, Loki or the database themselves. They call the GET routes
// of the platform's own modules in process, through the handler httpapi.ReadOnly builds, as the
// user the run acts for. That reuses the parameter checks, the limits and the error wording of
// those routes, and a tool can never see more than the console would show that user. What comes
// back is boiled down for the model: statistics and a thin sample instead of every point, the
// worst spans instead of all of them, and always the time window that was really queried.
package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Topology is the topology module's read-only view for the agent.
type Topology interface {
	// Query walks the topology from a node within the configured limits, nearest first, or gives the overview when q.Node is "".
	Query(ctx context.Context, user auth.User, q agent.TopologyQuery) (json.RawMessage, error)
	// Impact returns what depends on the node, nearest first, at most the configured number of nodes.
	Impact(ctx context.Context, user auth.User, node string) (json.RawMessage, error)
}

// Builtin returns the read-only tools backed by the platform's own modules, judging their results
// by the default rules. api is httpapi.ReadOnly(...).
func Builtin(api http.Handler, topology Topology, now func() time.Time) []agent.Tool {
	return BuiltinWith(api, topology, now, DefaultVerdicts())
}

// BuiltinWith is Builtin with the rules by which a query result is reduced to a conclusion.
func BuiltinWith(api http.Handler, topology Topology, now func() time.Time, verdicts Verdicts) []agent.Tool {
	if now == nil {
		now = time.Now
	}
	t := &toolset{api: api, topology: topology, now: now, templates: newTemplateCache(), verdicts: verdicts.withDefaults()}
	return []agent.Tool{
		t.queryPromQL(),
		t.getMetricCapabilities(),
		t.queryLogQL(),
		t.logStats(),
		t.logOverview(),
		t.logSamples(),
		t.serviceAnomalies(),
		t.traceErrorSummary(),
		t.getRCACandidates(),
		t.queryTraces(),
		t.getTrace(),
		t.getServiceOverview(),
		t.queryAPM(),
		t.queryDevices(),
		t.queryIncidents(),
		t.similarIncidents(),
		t.searchKnowledge(),
		t.readKnowledge(),
		t.findDefinition(),
		t.findReferences(),
		t.readCode(),
		t.searchCode(),
		t.codeCalls(),
		t.codeImports(),
		t.compareVersions(),
		t.repoVersions(),
		t.versionCommits(),
		t.commitDetail(),
		t.traceVersions(),
		t.getTopology(),
		t.queryKube(),
		t.getRestarts(),
		t.getHostSecurity(),
	}
}

// Investigation creates the investigation-only tools once per run. The coordinator and
// its specialists share the returned tools, including each tool's own call allowance.
func Investigation(api http.Handler) []agent.Tool {
	return investigationTools(api, nil)
}

type replayAnswer = func(string) func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)

// InvestigationReplay substitutes recorded answers only after validation and rate limiting.
func InvestigationReplay(answer replayAnswer) []agent.Tool {
	return investigationTools(nil, answer)
}

func investigationTools(api http.Handler, replay replayAnswer) []agent.Tool {
	t := &toolset{api: api}
	return []agent.Tool{t.tcpInfo(replay), t.diskUsage(replay)}
}

// SkillToolNames lists valid platform references for skill metadata. A skill's suggestions
// do not grant access to investigation tools in other kinds of runs.
func SkillToolNames(builtin []agent.Tool) []string {
	tools := slices.Concat(builtin, Investigation(nil))
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

type toolset struct {
	api       http.Handler
	topology  Topology
	now       func() time.Time
	templates *templateCache
	verdicts  Verdicts
}

// declaration is what a run sees of a tool it has not loaded, and the roles that always get the
// tool whole: agent.Tool.Brief and agent.Tool.Resident.
type declaration struct {
	brief    string
	resident []string
}

// brief declares a tool by one sentence, resident for the roles given.
func brief(text string, resident ...string) declaration {
	return declaration{brief: text, resident: resident}
}

// tool fills in what every built-in tool shares.
func tool(name, category string, tags []string, decl declaration, description, schema string, run func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	return agent.Tool{
		Name: name, Brief: decl.brief, Resident: decl.resident,
		Category: category, Tags: tags,
		Description: description, Schema: json.RawMessage(schema),
		MinRole: "viewer", Source: "builtin", Run: run,
		ReadOnly: true, // every built-in tool only reads, through GET routes
	}
}

func userError(format string, args ...any) error {
	return &agent.UserError{Message: fmt.Sprintf(format, args...)}
}

// knowledgeTool is tool for the tools that read the knowledge base (documents, code repositories,
// their symbols and history): switched off together where a person turns the knowledge base off.
func knowledgeTool(name, category string, tags []string, decl declaration, description, schema string, run func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	t := tool(name, category, tags, decl, description, schema, run)
	t.Capability = agent.CapabilityKnowledge
	return t
}

// decodeArgs reads the arguments strictly: a misspelled name is reported to the model instead of
// being silently ignored, which would make it believe a filter was applied.
func decodeArgs(raw json.RawMessage, into any) error {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || string(trimmed) == "null" {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		// encoding/json says: json: unknown field "x". Name the fields the tool takes, so the
		// model can correct the call instead of guessing again.
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return userError("参数有误：不认识的字段 %s；这个工具可用的字段：%s", field, strings.Join(argFields(into), "、"))
		}
		return userError("参数有误：%v", err)
	}
	return nil
}

// argFields lists the JSON names of the arguments struct into points at.
func argFields(into any) []string {
	t := reflect.TypeOf(into)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var names []string
	if t.Kind() != reflect.Struct {
		return names
	}
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}

// get calls a GET route of the platform in process as user and decodes the JSON answer into out.
// A failure the route explains ({"error": "..."}) becomes an *agent.UserError carrying that text.
func (t *toolset) get(ctx context.Context, user auth.User, path string, query url.Values, out any) error {
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(httpapi.WithUser(ctx, user), http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	t.api.ServeHTTP(rec, req)
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec.Code/100 != 2 {
		var body struct {
			Error  string                     `json:"error"`
			Code   string                     `json:"code"`
			Params map[string]json.RawMessage `json:"params"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &body) == nil && body.Error != "" {
			return &routeError{err: &agent.UserError{Message: failureKind(rec.Code) + body.Error}, status: rec.Code, code: body.Code, params: body.Params}
		}
		return &routeError{err: fmt.Errorf("internal route %s answered %d without a reason", path, rec.Code), status: rec.Code}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		return fmt.Errorf("internal route %s answered something unreadable: %w", path, err)
	}
	return nil
}

// failureKind leads the reason a route gave for a failure with what kind it is, so neither the model
// nor a person can take a failed query for one that found nothing: the source could not answer, the
// query was wrong, or the user may not read it.
func failureKind(status int) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "权限不足："
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return "查询有误："
	case status >= http.StatusInternalServerError:
		return "数据源不可用："
	}
	return ""
}

type routeError struct {
	err    error
	status int
	code   string
	params map[string]json.RawMessage
}

func (e *routeError) Error() string { return e.err.Error() }
func (e *routeError) Unwrap() error { return e.err }

// marshal writes compact JSON without HTML escaping, which would turn > and & in queries and log
// lines into > and make them harder for the model to read.
func marshal(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// result packs a value and its one-line summary.
func result(v any, summary string) (agent.ToolResult, error) {
	content, err := marshal(v)
	if err != nil {
		return agent.ToolResult{}, err
	}
	res := agent.ToolResult{Content: content, Summary: summary}
	switch {
	case NoData(summary):
		res.Observation = agent.ObservationNoData
	case PartialScan(summary):
		res.Observation = agent.ObservationPartialScan
	}
	return res, nil
}

// digestOf makes an agent.Tool.Digest out of f, which reads the result as the tool wrote it (JSON
// decoded into T) and returns the short view to give instead (nil: give it as it is) or a
// conclusion ("" for none). A content that does not decode, a view no shorter than the content,
// and results given in full by the rules (Verdicts.Off) are left as they are.
func digestOf[T any](verdicts Verdicts, f func(v *T) (short any, conclusion string)) func(string) (string, string, bool) {
	return func(content string) (string, string, bool) {
		var v T
		if verdicts.Off || json.Unmarshal([]byte(content), &v) != nil {
			return "", "", false
		}
		short, conclusion := f(&v)
		if conclusion != "" {
			return "", conclusion, true
		}
		if short == nil {
			return "", "", false
		}
		raw, err := marshal(short)
		if err != nil || len(raw) >= len(content) {
			return "", "", false
		}
		return raw, "", true
	}
}

// ---- time windows ----

// timeArgs are the window arguments the query tools share.
type timeArgs struct {
	LookbackMinutes *int   `json:"lookback_minutes"`
	Start           string `json:"start"`
	End             string `json:"end"`
}

// window is a resolved query window at whole-second precision, so what is echoed to the model is
// exactly what the route was asked.
type window struct{ start, end time.Time }

func (w window) span() *agent.Span { return &agent.Span{Start: w.start, End: w.end} }

// withSpan records the window alongside a successful result.
func (w window) withSpan(res agent.ToolResult, err error) (agent.ToolResult, error) {
	if err == nil {
		res.Span = w.span()
	}
	return res, err
}

func (w window) values(q url.Values) {
	q.Set("start", strconv.FormatInt(w.start.Unix(), 10))
	q.Set("end", strconv.FormatInt(w.end.Unix(), 10))
}

type windowOut struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

func (w window) out() windowOut {
	return windowOut{w.start.Format(time.RFC3339), w.end.Format(time.RFC3339)}
}

func parseTime(name, value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, userError("%s 需要是 RFC3339，例如 2026-11-13T02:00:00+08:00", name)
	}
	return parsed, nil
}

// resolveWindow turns lookback_minutes / start / end into a window. end defaults to now and start
// to end minus the lookback (defaultLookback minutes when none is given).
func (t *toolset) resolveWindow(a timeArgs, defaultLookback int) (window, error) {
	end := t.now()
	if a.End != "" {
		parsed, err := parseTime("end", a.End)
		if err != nil {
			return window{}, err
		}
		end = parsed
	}
	end = end.Truncate(time.Second)
	if a.LookbackMinutes != nil && a.Start != "" {
		return window{}, userError("start 和 lookback_minutes 只能给一个")
	}
	var start time.Time
	if a.Start != "" {
		parsed, err := parseTime("start", a.Start)
		if err != nil {
			return window{}, err
		}
		start = parsed.Truncate(time.Second)
	} else {
		minutes := defaultLookback
		if a.LookbackMinutes != nil {
			minutes = *a.LookbackMinutes
		}
		start = end.Add(-time.Duration(minutes) * time.Minute)
	}
	return window{start, end}, nil
}

// location is the zone used for every time shown to the model: the one of the clock.
func (t *toolset) location() *time.Location { return t.now().Location() }

func (t *toolset) formatMillis(ms float64) string {
	return time.UnixMicro(int64(ms * 1000)).In(t.location()).Format(time.RFC3339)
}

func (t *toolset) formatTime(v time.Time) string { return v.In(t.location()).Format(time.RFC3339) }

func (t *toolset) formatTimePtr(v *time.Time) string {
	if v == nil || v.IsZero() {
		return ""
	}
	return t.formatTime(*v)
}

// ---- small helpers ----

// number renders a float for the model: six significant digits, no exponent, null for NaN/Inf.
func number(v float64) any {
	if v != v || v > 1.7976931348623157e308 || v < -1.7976931348623157e308 {
		return nil
	}
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 6, 64), 64)
	return json.Number(strconv.FormatFloat(rounded, 'f', -1, 64))
}

func numberPtr(v *float64) any {
	if v == nil {
		return nil
	}
	return number(*v)
}

// clip cuts s to max runes and says how long it was.
func clip(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + fmt.Sprintf("…[已截断，原文 %d 字符]", len(runes))
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// sampleIndexes picks count indexes spread evenly over n items, always including the first and last.
func sampleIndexes(n, count int) []int {
	if n <= count {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	out := make([]int, count)
	for i := range out {
		out[i] = i * (n - 1) / (count - 1)
	}
	return out
}
