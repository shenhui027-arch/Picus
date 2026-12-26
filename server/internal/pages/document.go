// Package pages validates page documents and freezes their authorized inputs for rendering.
package pages

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/textutil"
)

const (
	MaxDocumentBytes   = 16 * 1024
	pageBlockLimit     = 15
	chartTitleLimit    = 48
	MaxSnapshotBytes   = 256 * 1024
	headerTitleLimit   = 80
	headerSummaryLimit = 240
	headerPointsLimit  = 3
	headerBadgeLimit   = 4
	textBlockLimit     = 2
	textBodyLimit      = 200
	englishBodyLimit   = 120
	reportActionLimit  = 200
	reportFindingLimit = 300

	// Publishers must leave room for the template before appending figures or excerpts.
	MaxPageBlocks     = pageBlockLimit
	MaxPageTextBlocks = textBlockLimit
)

type Document struct {
	Header       Header  `json:"header"`
	Blocks       []Block `json:"blocks"`
	Theme        string  `json:"theme,omitempty"`
	LayoutPreset string  `json:"layout_preset,omitempty"`
	// Language is used for resolved notices and is supplied at validation time.
	language string
	// A report supplies the site's location and uses the incident period as its chart highlight.
	reportLocation *time.Location
}

type Header struct {
	Title      string   `json:"title,omitempty"`
	TitleKey   string   `json:"title_key,omitempty"`
	Summary    string   `json:"summary,omitempty"`
	SummaryKey string   `json:"summary_key,omitempty"`
	Points     []string `json:"points,omitempty"`
	Tone       string   `json:"tone,omitempty"`
	Refs       []string `json:"refs,omitempty"`
	Badges     []Field  `json:"badges,omitempty"`
}

type Field struct {
	Label    string            `json:"label,omitempty"`
	LabelKey string            `json:"label_key,omitempty"`
	Ref      string            `json:"ref"`
	Pick     string            `json:"pick"`
	Series   map[string]string `json:"series,omitempty"`
	Unit     string            `json:"unit,omitempty"`
	Of       *Field            `json:"of,omitempty"`
}

type Item struct {
	Label     string            `json:"label,omitempty"`
	LabelKey  string            `json:"label_key,omitempty"`
	Ref       string            `json:"ref,omitempty"`
	Pick      string            `json:"pick,omitempty"`
	Series    map[string]string `json:"series,omitempty"`
	Unit      string            `json:"unit,omitempty"`
	Of        *Field            `json:"of,omitempty"`
	Text      string            `json:"text,omitempty"`
	Result    string            `json:"result,omitempty"`
	Refs      []string          `json:"refs,omitempty"`
	Kind      string            `json:"kind,omitempty"`
	Title     string            `json:"title,omitempty"`
	Command   string            `json:"command,omitempty"`
	RequestID int64             `json:"request_id,omitempty"`
	BeforeRef string            `json:"before_ref,omitempty"`
	AfterRef  string            `json:"after_ref,omitempty"`
	Direction string            `json:"direction,omitempty"`
	Compare   map[string]Field  `json:"compare,omitempty"`
}

