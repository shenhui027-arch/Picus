package rca

import (
	"encoding/json"
	"strconv"
)

// Message carries the facts needed to localize an evidence fragment. Numeric
// observations stay JSON numbers, timestamps are RFC3339 and lists stay lists.
type Message struct {
	Code   string `json:"code"`
	Params Params `json:"params,omitempty"`
}

type Params map[string]any

func message(code string, params Params) []Message {
	return []Message{{Code: code, Params: params}}
}

// Match the precision of the observation in Text. Keep a non-finite reading
// explicit without allowing it to invalidate every candidate's presentation.
func EvidenceNumber(value float64, format byte, digits int) any {
	s := strconv.FormatFloat(value, format, digits, 64)
	if !onsetFinite(value) {
		return s
	}
	return json.Number(s)
}

func (c Change) messages(code string, includeWhat bool) []Message {
	parts := message(code, nil)
	if includeWhat {
		if c.TrafficOrigin != "" {
			parts = append(parts, Message{Code: "change_traffic", Params: Params{"origin": c.TrafficOrigin}})
		} else {
			parts = append(parts, Message{Code: "change_what", Params: Params{"what": c.What}})
		}
	}
	if len(c.DetailMessages) > 0 {
		return append(parts, c.DetailMessages...)
	}
	return append(parts, Message{Code: "change_detail", Params: Params{"detail": c.Detail}})
}
