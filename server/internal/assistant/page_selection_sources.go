package assistant

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Decode only fields that can be cited. Topology detail maps, span attributes,
// query text and unrelated objects never enter a selection.
type selectedCall struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	IDs       []string `json:"edge_ids"`
	Mode      string   `json:"mode"`
	Evidence  string   `json:"evidence"`
	Status    string   `json:"status"`
	Protocol  string   `json:"protocol,omitempty"`
	Port      int      `json:"port,omitempty"`
	NoRecent  bool     `json:"no_recent_calls,omitempty"`
	RPS       *float64 `json:"rps"`
	P95       *float64 `json:"p95_ms"`
	ErrorRate *float64 `json:"err_rate"`
}

var pageEdgeID = regexp.MustCompile(`^e[1-9][0-9]{0,18}$`)

func (c *pageChecks) call(p pageSnapshot) any {
	pair := [2]string{p.Filters["from"], p.Filters["to"]}
	if pair[0] == "" || pair[1] == "" || pair[0] == pair[1] || len(p.PointKeys) == 0 || p.FromMS != nil {
		return nil
	}
	slices.Sort(p.PointKeys)
	for i, id := range p.PointKeys {
		if !pageEdgeID.MatchString(id) || i > 0 && id == p.PointKeys[i-1] {
			return nil
		}
	}
	if c.calls == nil {
		c.calls = make(map[[2]string]*selectedCall)
		var view struct {
			Links   []selectedCall `json:"links"`
			Summary struct {
				Now *time.Time `json:"now"`
			} `json:"summary"`
		}
		if !c.get("/api/v1/topology/map", &view) {
			return nil
		}
		c.mapTime = view.Summary.Now
		for i := range view.Links {
			link := &view.Links[i]
			key := [2]string{link.From, link.To}
			if _, exists := c.calls[key]; exists {
				link = nil // ambiguous drawn route
			}
			c.calls[key] = link
		}
	}
	link := c.calls[pair]
	// The map sorts the underlying edge IDs. A changed bundle cannot stand
	// for the old selection, even when the endpoints still have the same name.
	if link == nil || !slices.Equal(link.IDs, p.PointKeys) {
		return nil
	}
	return map[string]any{"map_time": c.mapTime, "link": link}
}

type selectedTrace struct {
	ID           string   `json:"trace_id"`
	Start        float64  `json:"start"`
	Duration     *float64 `json:"duration_ms"`
	SpanCount    int      `json:"span_count"`
	ErrorCount   int      `json:"error_count"`
	ServiceCount int      `json:"service_count"`
	RootService  string   `json:"root_service,omitempty"`
	Environment  string   `json:"environment,omitempty"`
	Partial      bool     `json:"partial"`
}

var pageTraceID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (c *pageChecks) requests(p pageSnapshot, scatter bool) any {
	if p.FromMS == nil || p.ToMS == nil || len(p.Samples) == 0 || len(p.Samples) > maxPageReads {
		return nil
	}
	if !scatter && (len(p.PointKeys) != 1 || len(p.Samples) != 1 || p.PointKeys[0] != p.Filters["trace_id"] ||
		p.PointKeys[0] != p.Samples[0].Key || *p.FromMS != *p.ToMS) {
		return nil
	}
	// Validate and budget the entire range before touching Tempo. A partial
	// read never silently becomes a verified selection of the first N points.
	seen := make(map[string]bool)
	need := 0
	for _, sample := range p.Samples {
		id := sample.Key
		if !pageTraceID.MatchString(id) || strings.Trim(id, "0") == "" || seen[id] ||
			sample.At == nil || *sample.At < *p.FromMS || *sample.At > *p.ToMS {
			return nil
		}
		seen[id] = true
		if _, ok := c.traces[id]; !ok {
			need++
		}
	}
	if need > c.left {
		return nil
	}
	out := make([]*selectedTrace, 0, len(p.Samples))
	for _, sample := range p.Samples {
		id := sample.Key
		row, ok := c.traces[id]
		if !ok {
			row = c.request(id)
			c.traces[id] = row
		}
		// Search returns integer milliseconds. Detail retains sub-ms precision.
		if row == nil || int64(row.Start) != *sample.At {
			return nil
		}
		out = append(out, row)
	}
	return out
}

func (c *pageChecks) request(id string) *selectedTrace {
	var view struct {
		selectedTrace
		Spans []struct {
			Parent  string `json:"parent_id"`
			Service string `json:"service"`
		} `json:"spans"`
	}
	if !c.get("/api/v1/telemetry/traces/"+id, &view) || view.ID != id || view.Partial ||
		view.SpanCount <= 0 || view.SpanCount != len(view.Spans) || view.Duration == nil || *view.Duration < 0 || view.Start <= 0 {
		return nil
	}
	// Never infer the root service from the earliest span or the browser's label.
	row := view.selectedTrace
	roots := 0
	for _, span := range view.Spans {
		if span.Parent == "" {
			roots++
			row.RootService = span.Service
		}
	}
	if roots != 1 {
		row.RootService = ""
	}
	return &row
}

type selectedTrend struct {
	Service     string       `json:"service"`
	Namespace   string       `json:"namespace"`
	Environment string       `json:"environment"`
	Start       int64        `json:"start_ms"`
	End         int64        `json:"end_ms"`
	Step        int64        `json:"step_seconds"`
	Window      int64        `json:"rate_window_seconds"`
	Points      [][]*float64 `json:"points"`
}

func (c *pageChecks) trend(p pageSnapshot) any {
	var key []string
	f := p.Filters
	_, ns := f["namespace"]
	_, env := f["environment"]
	if json.Unmarshal([]byte(strings.TrimPrefix(p.Source, "service-errors:")), &key) != nil || !ns || !env || f["service"] == "" ||
		!slices.Equal(key, []string{f["environment"], f["namespace"], f["service"]}) || p.FromMS == nil || p.ToMS == nil {
		return nil
	}
	start, startErr := strconv.ParseInt(f["start_ms"], 10, 64)
	end, endErr := strconv.ParseInt(f["end_ms"], 10, 64)
	step, stepErr := strconv.ParseInt(f["step_seconds"], 10, 64)
	if startErr != nil || endErr != nil || stepErr != nil || start <= 0 || end <= start || start%1000 != 0 || end%1000 != 0 ||
		*p.FromMS < start || *p.ToMS > end || step <= 0 {
		return nil
	}
	q := url.Values{"service": {f["service"]}, "namespace": {f["namespace"]}, "environment": {f["environment"]},
		"start": {strconv.FormatInt(start/1000, 10)}, "end": {strconv.FormatInt(end/1000, 10)}}
	path := "/api/v1/telemetry/services/trend?" + q.Encode()
	row, ok := c.trends[path]
	if !ok {
		row = new(selectedTrend)
		if !c.get(path, row) || row.Service != f["service"] || row.Namespace != f["namespace"] ||
			row.Environment != f["environment"] || row.Start != start || row.End != end {
			row = nil
		}
		c.trends[path] = row
	}
	if row == nil || row.Step != step || row.Window <= 0 {
		return nil
	}
	selected := *row
	selected.Points = nil
	for _, point := range row.Points {
		if len(point) != 2 || point[0] == nil || point[1] == nil {
			continue
		}
		at := *point[0]
		if at >= float64(*p.FromMS) && at <= float64(*p.ToMS) {
			selected.Points = append(selected.Points, point)
		}
	}
	if len(selected.Points) == 0 {
		return nil
	}
	return map[string]any{"from_ms": *p.FromMS, "to_ms": *p.ToMS, "unit": "ratio", "trend": selected}
}
