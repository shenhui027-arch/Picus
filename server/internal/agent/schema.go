package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Arguments are checked against the schema of what a call names before anything is carried out, so
// a model that wrote a wrong type or left out a required field is told which field and why, and can
// send the call again.
//
// First the arguments are converted where the intent is plain: a number written as a string becomes
// a number, "true" / "false" become booleans, a number or boolean becomes a string where one is
// expected, and a single value becomes a one-element array where an array is expected. Then type,
// required, enum, properties and items are checked. Nothing else is: no length or count, and a field
// the schema does not name is never refused here (tools that are strict about their fields say so
// themselves). A null is taken as the field left out. A schema that cannot be read refuses nothing.

// maxSchemaDepth bounds how deep the arguments are followed.
const maxSchemaDepth = 32

// CheckArguments converts raw towards schema and checks it. args is what the call should be carried
// out with (the converted arguments, or raw itself when nothing changed); it is set whenever raw is
// a JSON object, even when problems are found. problems lists, one per line, "field：reason"; it is
// empty when the call may go ahead.
func CheckArguments(schema, raw json.RawMessage) (args json.RawMessage, problems []string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		// Some models send nothing at all for a tool without parameters.
		raw, trimmed = json.RawMessage(`{}`), []byte(`{}`)
	}
	var value any
	if decodeNumbers(trimmed, &value) != nil {
		return nil, []string{"（参数整体）：不是合法的 JSON"}
	}
	if _, ok := value.(map[string]any); !ok {
		return nil, []string{"（参数整体）：应为 JSON 对象，收到的是" + kindOf(value)}
	}
	var s map[string]any
	if decodeNumbers(schema, &s) != nil || s == nil {
		return raw, nil
	}
	converted, changed := coerce(s, value, 0)
	args = raw
	if changed {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if enc.Encode(converted) == nil {
			args = json.RawMessage(bytes.TrimSpace(buf.Bytes()))
		}
	}
	var p schemaCheck
	p.check(s, converted, "", 0, false)
	return args, p.list
}

func decodeNumbers(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		return err
	}
	// Anything after the value, a stray bracket included, makes the whole not JSON.
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

// coerce converts v towards s where the intent is unambiguous. changed is true when anything was.
func coerce(s map[string]any, v any, depth int) (out any, changed bool) {
	if depth > maxSchemaDepth || v == nil {
		return v, false
	}
	types := schemaTypes(s["type"])
	if len(types) > 0 && !slices.ContainsFunc(types, func(t string) bool { return hasType(v, t) }) {
		for _, t := range types {
			if c, ok := convert(v, t); ok {
				v, changed = c, true
				break
			}
		}
	}
	switch x := v.(type) {
	case map[string]any:
		properties, _ := s["properties"].(map[string]any)
		for name, sub := range properties {
			subSchema, ok := sub.(map[string]any)
			value, present := x[name]
			if !ok || !present {
				continue
			}
			if c, ch := coerce(subSchema, value, depth+1); ch {
				x[name], changed = c, true
			}
		}
	case []any:
		if items, ok := s["items"].(map[string]any); ok {
			for i, item := range x {
				if c, ch := coerce(items, item, depth+1); ch {
					x[i], changed = c, true
				}
			}
		}
	}
	return v, changed
}

