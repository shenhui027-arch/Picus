package assistant

import (
	"encoding/json"
	"strings"

	"picus/internal/redact"
)

type pageSnapshot struct {
	Scope      string            `json:"scope"`
	Source     string            `json:"source"`
	Label      string            `json:"label"`
	CapturedMS int64             `json:"captured_ms"`
	Detail     string            `json:"detail,omitempty"`
	Subject    *pageContext      `json:"subject,omitempty"`
	PointKeys  []string          `json:"point_keys,omitempty"`
	FromMS     *int64            `json:"from_ms,omitempty"`
	ToMS       *int64            `json:"to_ms,omitempty"`
	Unit       string            `json:"unit,omitempty"`
	Timezone   string            `json:"timezone,omitempty"`
	Filters    map[string]string `json:"filters,omitempty"`
	Samples    []pageSample      `json:"samples,omitempty"`
}

type pageSample struct {
	Series string   `json:"series"`
	Key    string   `json:"key,omitempty"`
	At     *int64   `json:"at,omitempty"`
	Value  *float64 `json:"value"`
	Unit   string   `json:"unit,omitempty"`
}

// freeze keeps a small, masked reference for the UI and a private snapshot for retries.
// Neither object grants access to a page or authorizes any tool invocation.
func (p pageSnapshot) freeze() (*pageSnapshot, json.RawMessage, error) {
	const latestMS = 253402300799999 // end of year 9999
	if len(p.PointKeys) > 256 || len(p.Samples) > 256 || len(p.Filters) > 16 {
		return nil, nil, errSelectionTooLarge
	}
	if p.CapturedMS <= 0 || p.CapturedMS > latestMS || (p.FromMS == nil) != (p.ToMS == nil) ||
		p.FromMS != nil && (*p.FromMS < 0 || *p.ToMS < *p.FromMS || *p.ToMS > latestMS) {
		return nil, nil, errSelectionInvalid
	}
	if _, err := selectionJSON(p); err != nil {
		return nil, nil, err
	}
	mask := func(s string) string {
		clean, _ := redact.String(s)
		return strings.TrimSpace(noControl(clean))
	}
	p.Scope, p.Source, p.Label = mask(p.Scope), mask(p.Source), mask(p.Label)
	p.Detail, p.Unit, p.Timezone = mask(p.Detail), mask(p.Unit), mask(p.Timezone)
	if p.Scope == "" || p.Source == "" || p.Label == "" || p.Detail == "" && len(p.Samples) == 0 {
		return nil, nil, errSelectionInvalid
	}
	if p.Subject != nil {
		subject := *p.Subject
		if _, ok := subject.normalize(); !ok {
			return nil, nil, errSelectionInvalid
		}
		p.Subject = &subject
	}
	keys := make([]string, len(p.PointKeys))
	for i, key := range p.PointKeys {
		keys[i] = mask(key)
		if keys[i] == "" {
			return nil, nil, errSelectionInvalid
		}
	}
	p.PointKeys = keys
	filters := make(map[string]string, len(p.Filters))
	for key, value := range p.Filters {
		name := mask(key)
		if _, exists := filters[name]; exists || name == "" {
			return nil, nil, errSelectionInvalid
		}
		// Inspect the key together with its value, including when the value itself looks harmless.
		if _, n := redact.String(name + "=" + value); n > 0 {
			filters[name] = "[REDACTED]"
		} else {
			filters[name] = mask(value)
		}
	}
	p.Filters = filters
	samples := make([]pageSample, len(p.Samples))
	for i, sample := range p.Samples {
		sample.Series, sample.Key, sample.Unit = mask(sample.Series), mask(sample.Key), mask(sample.Unit)
		if sample.Series == "" || sample.At != nil && (p.FromMS == nil || *sample.At < *p.FromMS || *sample.At > *p.ToMS) {
			return nil, nil, errSelectionInvalid
		}
		samples[i] = sample
	}
	p.Samples = samples
	data, err := selectionJSON(p)
	if err != nil {
		return nil, nil, err
	}
	return &pageSnapshot{Scope: p.Scope, Source: p.Source, Label: p.Label, CapturedMS: p.CapturedMS}, data, nil
}