type Pair struct {
	Key      string `json:"key,omitempty"`
	LabelKey string `json:"label_key,omitempty"`
	Text     string `json:"text,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Pick     string `json:"pick,omitempty"`
}

type EvidenceRow struct {
	Ref     string `json:"ref"`
	Finding string `json:"finding,omitempty"`
}

type Verdict struct {
	ID     string   `json:"id"`
	Status string   `json:"status"`
	Reason string   `json:"reason,omitempty"`
	Refs   []string `json:"refs,omitempty"`
}

type Column struct {
	Key   string `json:"key"`
	Label string `json:"label,omitempty"`
}

type Mark struct {
	Ref   string `json:"ref"`
	Index int    `json:"index"`
	Label string `json:"label"`
}

type Sort struct {
	Key       string `json:"key"`
	Direction string `json:"direction"`
}

type Block struct {
	Type         string              `json:"type"`
	Key          string              `json:"key,omitempty"`
	Title        string              `json:"title,omitempty"`
	TitleKey     string              `json:"title_key,omitempty"`
	Width        string              `json:"width,omitempty"`
	Fold         bool                `json:"fold,omitempty"`
	Cover        bool                `json:"cover,omitempty"`
	Ref          string              `json:"ref,omitempty"`
	Pick         string              `json:"pick,omitempty"`
	Body         string              `json:"body,omitempty"`
	Tone         string              `json:"tone,omitempty"`
	Kind         string              `json:"kind,omitempty"`
	Center       string              `json:"center,omitempty"`
	Unit         string              `json:"unit,omitempty"`
	Orientation  string              `json:"orientation,omitempty"`
	Palette      string              `json:"palette,omitempty"`
	Stack        bool                `json:"stack,omitempty"`
	Depth        int                 `json:"depth,omitempty"`
	Limit        int                 `json:"limit,omitempty"`
	Refs         []string            `json:"refs,omitempty"`
	Sources      []string            `json:"sources,omitempty"`
	Points       []string            `json:"points,omitempty"`
	Items        []Item              `json:"items,omitempty"`
	Pairs        []Pair              `json:"pairs,omitempty"`
	EvidenceRows []EvidenceRow       `json:"-"`
	Rows         []int               `json:"-"`
	Verdicts     []Verdict           `json:"verdicts,omitempty"`
	Columns      []Column            `json:"columns,omitempty"`
	Series       []map[string]string `json:"series,omitempty"`
	ThresholdRef *Field              `json:"threshold_ref,omitempty"`
	SecondaryRef *Field              `json:"secondary_ref,omitempty"`
	ChartStats   bool                `json:"chart_stats,omitempty"`
	Highlight    json.RawMessage     `json:"highlight,omitempty"`
	Marks        []Mark              `json:"marks,omitempty"`
	Sort         *Sort               `json:"sort,omitempty"`
	exploreURL   string              // trusted report publication metadata, not part of the document DSL
}

type blockAlias Block

func (b Block) MarshalJSON() ([]byte, error) {
	var rows any
	if len(b.EvidenceRows) > 0 {
		rows = b.EvidenceRows
	}
	if len(b.Rows) > 0 {
		if rows != nil || b.Type != "log_excerpt" {
			return nil, Issue{Code: "schema_invalid", Hint: "unexpected rows"}
		}
		rows = b.Rows
	}
	return json.Marshal(struct {
		blockAlias
		Rows any `json:"rows,omitempty"`
	}{blockAlias(b), rows})
}

func (b *Block) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	var in struct {
		blockAlias
		Rows json.RawMessage `json:"rows"`
	}
	var kind string
	_ = json.Unmarshal(fields["type"], &kind)
	allowed, ok := blockFields[kind]
	if !ok {
		return Issue{At: "type", Code: "schema_invalid", Hint: "unknown block type"}
	}
	if err := checkFields(fields, "type key title title_key width fold cover "+allowed); err != nil {
		return err
	}
	if err := strictJSON(raw, &in); err != nil {
		return err
	}
	if kind == "chart" {
		for _, field := range []struct{ key, allowed string }{
			{"threshold_ref", "label ref pick series unit"},
			{"secondary_ref", "ref pick unit"},
			{"highlight", "ids text start end"},
		} {
			rawField := bytes.TrimSpace(fields[field.key])
			if len(rawField) == 0 || rawField[0] != '{' {
				continue
			}
			var nested map[string]json.RawMessage
			if err := json.Unmarshal(rawField, &nested); err != nil {
				return atIssue(field.key, err)
			}
			if err := checkFields(nested, field.allowed); err != nil {
				return atIssue(field.key, err)
			}
		}
	}
	if rawItems := fields["items"]; len(rawItems) > 0 {
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(rawItems, &items); err != nil {
			return err
		}
		for i, item := range items {
			if err := checkFields(item, itemFields[in.Type]); err != nil {
				return atIssue(fmt.Sprintf("items[%d]", i), err)
			}
		}
	}
	*b = Block(in.blockAlias)
	if len(in.Rows) > 0 {
		if b.Type == "evidence" {
			return strictJSON(in.Rows, &b.EvidenceRows)
		}
		return strictJSON(in.Rows, &b.Rows)
	}
	return nil
}

func strictJSON(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func (d *Document) UnmarshalJSON(raw []byte) error {
	if len(raw) > MaxDocumentBytes {
		return Issue{Code: "schema_invalid", Hint: "document exceeds 16 KiB"}
	}
	type alias Document
	return strictJSON(raw, (*alias)(d))
}

var blockFields = map[string]string{
	"stats":         "items",
	"ranking":       "ref pick limit verdicts",
	"timeline":      "sources marks",
	"sparkline":     "ref series unit threshold_ref highlight chart_stats",
	"topology":      "ref center depth highlight",
	"evidence":      "rows",
	"checklist":     "items",
	"kv":            "pairs",
	"table":         "ref pick columns sort limit",
	"text":          "body refs",
	"callout":       "points refs tone",
	"scorecard":     "ref pick",
	"comparison":    "items",
	"action_list":   "items",
	"waterfall":     "ref pick highlight",
	"log_excerpt":   "ref pick rows highlight",
	"chart":         "kind ref pick series unit limit orientation palette highlight threshold_ref secondary_ref stack chart_stats",
	"visual_canvas": "ref pick",
	"compare_card":  "ref pick",
	"what_if":       "ref pick",
}

var itemFields = map[string]string{
	"stats":       "label label_key ref pick series unit of compare",
	"checklist":   "text label_key result refs",
	"comparison":  "label label_key before_ref after_ref pick unit direction",
	"action_list": "kind title refs command request_id",
}

func checkFields(fields map[string]json.RawMessage, allowed string) error {
	ok := strings.Fields(allowed)
	names := make([]string, 0, len(fields))
	for field := range fields {
		names = append(names, field)
	}
	slices.Sort(names)
	for _, field := range names {
		if !slices.Contains(ok, field) {
			return Issue{At: field, Code: "schema_invalid", Hint: "field is not allowed"}
		}
	}
	return nil
}

type Issue struct {
	At   string `json:"at"`
	Code string `json:"code"`
	Hint string `json:"hint,omitempty"`
}

func (e Issue) Error() string { return fmt.Sprintf("%s: %s (%s)", e.At, e.Code, e.Hint) }

func oneOf(value string, choices ...string) bool { return slices.Contains(choices, value) }
func within(n, low, high int) bool               { return low <= n && n <= high }
func present(s string) bool                      { return strings.TrimSpace(s) != "" }
func short(s string, n int) bool                 { return utf8.RuneCountInString(s) <= n }

var (
	refPattern       = regexp.MustCompile(`^(?:E[1-9][0-9]*|m[1-9][0-9]*:E[1-9][0-9]*|[a-z][a-z0-9_]*:[a-zA-Z0-9_.-]+)$`)
	keyPattern       = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
	markdownLink     = regexp.MustCompile(`!?\[([^\]\r\n]*)\]\(([^)\r\n]*)\)`)
	unwantedMarkdown = regexp.MustCompile(`(?mi)<[!/a-z]|^\s*\[[^\]]+\]:|!\[|\]\s*\[`)
	toolCallMarkup   = regexp.MustCompile(`(?i)<\s*/?\s*(?:tool_calls?|function_call)(?:\s|>)`)
	jsonFence        = regexp.MustCompile("(?mi)^\\s*(?:`{3,}|~{3,})[ \\t]*json\\b")
	jsonObjectField  = regexp.MustCompile(`\{\s*"[^"\r\n]*"\s*:`)
)