// convert turns v into a value of type t, when that reading is the obvious one.
func convert(v any, t string) (any, bool) {
	switch t {
	case "integer", "number":
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		return toNumber(strings.TrimSpace(s), t == "integer")
	case "boolean":
		switch v {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	case "string":
		switch x := v.(type) {
		case json.Number:
			return x.String(), true
		case bool:
			return strconv.FormatBool(x), true
		}
	case "array":
		if _, ok := v.([]any); !ok {
			return []any{v}, true
		}
	}
	return nil, false
}

// toNumber reads s as a number, and as a whole one when integer is set, and writes it as JSON does:
// "+5", "007" and "5.0" become 5 as an integer, "1e9" becomes 1000000000. A number that is fine as
// written is kept as written; one JSON cannot hold as written ("+5", ".5", "007") is written out
// again in the shortest form. What does not read as such a number is not converted.
func toNumber(s string, integer bool) (json.Number, bool) {
	if integer {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return json.Number(strconv.FormatInt(n, 10)), true
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return "", false
	}
	if integer {
		// Within int64, where every whole float64 converts exactly; -2^63 itself is an int64.
		if f != math.Trunc(f) || f < math.MinInt64 || f >= -math.MinInt64 {
			return "", false
		}
		return json.Number(strconv.FormatInt(int64(f), 10)), true
	}
	if json.Valid([]byte(s)) {
		return json.Number(s), true
	}
	if out := strconv.FormatFloat(f, 'g', -1, 64); json.Valid([]byte(out)) {
		return json.Number(out), true
	}
	return "", false
}

type schemaCheck struct{ list []string }

func (p *schemaCheck) add(path, format string, a ...any) {
	p.list = append(p.list, fieldName(path)+"："+fmt.Sprintf(format, a...))
}

// check checks v against s. optional is true for a field the enclosing object does not require: an
// empty string there is taken as the field left out, as the tools read it, and not held to an enum.
func (p *schemaCheck) check(s map[string]any, v any, path string, depth int, optional bool) {
	if depth > maxSchemaDepth {
		return
	}
	if types := schemaTypes(s["type"]); len(types) > 0 && !slices.ContainsFunc(types, func(t string) bool { return hasType(v, t) }) {
		p.add(path, "应为%s，收到的是%s", typeNames(types), kindOf(v))
		return
	}
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 && !(optional && v == "") && !slices.ContainsFunc(enum, func(e any) bool { return sameValue(e, v) }) {
		p.add(path, "只能取 %s，收到的是 %s", enumNames(enum), shown(v))
	}
	switch x := v.(type) {
	case []any:
		if items, ok := s["items"].(map[string]any); ok {
			for i, item := range x {
				if item != nil {
					p.check(items, item, fmt.Sprintf("%s[%d]", path, i), depth+1, false)
				}
			}
		}
	case map[string]any:
		required := map[string]bool{}
		if names, ok := s["required"].([]any); ok {
			for _, r := range names {
				if name, _ := r.(string); name != "" {
					required[name] = true
					if x[name] == nil {
						p.add(joinField(path, name), "缺少这个必填字段")
					}
				}
			}
		}
		properties, _ := s["properties"].(map[string]any)
		names := make([]string, 0, len(properties))
		for name := range properties {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			sub, ok := properties[name].(map[string]any)
			if value := x[name]; ok && value != nil {
				p.check(sub, value, joinField(path, name), depth+1, !required[name])
			}
		}
	}
}

// schemaTypes reads "type": one name or a list of them; anything else requires no type.
func schemaTypes(t any) []string {
	switch x := t.(type) {
	case string:
		return []string{x}
	case []any:
		var names []string
		for _, n := range x {
			if s, ok := n.(string); ok {
				names = append(names, s)
			}
		}
		return names
	}
	return nil
}

func hasType(v any, t string) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		f, err := n.Float64()
		return err == nil && f == math.Trunc(f) && !math.IsInf(f, 0)
	case "null":
		return v == nil
	}
	return true // a type this checker does not know refuses nothing
}

var typeWords = map[string]string{
	"object": "对象", "array": "数组", "string": "字符串", "boolean": "布尔值（true 或 false）",
	"number": "数字", "integer": "整数", "null": "null",
}

func typeNames(types []string) string {
	words := make([]string, len(types))
	for i, t := range types {
		if w, ok := typeWords[t]; ok {
			words[i] = w
		} else {
			words[i] = t
		}
	}
	return strings.Join(words, "或")
}

func kindOf(v any) string {
	switch x := v.(type) {
	case map[string]any:
		return "对象"
	case []any:
		return "数组"
	case string:
		return "字符串 " + shown(x)
	case bool:
		return "布尔值 " + strconv.FormatBool(x)
	case json.Number:
		return "数字 " + x.String()
	case nil:
		return "null"
	}
	return "未知类型"
}

func sameValue(a, b any) bool {
	if x, ok := a.(json.Number); ok {
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		fx, errX := x.Float64()
		fy, errY := y.Float64()
		return errX == nil && errY == nil && fx == fy
	}
	return reflect.DeepEqual(a, b)
}

// shown is a value as the model wrote it, cut short when long.
func shown(v any) string {
	raw, _ := json.Marshal(v)
	s := []rune(string(raw))
	if len(s) > 40 {
		return string(s[:40]) + "…"
	}
	return string(s)
}

func enumNames(enum []any) string {
	names := make([]string, len(enum))
	for i, e := range enum {
		if s, ok := e.(string); ok {
			names[i] = s
		} else {
			names[i] = shown(e)
		}
	}
	return strings.Join(names, "、")
}

func fieldName(path string) string {
	if path == "" {
		return "（参数整体）"
	}
	return path
}

func joinField(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// sameCall is the key of a call for spotting repeats: its name and its arguments in canonical form
// (keys sorted, spacing dropped), or the raw text when the arguments are not JSON.
func sameCall(call string, raw json.RawMessage) string {
	var v any
	if decodeNumbers(bytes.TrimSpace(raw), &v) == nil {
		if canonical, err := json.Marshal(v); err == nil {
			return call + "\x00" + string(canonical)
		}
	}
	return call + "\x00" + strings.TrimSpace(string(raw))
}
