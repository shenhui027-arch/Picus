package workflows

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

func failed(code string, params map[string]any) outcome {
	return outcome{status: StepFailed, reasonCode: code, reasonParams: params}
}

func badInput(err error) outcome {
	field := "config"
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) && mismatch.Field != "" {
		field = mismatch.Field
	}
	return failed("bad_input", map[string]any{"field": field})
}

func stepTimeout(step Step) int {
	if step.TimeoutSeconds != 0 {
		return step.TimeoutSeconds
	}
	seconds := stepDefaults(step.Type)
	if step.Type == StepWait {
		var cfg WaitConfig
		if decodeConfig(step.Config, &cfg) == nil {
			seconds += cfg.Seconds
		}
	}
	return seconds
}

// referencedSteps collects explicit data dependencies once per driver. The saved
// definition only permits references to ancestors, including through an Any join.
func referencedSteps(step Step) []string {
	var ids []string
	if step.Type == StepPage {
		var cfg PageConfig
		if decodeConfig(step.Config, &cfg) == nil {
			for _, binding := range cfg.Bindings {
				if id, ok := strings.CutPrefix(binding.Ref, workflowStepRef); ok {
					ids = append(ids, id)
				}
			}
		}
		return ids
	}
	var cfg any
	if decodeJSON(step.Config, &cfg) == nil {
		walkStrings(cfg, nil, func(_ []string, text string) {
			refs, _ := parseRefs(text)
			for _, ref := range refs {
				if len(ref.Path) >= 3 && ref.Path[0] == "steps" {
					ids = append(ids, ref.Path[1])
				}
			}
		})
	}
	return ids
}

// resolveConfig caps each expanded string and applies reference-only escaping to notification
// title/text and data wrappers to an AI prompt (with its smaller budget). A unary condition may
// ask whether a missing single reference is empty, but a missing path under a cut is always an error.
func resolveConfig(step Step, value any, sc scope) (any, error) {
	cfg, ok := value.(map[string]any)
	if !ok {
		return resolveValue(value, sc, maxFieldBytes, nil)
	}
	op, _ := cfg["op"].(string)
	unary := step.Type == StepCondition && (op == OpEmpty || op == OpNotEmpty)
	out := make(map[string]any, len(cfg))
	for _, key := range sortedNames(cfg) {
		child := cfg[key]
		budget := maxFieldBytes
		var option resolveOption
		if step.Type == StepNotify && (key == "title" || key == "text") {
			option = notifyReference
		} else if step.Type == StepAI && key == "prompt" {
			budget, option = maxPromptBytes, promptReference
		}
		resolved, err := resolveValue(child, sc, budget, option)
		if err != nil {
			text, isString := child.(string)
			if !unary || key != "left" || !isString || !singleReference(text) || !errors.Is(err, errUnresolved) {
				return nil, &fieldError{field: key, err: err}
			}
			resolved = nil
		}
		out[key] = resolved
	}
	return out, nil
}

var numericPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)

func numericValue(value any) (*big.Rat, bool) {
	var text string
	switch v := value.(type) {
	case json.Number:
		text = string(v)
	case string:
		text = strings.TrimSpace(v)
	case float64, float32, int, int32, int64, uint, uint32, uint64:
		text = fmt.Sprint(v)
	default:
		return nil, false
	}
	if !numericPattern.MatchString(text) {
		return nil, false
	}
	// Keep a hostile exponent from allocating an unbounded integer during validation.
	if index := strings.IndexAny(text, "eE"); index >= 0 {
		exponent, err := strconv.Atoi(text[index+1:])
		if err != nil || exponent < -4096 || exponent > 4096 {
			return nil, false
		}
	}
	return new(big.Rat).SetString(text)
}

func emptyValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		if n, ok := numericValue(v); ok {
			return n.Sign() == 0
		}
		return false
	}
}