// IsProtocolText reports serialized calls or JSON embedded in prose. Check before converting to
// safe Markdown or clipping excerpts, which could obscure the original delimiters.
func IsProtocolText(s string) bool {
	s = strings.TrimSpace(html.UnescapeString(strings.ReplaceAll(s, "‹", "<")))
	if s == "" {
		return false
	}
	if _, complete := textutil.DSMLStart(s); complete || toolCallMarkup.MatchString(s) ||
		jsonFence.MatchString(s) || jsonObjectField.MatchString(s) {
		return true
	}
	return (s[0] == '{' || s[0] == '[') && json.Valid([]byte(s))
}

func validLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(raw, "/") ||
		strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\ \t\r\n") {
		return false
	}
	route, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if !oneOf(route, "incidents", "reports", "investigations", "inspections", "topology", "services", "explore", "traces", "devices", "kube", "approvals", "knowledge", "workflows", "assistant") {
		return false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == ".." || segment == "." {
			return false
		}
	}
	return true
}

func safeMarkdown(s string) bool {
	if unwantedMarkdown.MatchString(s) {
		return false
	}
	for _, link := range markdownLink.FindAllStringSubmatch(s, -1) {
		if !validLink(link[2]) {
			return false
		}
	}
	return true
}

// SafeText makes older prose fit the restricted Markdown contract, preserving a link's label.
func SafeText(s string) string {
	s = markdownLink.ReplaceAllStringFunc(s, func(raw string) string {
		return markdownLink.FindStringSubmatch(raw)[1]
	})
	return strings.NewReplacer("<", "‹", ">", "›", "![", "[", "][", "] [", "]:", "]：").Replace(s)
}

