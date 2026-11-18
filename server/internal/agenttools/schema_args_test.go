package agenttools

import (
	"encoding/json"
	"testing"

	"picus/internal/actions"
	"picus/internal/agent"
)

// The engine checks every call against the schema of its tool before running it. No call a tool
// accepts may be refused there: for every tool, the smallest call (its required fields) and the
// fullest one (every field it describes) pass, with values of the declared type and enum.
func TestSchemasLetValidCallsThrough(t *testing.T) {
	tools := append(Builtin(nil, nil, nil), ProposeAction(&fakeProposer{}, actions.Origin{Kind: actions.OriginConversation, ID: 1}, 3, 0))
	for _, tool := range tools {
		var schema map[string]any
		if err := json.Unmarshal(tool.Schema, &schema); err != nil || schema["type"] != "object" {
			t.Errorf("%s: the schema is not an object schema: %v", tool.Name, err)
			continue
		}
		for _, full := range []bool{false, true} {
			args, _ := json.Marshal(instance(schema, full))
			if _, problems := agent.CheckArguments(tool.Schema, args); len(problems) != 0 {
				t.Errorf("%s %s: refused %q", tool.Name, args, problems)
			}
		}
	}
}

// instance builds a value of schema s: an object holds its required fields, or all of them when full.
func instance(s map[string]any, full bool) any {
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		return enum[0]
	}
	kind, _ := s["type"].(string)
	if kinds, ok := s["type"].([]any); ok && len(kinds) > 0 {
		kind, _ = kinds[0].(string)
	}
	switch kind {
	case "object":
		out := map[string]any{}
		properties, _ := s["properties"].(map[string]any)
		required := map[string]bool{}
		names, _ := s["required"].([]any)
		for _, name := range names {
			required[name.(string)] = true
		}
		for name, sub := range properties {
			if sub, ok := sub.(map[string]any); ok && (full || required[name]) {
				out[name] = instance(sub, full)
			}
		}
		return out
	case "array":
		items, _ := s["items"].(map[string]any)
		if items == nil {
			return []any{}
		}
		return []any{instance(items, full)}
	case "integer", "number":
		if minimum, ok := s["minimum"].(float64); ok {
			return minimum
		}
		return 1
	case "boolean":
		return true
	case "null":
		return nil
	}
	return "x"
}
