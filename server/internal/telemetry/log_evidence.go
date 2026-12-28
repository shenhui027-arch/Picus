package telemetry

import (
	"encoding/json"
	"net/url"
)

// LogEvidence carries source and completeness across log reads. Loki omits
// coverage. A successful search on other stores may still be incomplete.
type LogEvidence struct {
	SourceKind string       `json:"source_kind,omitempty"`
	Status     string       `json:"status,omitempty"`
	Coverage   *LogCoverage `json:"coverage,omitempty"`
}

// Include keeps coverage facts and discards backend error details. Samples can
// span several searches, including windows that did not win a peak comparison.
func (m *LogEvidence) Include(part LogEvidence) {
	m.SourceKind = part.SourceKind
	if part.Coverage == nil && part.Status == "" {
		return
	}
	c := LogCoverage{Complete: part.Status == "complete"}
	if part.Coverage != nil {
		c = *part.Coverage
		c.ShardErrors, c.ErrorCode, c.Error = nil, "", ""
	}
	if part.Status != "" && part.Status != "complete" {
		c.Status = part.Status
	}
	if m.Coverage == nil {
		m.Coverage = &LogCoverage{Complete: true}
	}
	c = MergeLogCoverage(*m.Coverage, c)
	if !c.Complete && c.Status == "complete" {
		c.Status = "partial"
	}
	m.Status, m.Coverage = c.Status, &c
}

func (m LogEvidence) Partial() bool {
	return m.Coverage != nil && !m.Coverage.Complete
}

// IncompleteLogStats checks the bounded log_stats payload, including archived
// results written before the tool added its top-level partial flag. Historical
// Loki results can lack both status and coverage.
func IncompleteLogStats(raw json.RawMessage) bool {
	var header struct {
		LogEvidence
		PartialResult bool `json:"partial"`
	}
	return json.Unmarshal(raw, &header) != nil || header.PartialResult || header.Partial() ||
		(header.Status != "" && header.Status != "complete")
}

// NormalizeTraceLogEvidence keeps the remaining trace fields as received.
func NormalizeTraceLogEvidence(out map[string]json.RawMessage) error {
	var rawMeta, meta LogEvidence
	if raw := out["status"]; raw != nil {
		if err := json.Unmarshal(raw, &rawMeta.Status); err != nil {
			return err
		}
	}
	if raw := out["coverage"]; raw != nil {
		if err := json.Unmarshal(raw, &rawMeta.Coverage); err != nil {
			return err
		}
	}
	meta.Include(rawMeta)
	if meta.Coverage != nil {
		out["status"], _ = json.Marshal(meta.Status)
		out["coverage"], _ = json.Marshal(meta.Coverage)
		if meta.Partial() {
			out["partial"] = json.RawMessage("true")
		}
	}
	return nil
}

// LogSampleOrigin pins a template reference and its subsequent reads to the
// same source configuration. Legacy Loki references use the original LogQL
// and have no additional parameters.
type LogSampleOrigin struct {
	SourceKind     string `json:"source_kind"`
	SourceSnapshot string `json:"source_snapshot"`
}

// SupportsLineFilters reports whether LogQL can match the raw line literally.
func (o LogSampleOrigin) SupportsLineFilters() bool {
	return o.SourceKind == "" || o.SourceKind == "loki"
}

func (o LogSampleOrigin) Bind(q url.Values) {
	if o.SourceKind != "" && o.SourceKind != "loki" {
		q.Set("source", o.SourceKind)
		q.Set("source_snapshot", o.SourceSnapshot)
	}
}

func (o LogSampleOrigin) BindTemplate(q url.Values, service, level, anchor string) {
	o.Bind(q)
	if o.SourceKind == "elasticsearch" || o.SourceKind == "opensearch" {
		q.Set("template_service", service)
		q.Set("template_level", level)
		q.Set("anchor", anchor)
	}
}