func validRef(ref string) bool { return len(ref) <= 100 && refPattern.MatchString(ref) }

func validSelectors(labels map[string]string) bool {
	for k, v := range labels {
		if !keyPattern.MatchString(k) || !present(v) || !short(v, 150) {
			return false
		}
	}
	return len(labels) <= 12
}

func validLabel(text, key string, limit int) bool {
	if key != "" {
		return text == "" && keyPattern.MatchString(key)
	}
	return short(text, limit)
}

func validField(f Field, denominator bool) bool {
	return validRef(f.Ref) && present(f.Pick) && short(f.Pick, 64) &&
		validLabel(f.Label, f.LabelKey, 32) && short(f.Unit, 24) && validSelectors(f.Series) &&
		(f.Of == nil || denominator && validField(*f.Of, false))
}

func blockTitleLimit(kind, language string) int {
	if kind == "callout" {
		return 30
	}
	// A chart or frozen GenUI figure is named by what it plots, and names run longer than prose titles.
	if oneOf(kind, "chart", "visual_canvas", "compare_card", "what_if") {
		return chartTitleLimit
	}
	if language == "en" {
		return 32
	}
	return 16
}

func validateBlock(b Block, language string, report bool) error {
	bad := func(at, hint string) error { return Issue{At: at, Code: "schema_invalid", Hint: hint} }
	titleLimit := blockTitleLimit(b.Type, language)
	if IsProtocolText(b.Title) {
		return bad("title", "use prose without tool calls or raw JSON")
	}
	if !validLabel(b.Title, b.TitleKey, titleLimit) {
		return bad("title", fmt.Sprintf("use a title of at most %d characters or a title_key", titleLimit))
	}
	if !oneOf(b.Width, "", "full", "half", "two-thirds", "one-third") {
		return bad("width", "unsupported width")
	}
	for _, ref := range append(slices.Clone(b.Refs), b.Sources...) {
		if !validRef(ref) {
			return bad("ref", "invalid source reference")
		}
	}
	if b.Ref != "" && !validRef(b.Ref) {
		return bad("ref", "invalid source reference")
	}
	if b.ThresholdRef != nil && !validField(*b.ThresholdRef, false) {
		return bad("threshold_ref", "threshold requires a registered scalar")
	}
	if _, err := parseHighlight(b.Highlight); err != nil {
		return err
	}
	if len(b.Series) > 4 {
		return bad("series", "at most four selectors")
	}
	for _, series := range b.Series {
		if !validSelectors(series) {
			return bad("series", "invalid label selector")
		}
	}
	for _, item := range b.Items {
		for _, ref := range item.Refs {
			if !validRef(ref) {
				return bad("items.refs", "invalid source reference")
			}
		}
	}
	switch b.Type {
	case "stats":
		if !within(len(b.Items), 2, 4) && !(report && b.Key == "metrics" && len(b.Items) == 1) {
			return bad("items", "stats requires two to four items")
		}
		for _, i := range b.Items {
			f := Field{Label: i.Label, LabelKey: i.LabelKey, Ref: i.Ref, Pick: i.Pick, Series: i.Series, Unit: i.Unit, Of: i.Of}
			if (!present(i.Label) && i.LabelKey == "") || !validField(f, true) {
				return bad("items", "each stat requires a label and a valid ref and pick")
			}
			for kind, ref := range i.Compare {
				if !slices.Contains(kpiCompareOrder, kind) || !validField(ref, false) {
					return bad("items.compare", "comparison requires a recognized kind and a scalar reference")
				}
			}
		}
	case "ranking":
		if !within(b.Limit, 1, 20) {
			return bad("limit", "ranking limit must be 1 to 20")
		}
		seen := map[string]bool{}
		for _, v := range b.Verdicts {
			if !present(v.ID) || seen[v.ID] || !oneOf(v.Status, "adopted", "excluded", "undecided") ||
				(v.Status == "excluded" && len(v.Refs) == 0) || !short(v.Reason, 60) {
				return bad("verdicts", "invalid verdict or excluded candidate without evidence")
			}
			seen[v.ID] = true
		}
	case "timeline":
		if !within(len(b.Sources), 1, 20) || len(b.Marks) > 20 {
			return bad("sources", "timeline requires sources and at most 20 marks")
		}
		for _, m := range b.Marks {
			if m.Index < 0 || !slices.Contains(b.Sources, m.Ref) || !present(m.Label) || !short(m.Label, 24) {
				return bad("marks", "time mark must name an existing source point and a short label")
			}
		}
	case "sparkline":
		if b.Ref == "" || !within(len(b.Series), 1, 3) {
			return bad("series", "sparkline requires one to three series selectors")
		}
	case "topology":
		if !present(b.Center) || !within(b.Depth, 1, 2) {
			return bad("center", "topology requires a center and one or two hops")
		}
	case "evidence":
		if !within(len(b.EvidenceRows), 1, 20) {
			return bad("rows", "evidence requires one to 20 rows")
		}
		limit := 60
		if report && b.Key == "evidence" {
			limit = reportFindingLimit
		}
		for _, r := range b.EvidenceRows {
			if !validRef(r.Ref) || !short(r.Finding, limit) {
				return bad("rows", fmt.Sprintf("invalid evidence reference or finding exceeds %d characters", limit))
			}
		}
	case "checklist":
		if !within(len(b.Items), 1, 8) {
			return bad("items", "checklist requires one to eight items")
		}
		for _, i := range b.Items {
			if (!present(i.Text) && i.LabelKey == "") || !validLabel(i.Text, i.LabelKey, 60) ||
				!oneOf(i.Result, "pass", "fail", "unknown") ||
				(i.Result != "unknown" && len(i.Refs) == 0) {
				return bad("items", "pass and fail require evidence references")
			}
		}
	case "kv":
		if !within(len(b.Pairs), 1, 12) {
			return bad("pairs", "kv requires one to 12 pairs")
		}
		for _, p := range b.Pairs {
			if (!present(p.Key) && p.LabelKey == "") || !validLabel(p.Key, p.LabelKey, 32) || !short(p.Text, 60) ||
				!((present(p.Text) && p.Ref == "" && p.Pick == "") ||
					(p.Text == "" && validRef(p.Ref) && present(p.Pick))) {
				return bad("pairs", "pair must supply either a label and text or ref and pick")
			}
		}
	case "table":
		if !within(len(b.Columns), 1, 6) || !within(b.Limit, 0, 20) {
			return bad("columns", "table supports one to six columns and at most 20 rows")
		}
		keys := map[string]bool{}
		for _, c := range b.Columns {
			if !keyPattern.MatchString(c.Key) || !short(c.Label, 32) || keys[c.Key] {
				return bad("columns", "invalid or duplicate column")
			}
			keys[c.Key] = true
		}
		if b.Sort != nil && (!keys[b.Sort.Key] || !oneOf(b.Sort.Direction, "asc", "desc")) {
			return bad("sort", "sort requires a selected column and asc or desc")
		}
	case "text":
		if IsProtocolText(b.Body) {
			return bad("body", "use prose without tool calls or raw JSON")
		}
		ok := short(b.Body, textBodyLimit)
		if language == "en" {
			ok = len(strings.Fields(b.Body)) <= englishBodyLimit
		}
		if b.Key == "context" && b.Fold && slices.ContainsFunc(b.Refs, func(ref string) bool { return strings.HasPrefix(ref, "report:") }) {
			ok = true // saved investigation prose is bounded by MaxDocumentBytes
		}
		if postmortemProse(b) {
			ok = true // a postmortem's root cause and lessons, bounded by MaxDocumentBytes
		}
		if !present(b.Body) || !ok || !safeMarkdown(b.Body) {
			return bad("body", "use nonempty Markdown up to 200 characters (120 words in English), with only console links")
		}
	case "callout":
		if (!present(b.Title) && b.TitleKey == "") || len(b.Points) > 2 || !oneOf(b.Tone, "", "ok", "warn", "bad", "info") {
			return bad("points", "callout requires a title, at most two points and a supported tone")
		}
		for _, p := range b.Points {
			if IsProtocolText(p) {
				return bad("points", "use prose without tool calls or raw JSON")
			}
			if !present(p) || !short(p, headerSummaryLimit) {
				return bad("points", "callout points must be short")
			}
		}
	case "comparison":
		if !within(len(b.Items), 1, 5) {
			return bad("items", "comparison requires one to five items")
		}
		for _, i := range b.Items {
			if (!present(i.Label) && i.LabelKey == "") || !validLabel(i.Label, i.LabelKey, 32) || !validRef(i.BeforeRef) || !validRef(i.AfterRef) ||
				!present(i.Pick) || !present(i.Unit) || !short(i.Unit, 24) ||
				!oneOf(i.Direction, "lower_better", "higher_better", "neutral") {
				return bad("items", "comparison requires matching references, unit and direction")
			}
		}
	case "action_list":
		if !within(len(b.Items), 1, 8) {
			return bad("items", "action list requires one to eight items")
		}
		for _, i := range b.Items {
			limit := 24
			if report && b.Key == "actions" && i.Kind == "manual" {
				limit = reportActionLimit
			}
			if !oneOf(i.Kind, "read_only", "approval", "manual") || !present(i.Title) || !short(i.Title, limit) ||
				(i.Kind != "read_only" && i.Command != "") || (i.Kind != "approval" && i.RequestID != 0) || i.RequestID < 0 ||
				((i.Kind == "approval" || i.Command != "") && len(i.Refs) == 0) {
				return bad("items", "action must be a supported recommendation with registered parameters")
			}
		}
	case "log_excerpt":
		if len(b.Rows) > 8 {
			return bad("rows", "at most eight log lines")
		}
		seen := map[int]bool{}
		for _, row := range b.Rows {
			if row < 0 || seen[row] {
				return bad("rows", "invalid or duplicate log line index")
			}
			seen[row] = true
		}
	case "chart":
		if !oneOf(b.Kind, "line", "area", "bar", "stacked_bar", "pie", "donut", "heatmap", "gauge", "progress", "scatter", "sankey") ||
			!oneOf(b.Orientation, "", "horizontal", "vertical") || !within(b.Limit, 0, 120) {
			return bad("kind", "unsupported chart kind, orientation or limit")
		}
		if oneOf(b.Kind, "line", "area") && (len(b.Series) > 3 || b.Limit > 0 && b.Limit < 4) {
			return bad("series", "line and area support up to three series and need at least four points when a limit is specified")
		}
		if !short(b.Unit, 24) || (b.Stack && !oneOf(b.Kind, "bar", "stacked_bar")) {
			return bad("unit", "unit is limited to 24 characters and stack is only available for bars")
		}
		if !oneOf(b.Palette, "", "trend", "signals", "rank", "heat", "capacity") {
			return bad("palette", "use a registered chart palette")
		}
		if b.SecondaryRef != nil && (b.Kind != "line" || b.Pick != "series" || b.SecondaryRef.Pick != "series" || b.SecondaryRef.Ref == b.Ref ||
			b.Unit == "" || b.SecondaryRef.Unit == "" || !validField(*b.SecondaryRef, false)) {
			return bad("secondary_ref", "a second axis requires a different time series with a known unit")
		}
		if len(b.Series) > 0 && (len(b.Series) != 1 || len(b.Series[0]) != 1 || !keyPattern.MatchString(b.Series[0]["by"]) ||
			!oneOf(b.Kind, "line", "area", "bar", "stacked_bar", "pie", "donut")) {
			return bad("series", "use a single {by: label} on line, area, bar, pie or donut charts")
		}
	}
	if oneOf(b.Type, "ranking", "table", "scorecard", "waterfall", "log_excerpt", "chart", "visual_canvas", "compare_card", "what_if") && (b.Ref == "" || !present(b.Pick)) {
		return bad("ref", "block requires a registered ref and pick")
	}
	return nil
}

