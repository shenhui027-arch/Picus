package knowledge

import (
	"encoding/json"
	"regexp"
	"strconv"
)

// A space's last_error is a notice in a stable form, so that the console can say it in the user's
// language: a code, then its values as JSON when it has any ("batch_fallback",
// `input_too_long {"limit":2045}`). What an embedding service answered keeps the text of its
// llm.EmbedError ("embedding rate_limited (429): ..."), which reads as a code too. Anything else
// (a service's own words, a notice written before this form) is shown as it is.
const (
	spaceErrBatchFallback      = "batch_fallback"        // the batch address does not answer; the primary took over
	batchCleanupPendingMessage = "batch_cleanup_pending" // inconsistent batch vectors are still being removed
	spaceErrBatchMismatch      = "batch_mismatch"        // the batch address answered other vectors: disabled, its vectors removed
	spaceErrInputTooLong       = "input_too_long"        // chunks over the service's input limit, not cut
	spaceErrFingerprint        = "fingerprint_mismatch"
)

func spaceError(code string, params map[string]any) string {
	if len(params) == 0 {
		return code
	}
	raw, _ := json.Marshal(params)
	return code + " " + string(raw)
}

var (
	spaceErrorForm     = regexp.MustCompile(`^([a-z][a-z_]*)(?: (\{.*\}))?$`)
	embeddingErrorForm = regexp.MustCompile(`(?s)^embedding ([a-z_]+)(?: \((\d+)\))?(?:: (.*))?$`)
)

// parseSpaceError reads a notice back into its code and values; "" for text in no known form.
func parseSpaceError(s string) (code string, params map[string]any) {
	if m := spaceErrorForm.FindStringSubmatch(s); m != nil {
		if m[2] != "" && json.Unmarshal([]byte(m[2]), &params) != nil {
			return "", nil
		}
		return m[1], params
	}
	if m := embeddingErrorForm.FindStringSubmatch(s); m != nil {
		params = map[string]any{}
		if status, err := strconv.Atoi(m[2]); err == nil {
			params["status"] = status
		}
		if m[3] != "" {
			params["detail"] = m[3]
		}
		return "embedding_" + m[1], params
	}
	return "", nil
}
