package pages

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"picus/internal/redact"
)

// readFixedVersion has already removed inaccessible sources, blocks and header
// fields. A file may travel further than that reader. Export only its static
// presentation, never a copy of the viewer's interactive snapshot.
type exportProjection struct {
	queries     *strings.Replacer
	identifiers map[string]bool
	refs        []string
	truncated   bool
}

func newExportProjection(sources []Source) exportProjection {
	var queries []string
	identifiers := map[string]bool{}
	for _, source := range sources {
		if source.Meta != nil {
			if query := strings.TrimSpace(source.Meta.Query); query != "" {
				// A bare expression like "up" must not rewrite "backup",
				// a timestamp or a unit elsewhere in the document.
				if len(query) <= 4 && keyPattern.MatchString(query) {
					identifiers[query] = true
				} else {
					queries = append(queries, query)
				}
			}
		}
	}
	// An appendix query can also be echoed by an old title or caption.
	slices.SortFunc(queries, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, q := range queries {
		pairs = append(pairs, q, redact.Placeholder)
	}
	return exportProjection{queries: strings.NewReplacer(pairs...), identifiers: identifiers}
}

var privateExportArgument = regexp.MustCompile("(?i)(?:^|[?&\\s;])(?:promql|logql|traceql|query|selector|args?|arguments?|params?|parameters?|command|raw)\\s*[:=]")
var exportEvidenceID = regexp.MustCompile("^(?:m[1-9][0-9]*:)?E[1-9][0-9]*$")

func (p *exportProjection) text(s string) string {
	if s == "" {
		return ""
	}
	s = markdownLink.ReplaceAllString(s, "$1")
	s = p.queries.Replace(s)
	if p.identifiers[strings.TrimSpace(s)] || IsProtocolText(s) || privateExportArgument.MatchString(s) {
		return redact.Placeholder
	}
	masked, _ := redact.String(s)
	return masked
}

func (p *exportProjection) snapshot(s Snapshot) Snapshot {
	evidence := map[string]string{}
	out := Snapshot{
		Timezone: s.Timezone, Theme: s.Theme, LayoutPreset: s.LayoutPreset,
		Header: p.header(s.Header),
		Blocks: make([]ResolvedBlock, 0, len(s.Blocks)), Sources: make([]Source, 0, len(s.Sources)),
	}
	for _, b := range s.Blocks {
		if b.State == "hidden" || b.Hidden {
			continue
		}
		view := ResolvedBlock{
			Type: b.Type, Key: b.Key, Title: p.text(b.Title), TitleKey: b.TitleKey,
			TitleParams: p.labelParams(b.TitleParams), Width: b.Width, Cover: b.Cover,
			Section: p.text(b.Section),
			Refs:    slices.Clone(b.Refs), State: b.State, Takeaway: p.text(b.Takeaway),
		}
		if sub := b.Subject; sub != nil {
			view.Subject = &BlockSubject{Object: p.text(sub.Object), Metric: p.text(sub.Metric), Window: p.text(sub.Window)}
		}
		p.truncated = b.Truncated
		p.refs = b.Refs
		if b.Data != nil {
			var data map[string]any
			if exportDecode(b.Data, &data) && data != nil {
				view.Data = p.block(b.Type, data)
				// Two displays may cite E1 from different messages. Keep
				// each stable display ref and attach only its public number.
				if len(b.Refs) == 1 && oneOf(b.Type, "table", "chart", "sparkline") {
					source, ref := b.Refs[0], str(record(data["binding"])["ref"])
					if prev, seen := evidence[source]; seen && prev != ref || len(ref) > 100 || !exportEvidenceID.MatchString(ref) {
						ref = ""
					}
					evidence[source] = ref
				}
			}
			if view.Data == nil {
				view.State = "missing"
			}
		}
		view.Truncated = p.truncated
		out.Blocks = append(out.Blocks, view)
	}
	for _, source := range s.Sources {
		view := Source{Ref: source.Ref, Kind: exportSourceKind(source.Kind)}
		if m := source.Meta; m != nil {
			meta := SourceMeta{
				CapturedAt: snapshotTimestamp(m.CapturedAt), WindowStart: snapshotTimestamp(m.WindowStart), WindowEnd: snapshotTimestamp(m.WindowEnd),
				FetchedAt: snapshotTimestamp(m.FetchedAt), StepSeconds: m.StepSeconds, Samples: m.Samples,
			}
			if oneOf(m.Kind, TopologyHistorical, TopologyReference, "show_ui") {
				meta.Kind = m.Kind
			}
			if source.Kind == "show_ui" && m.Provenance != nil {
				meta.Provenance = exportFigureProvenance(*m.Provenance)
				if meta.Provenance != nil {
					meta.Title = meta.Provenance.EvidenceRef
				}
			}
			if ds := strings.ToLower(m.Datasource); oneOf(ds, "prometheus", "loki", "tempo", "edge", "platform") || exportSourceKind(ds) != "" {
				meta.Datasource = m.Datasource
			}
			view.Meta = &meta
		}
		if ref := evidence[source.Ref]; source.Kind == "show_ui" && ref != "" && (source.Meta == nil || source.Meta.Provenance == nil) {
			if view.Meta == nil {
				view.Meta = &SourceMeta{}
			}
			view.Meta.Title = ref
		}
		out.Sources = append(out.Sources, view)
	}
	for _, w := range s.Warnings {
		out.Warnings = append(out.Warnings, Issue{Code: w.Code})
	}
	return out
}

// Keep public evidence numbers only. A malformed or unrecognized description
// stays unknown and must not inherit a binding from another display.
func exportFigureProvenance(p FigureProvenance) *FigureProvenance {
	if p.DisplayedCount < 0 || p.OriginalCount < p.DisplayedCount ||
		p.EvidenceRef != "" && (len(p.EvidenceRef) > 100 || !exportEvidenceID.MatchString(p.EvidenceRef)) {
		return nil
	}
	switch p.Origin {
	case "unknown":
		if p.Verification != "unknown" {
			return nil
		}
	case "model", "scenario":
		if p.Verification != "unverified" || p.EvidenceRef != "" {
			return nil
		}
	case "query":
		if p.Verification != "verified" || p.EvidenceRef != "" {
			return nil
		}
	case "source", "derived", "operation", "ranking":
		if p.Verification != "verified" || p.EvidenceRef == "" {
			return nil
		}
	default:
		return nil
	}
	return &p
}

// Preserve a registered kind for translated source labels, never arbitrary
// tool descriptions, access requirements, database IDs or replay parameters.
func exportSourceKind(kind string) string {
	// Evidence labels can name read tools that expose no block or scalar pick.
	// Keep this list explicit: allowing a label must never enable a data binding.
	switch kind {
	case "query_incidents", "query_devices", "query_kube", "query_apm", "query_traces", "search_traces",
		"trace_error_summary", "service_anomalies", "get_metric_capabilities", "get_host_security",
		"transport_check", "tcp_info", "get_tcp_info", "disk_usage", "get_disk_usage",
		"recent_changes", "similar_incidents", "concurrent_alerts", "search_knowledge", "read_knowledge",
		"read_result", "run_skill_tool", "load_tools", "submit_report", "delegate",
		"approval", "propose_action", "read_only_action", "get_action_status":
		return kind
	}
	if _, ok := scalarPicks[kind]; ok {
		return kind
	}
	for _, registry := range blockPicks {
		if _, ok := registry[kind]; ok {
			return kind
		}
	}
	return ""
}

func (p *exportProjection) header(h ResolvedHeader) ResolvedHeader {
	out := ResolvedHeader{
		Title: p.text(h.Title), TitleKey: h.TitleKey, Summary: p.text(h.Summary), SummaryKey: h.SummaryKey,
		Verdict: h.Verdict, Tone: h.Tone, Refs: slices.Clone(h.Refs), Impact: p.text(h.Impact),
		ReportNo: p.text(h.ReportNo), GeneratedAt: h.GeneratedAt, GeneratedBy: p.text(h.GeneratedBy), ConfirmedBy: p.text(h.ConfirmedBy),
		ConfirmedAt: snapshotTimestamp(h.ConfirmedAt), Classification: p.text(h.Classification), Review: h.Review, FooterKey: h.FooterKey,
	}
	if h.GapCount != nil {
		count := *h.GapCount
		out.GapCount = &count
	}
	if h.Period != nil {
		out.Period = &Period{Start: p.text(h.Period.Start), End: p.text(h.Period.End)}
	}
	for _, point := range h.Points {
		out.Points = append(out.Points, p.text(point))
	}
	for _, rec := range h.Recommendations {
		rec.Text, rec.Owner, rec.Due = p.text(rec.Text), p.text(rec.Owner), p.text(rec.Due)
		out.Recommendations = append(out.Recommendations, rec)
	}
	for _, badge := range h.Badges {
		p.refs = []string{badge.Ref, badge.OfRef}
		var data map[string]any
		var field ResolvedField
		if exportDecode(badge, &data) && exportDecode(p.field(data), &field) {
			out.Badges = append(out.Badges, field)
		}
	}
	return out
}

// Blocks in memory use typed slices and structs. Stored snapshots use JSON
// objects. Normalize both without converting exact integers through float64.
func exportDecode(v, dest any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(dest) == nil
}

// A permitted field name never grants permission to an arbitrary JSON subtree.
func (p *exportProjection) fields(src map[string]any, names string) map[string]any {
	out := make(map[string]any)
	for _, key := range strings.Fields(names) {
		switch v := src[key].(type) {
		case string:
			if key == "ref" || key == "of_ref" {
				if slices.Contains(p.refs, v) {
					out[key] = v
				}
			} else {
				out[key] = p.text(v)
			}
		case bool, json.Number, float64:
			out[key] = v
		case nil:
			if _, ok := src[key]; ok {
				out[key] = nil
			}
		}
	}
	return out
}

func (p *exportProjection) rows(dst, src map[string]any, key, fields string, project func(map[string]any, map[string]any)) {
	items := list(src[key])
	if items == nil {
		return
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		row := record(item)
		if row == nil {
			p.truncated = true
			continue
		}
		view := p.fields(row, fields)
		if project != nil {
			project(view, row)
		}
		out = append(out, view)
	}
	dst[key] = out
}

func (p *exportProjection) strings(dst, src map[string]any, names string) {
	for _, key := range strings.Fields(names) {
		if values := list(src[key]); values != nil {
			out := make([]string, 0, len(values))
			for _, item := range values {
				value, ok := item.(string)
				if !ok || key == "refs" && !slices.Contains(p.refs, value) {
					continue
				}
				out = append(out, p.text(value))
			}
			dst[key] = out
		}
	}
}

const exportMetricParams = "prefix quantile suffix metric at"

func (p *exportProjection) labelParams(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	params := map[string]string{}
	for _, key := range strings.Fields(exportMetricParams) {
		if v, ok := src[key]; ok {
			params[key] = p.text(v)
		}
	}
	return params
}

const exportFieldKeys = "label label_key ref pick of_ref value unit polarity state"

func (p *exportProjection) field(row map[string]any) map[string]any {
	view := p.fields(row, exportFieldKeys)
	p.fieldDetails(view, row)
	return view
}

func (p *exportProjection) fieldDetails(view, row map[string]any) {
	if isPrivateExportField(str(row["label"])) {
		view["value"], view["state"] = nil, "missing"
		p.truncated = true
		return
	}
	if params := record(row["label_params"]); params != nil {
		view["label_params"] = p.fields(params, exportMetricParams)
	}
	if c := record(row["compare"]); c != nil {
		view["compare"] = p.fields(c, "kind label_key ref value unit delta delta_unit direction tone")
	}
	if _, ok := view["value"]; !ok {
		view["value"], view["state"] = nil, "missing"
	}
}

var privateExportField = regexp.MustCompile("(?i)password|passwd|passphrase|credential|cookie|secret|token|authorization|api.?key|access.?key|private.?key|promql|logql|traceql|" +
	"^(?:pwd|auth|args?|arguments?|tool_args|params?|parameters?|command|request_id|raw|raw_.*|query|query_text|selector|sql|url|explore_url|href|path|__proto__|constructor|prototype)$|" +
	"密码|密碼|密钥|密鑰|凭据|憑據|口令|令牌|查询原文|查詢原文")

// Match only field names, not the displayed values of ordinary columns.
// Keep the compatibility filter in web/src/pages/reports/exportPlan.ts in sync.
func isPrivateExportField(name string) bool {
	return privateExportField.MatchString(strings.TrimSpace(name))
}