// Older Studio layouts may declare more panels than fit. Only the panels with
// actual bindings count when publishing such a layout.
func (doc Document) blockLimitIssue() *Issue {
	if !within(len(doc.Blocks), 1, pageBlockLimit) {
		return &Issue{At: "blocks", Code: "schema_invalid", Hint: fmt.Sprintf("page requires one to %d blocks", pageBlockLimit)}
	}
	texts := 0
	for _, b := range doc.Blocks {
		if b.Type == "text" {
			texts++
		}
	}
	if texts > textBlockLimit {
		return &Issue{At: "blocks", Code: "schema_invalid", Hint: fmt.Sprintf("page supports at most %d text blocks", textBlockLimit)}
	}
	return nil
}

// Validate checks shape and text limits before looking up data. It assigns keys in the copy so
// repeated publication of the same layout keeps the same default keys.
func Validate(doc Document, language string) (Document, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return Document{}, err
	}
	var checked Document
	if err := json.Unmarshal(raw, &checked); err != nil {
		return Document{}, err
	}
	header := checked.Header
	if IsProtocolText(header.Title) || (!present(header.Title) && header.TitleKey == "") || !validLabel(header.Title, header.TitleKey, headerTitleLimit) {
		return Document{}, Issue{At: "header.title", Code: "schema_invalid", Hint: fmt.Sprintf("use a nonempty plain title up to %d characters, or a title_key on its own", headerTitleLimit)}
	}
	if IsProtocolText(header.Summary) || !validLabel(header.Summary, header.SummaryKey, headerSummaryLimit) {
		return Document{}, Issue{At: "header.summary", Code: "schema_invalid", Hint: fmt.Sprintf("omit it or use plain prose up to %d characters, or a summary_key on its own", headerSummaryLimit)}
	}
	if len(header.Points) > headerPointsLimit || header.Tone != "" && !oneOf(header.Tone, "ok", "warn", "bad", "info") {
		at, hint := "header.tone", "use ok, warn, bad or info"
		if len(header.Points) > headerPointsLimit {
			at, hint = "header.points", "use at most three points"
		}
		return Document{}, Issue{At: at, Code: "schema_invalid", Hint: hint}
	}
	for i, point := range header.Points {
		if !present(point) || !short(point, headerSummaryLimit) || !safeMarkdown(point) || IsProtocolText(point) || strings.ContainsAny(point, "\r\n") {
			return Document{}, Issue{At: fmt.Sprintf("header.points[%d]", i), Code: "schema_invalid", Hint: "use one line of reader-facing prose up to 240 characters"}
		}
	}
	if len(header.Badges) > headerBadgeLimit {
		return Document{}, Issue{At: "header.badges", Code: "schema_invalid", Hint: "use at most four badges"}
	}
	if issue := checked.blockLimitIssue(); issue != nil {
		return Document{}, *issue
	}
	report := slices.ContainsFunc(header.Refs, func(ref string) bool { return strings.HasPrefix(ref, "report:") })
	keys, types := map[string]bool{}, map[string]int{}
	for i := range checked.Blocks {
		b := &checked.Blocks[i]
		b.exploreURL = doc.Blocks[i].exploreURL
		at := fmt.Sprintf("blocks[%d]", i)
		types[b.Type]++
		if b.Key == "" {
			b.Key = defaultBlockKey(b.Type, types[b.Type])
		}
		if !keyPattern.MatchString(b.Key) || keys[b.Key] {
			return Document{}, Issue{At: at, Code: "schema_invalid", Hint: "invalid or duplicate block key"}
		}
		keys[b.Key] = true
		if err := validateBlock(*b, language, report); err != nil {
			return Document{}, atIssue(at, err)
		}
		if b.Width == "" {
			b.Width = "full"
		}
	}
	for i, f := range checked.Header.Badges {
		if !validField(f, false) {
			return Document{}, Issue{At: fmt.Sprintf("header.badges[%d]", i), Code: "schema_invalid", Hint: "use a valid ref and scalar pick, for example {\"ref\":\"E1\",\"pick\":\"value\"} for an instant metric"}
		}
	}
	checked.language = language
	checked.reportLocation = doc.reportLocation
	return checked, nil
}

func defaultBlockKey(kind string, occurrence int) string {
	return fmt.Sprintf("%s-%d", kind, occurrence)
}

func atIssue(at string, err error) error {
	if issue, ok := err.(Issue); ok {
		if issue.At != "" {
			at += "." + issue.At
		}
		issue.At = at
		return issue
	}
	return Issue{At: at, Code: "schema_invalid", Hint: err.Error()}
}

// References lists document dependencies in display order.
func References(doc Document) []string {
	var refs []string
	for _, b := range doc.Blocks {
		for _, ref := range blockRefs(b) {
			refs = appendRef(refs, ref)
		}
	}
	for _, ref := range doc.Header.Refs {
		refs = appendRef(refs, ref)
	}
	return refs
}
