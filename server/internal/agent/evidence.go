package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Citable identifies completed tool calls with a run-local reference.
func (s Step) Citable() bool { return s.Kind == StepTool && s.Status == StepOK && s.Ref != "" }

// EvidenceOrigin follows reused results and result pages to the original tool call.
func EvidenceOrigin(step Step, byRef map[string]Step) (Step, bool) {
	return evidenceOrigin(step, byRef, nil)
}

// EvidencePath returns the step IDs from the cited call through the original tool call.
func EvidencePath(step Step, byRef map[string]Step) ([]int64, bool) {
	var path []int64
	if _, ok := evidenceOrigin(step, byRef, &path); !ok {
		return nil, false
	}
	return path, true
}

func evidenceOrigin(step Step, byRef map[string]Step, path *[]int64) (Step, bool) {
	first := step
	seen := map[string]bool{step.Ref: true}
	for {
		if path != nil {
			*path = append(*path, step.ID)
		}
		ref := step.Origin
		if ref == "" {
			if step.Name != readResultToolName {
				return step, true
			}
			var args struct{ Ref string }
			if json.Unmarshal(step.Arguments, &args) != nil {
				return first, false
			}
			ref = args.Ref
		}
		next, ok := byRef[ref]
		if !ok || seen[ref] {
			return first, false
		}
		seen[ref] = true
		step = next
	}
}

// ResultContent returns the masked payload. Older steps with short results stored only the
// framed result sent to the model.
func (s Step) ResultContent() string {
	if s.FullResult != "" {
		return s.FullResult
	}
	if s.Truncated || s.Concluded {
		return ""
	}
	prefix := fmt.Sprintf(msgToolResult, s.Ref, s.Name, s.Ref, "")
	return strings.TrimPrefix(s.Result, prefix)
}

// HasResultArchive reports whether the result given to the model referred to a separate archive.
func (s Step) HasResultArchive() bool {
	return s.Truncated || s.Concluded || s.hasResultDigest()
}

func (s Step) hasResultDigest() bool {
	digestNote, _, _ := strings.Cut(msgDigested, "%s")
	return strings.Contains(s.Result, digestNote)
}

// EvidenceResult bounds the result being shown to a reader after masking. The archive is
// separate from the model-facing result, whose own truncation does not imply archive truncation.
func (s Step) EvidenceResult(result, archive string) (string, string, bool) {
	// Archives are cut at a UTF-8 boundary. In the few bytes around the cap, a stored truncation
	// flag can mean either a model preview or an archive cut, so show the archive as truncated.
	cut := s.Truncated && len(s.FullResult) > maxFullResult-utf8.UTFMax
	archive, archiveCut := truncate(archive, maxFullResult)
	result, resultCut := truncate(result, maxFullResult)
	previewCut := archive == "" && (resultCut || result != "" && s.Truncated && !s.Concluded && !s.hasResultDigest())
	return result, archive, cut || archiveCut || previewCut
}
