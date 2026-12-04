package telemetry

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
)

// Paging for log and trace lists. A page holds the newest items of what is left; the cursor in its
// answer says where the next (older) page starts. Cursors are opaque to the browser.

// logCursor: the next page holds lines strictly older than EndNs, plus the lines stamped exactly
// EndNs whose keys are not in Seen (those were on an earlier page).
type logCursor struct {
	EndNs int64    `json:"e"`
	Seen  []string `json:"s,omitempty"`
}

// traceCursor: the next page holds traces that started before the second EndSec, plus those that
// started within EndSec (Tempo's search is second-grained) whose IDs are not in Seen.
type traceCursor struct {
	EndSec int64    `json:"e"`
	Seen   []string `json:"s,omitempty"`
}

// encodeCursor turns a cursor into the string the answer carries: base64url of its JSON, no padding.
func encodeCursor(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

// decodeCursor reads a cursor from the `cursor` parameter. Anything malformed is
// badRequest("telemetry.invalid_cursor", "翻页标记无效，请从第一页重新查询").
func decodeCursor(raw string, v any) error {
	data, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil || len(data) == 0 || data[0] != '{' || json.Unmarshal(data, v) != nil {
		return invalidCursor()
	}
	return nil
}

// logLineKey tells apart lines that share a timestamp: a short stable hash of the stream's labels
// (sorted) and the line.
func logLineKey(item logItem) string {
	// JSON sorts the label keys and keeps each label and the line unambiguous.
	data, _ := json.Marshal(struct {
		Labels map[string]string
		Line   string
	}{item.Labels, item.Line})
	hash := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(hash[:12])
}
