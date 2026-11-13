package workflows

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// References let a step use what the trigger carried and what earlier steps produced. They only
// read a field: "{{ trigger.incident.title }}", "{{ steps.logs.output.data.lines.0 }}". There are
// no expressions, functions or filters.
//
// A reference is "{{" path "}}" with optional spaces inside. A path is segments joined by dots;
// each segment is [A-Za-z0-9_-]+. A segment that is a number indexes a list. The roots are:
//
//	trigger  — type, event, by, inputs.<name>, incident.<field> (the incident as JSON)
//	steps    — steps.<step id>.output.<path>, steps.<step id>.status
//	run      — id
//	workflow — id, name
//
// A string that is exactly one reference takes the referenced value with its type (a number stays
// a number). Inside a longer string each reference is replaced by the value as text: strings as
// they are, numbers and booleans in their JSON form, lists and objects as compact JSON.

// errUnresolved is returned (wrapped, with the path) when a reference names something that is not
// there: missing data is reported, never replaced by an empty string.
var errUnresolved = errors.New("reference cannot be resolved")

// ref is one reference found in a string.
type ref struct {
	Path []string // e.g. ["steps", "logs", "output", "summary"]
}

// parseRefs finds the references of s. ok is false when s has a "{{" that does not open a well
// formed reference, or one with an unknown root.
func parseRefs(s string) (refs []ref, ok bool) {
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			return refs, true
		}
		s = s[start+2:]
		end := strings.Index(s, "}}")
		if end < 0 {
			return refs, false
		}
		path := strings.Split(strings.TrimSpace(s[:end]), ".")
		for _, part := range path {
			if !pathSegmentPattern.MatchString(part) {
				return refs, false
			}
		}
		switch path[0] {
		case "trigger", "steps", "run", "workflow":
		default:
			return refs, false
		}
		refs = append(refs, ref{Path: path})
		s = s[end+2:]
	}
}

// scope is the data references read from: the roots above as decoded JSON (map[string]any).
type scope map[string]any

// resolveString fills in the references of s.
func resolveString(s string, sc scope) (any, error) {
	refs, ok := parseRefs(s)
	if !ok {
		return nil, fmt.Errorf("%w: malformed reference", errUnresolved)
	}
	if len(refs) == 0 {
		return s, nil
	}
	var out strings.Builder
	remaining := s
	for _, r := range refs {
		start := strings.Index(remaining, "{{")
		end := start + 2 + strings.Index(remaining[start+2:], "}}") + 2
		value, err := lookup(sc, r.Path)
		if err != nil {
			return nil, err
		}
		if start == 0 && end == len(s) && remaining == s && len(refs) == 1 {
			return value, nil
		}
		out.WriteString(remaining[:start])
		out.WriteString(valueText(value))
		remaining = remaining[end:]
	}
	out.WriteString(remaining)
	return out.String(), nil
}

// resolveValue fills in the references in every string of a decoded JSON value (maps, lists and
// strings, at any depth) and returns the new value.
func resolveValue(v any, sc scope) (any, error) {
	switch value := v.(type) {
	case string:
		return resolveString(value, sc)
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, child := range value {
			resolved, err := resolveValue(child, sc)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			resolved, err := resolveValue(child, sc)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return v, nil
	}
}

// lookup walks path through sc.
func lookup(sc scope, path []string) (any, error) {
	var current any = map[string]any(sc)
	for _, part := range path {
		switch value := current.(type) {
		case map[string]any:
			child, exists := value[part]
			if !exists {
				return nil, &unresolvedReference{path: strings.Join(path, ".")}
			}
			current = child
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(value) {
				return nil, &unresolvedReference{path: strings.Join(path, ".")}
			}
			current = value[index]
		default:
			return nil, &unresolvedReference{path: strings.Join(path, ".")}
		}
	}
	return current, nil
}

var pathSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type unresolvedReference struct{ path string }

func (e *unresolvedReference) Error() string { return "reference cannot be resolved: " + e.path }
func (e *unresolvedReference) Unwrap() error { return errUnresolved }

func valueText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}
