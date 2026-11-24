package llm

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"picus/internal/textutil"
)

// dsmlText streams prose while withholding possible markers split across SSE chunks. Once a
// marker starts, the rest of that channel is protocol. An incomplete call can contain raw JSON.
type dsmlText struct {
	visible, protocol strings.Builder
	pending           string
}

func (s *dsmlText) write(delta string, emit func(string)) {
	if s.protocol.Len() > 0 {
		s.protocol.WriteString(delta)
		return
	}
	delta = s.pending + delta
	s.pending = ""
	if i, complete := textutil.DSMLStart(delta); i >= 0 {
		if complete {
			s.protocol.WriteString(delta[i:])
		} else {
			s.pending = delta[i:]
		}
		delta = delta[:i]
	}
	if delta != "" {
		s.visible.WriteString(delta)
		if emit != nil {
			emit(delta)
		}
	}
}

func (s *dsmlText) finish(emit func(string)) string {
	if s.pending != "" && !strings.ContainsAny(s.pending, "|｜") {
		s.visible.WriteString(s.pending)
		if emit != nil {
			emit(s.pending)
		}
	}
	return s.visible.String()
}

const dsml = `[\s|｜]*DSML[\s|｜]*`
const dsmlEnd = `[\s|｜]*>`

var (
	dsmlCallsOpen = regexp.MustCompile(`^<` + dsml + `(tool_calls|calls)` + dsmlEnd)
	dsmlCallsEnd  = regexp.MustCompile(`^<\s*/` + dsml + `(tool_calls|calls)` + dsmlEnd)
	dsmlInvoke    = regexp.MustCompile(`^<` + dsml + `invoke\s+name="([^"]+)"` + dsmlEnd)
	dsmlInvokeEnd = regexp.MustCompile(`^<\s*/` + dsml + `invoke` + dsmlEnd)
	dsmlParameter = regexp.MustCompile(`^<` + dsml + `parameter\s+name="([^"]+)"\s+string="(true|false)"` + dsmlEnd)
	dsmlParamEnd  = regexp.MustCompile(`<\s*/` + dsml + `parameter` + dsmlEnd)
)

// recoverDSML accepts complete V4 tool invocations, including a missing outer wrapper. Only a
// tool offered in this request can be recovered. The agent still checks arguments and permissions.
func recoverDSML(raw string, tools []ToolSpec) []ToolCall {
	var wrapper string
	if open := dsmlCallsOpen.FindStringSubmatch(raw); open != nil {
		wrapper = open[1]
		raw = strings.TrimSpace(raw[len(open[0]):])
	}
	var calls []ToolCall
	id := rand.Text()
	for {
		invoke := dsmlInvoke.FindStringSubmatch(raw)
		if invoke == nil {
			break
		}
		name := invoke[1]
		if len(calls) == maxToolCallsPerResponse || !slices.ContainsFunc(tools, func(tool ToolSpec) bool { return tool.Name == name }) {
			return nil
		}
		raw = strings.TrimSpace(raw[len(invoke[0]):])
		args := map[string]json.RawMessage{}
		for {
			param := dsmlParameter.FindStringSubmatch(raw)
			if param == nil {
				break
			}
			raw = raw[len(param[0]):]
			end := dsmlParamEnd.FindStringIndex(raw)
			key := param[1]
			if end == nil || end[0] > maxArgumentBytes || args[key] != nil {
				return nil
			}
			value := raw[:end[0]]
			if _, found := textutil.DSMLStart(value); found {
				return nil
			}
			if param[2] == "true" {
				args[key], _ = json.Marshal(value)
			} else if payload := json.RawMessage(strings.TrimSpace(value)); json.Valid(payload) {
				args[key] = payload
			} else {
				return nil
			}
			raw = strings.TrimSpace(raw[end[1]:])
		}
		end := dsmlInvokeEnd.FindString(raw)
		if end == "" {
			return nil
		}
		wire, err := json.Marshal(args)
		if err != nil || len(wire) > maxArgumentBytes {
			return nil
		}
		calls = append(calls, ToolCall{ID: fmt.Sprintf("call_dsml_%s_%d", id, len(calls)+1), Name: name, Arguments: wire})
		raw = strings.TrimSpace(raw[len(end):])
	}
	if wrapper != "" {
		end := dsmlCallsEnd.FindStringSubmatch(raw)
		if end == nil || end[1] != wrapper {
			return nil
		}
	} else if dsmlCallsEnd.FindString(raw) == "" {
		if _, found := textutil.DSMLStart(raw); found {
			return nil
		}
	}
	return calls
}
