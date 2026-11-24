package skilltool

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ArgError says which argument of a call is wrong. Reason is for the model and for logs; it never
// quotes the value.
type ArgError struct {
	Param  string
	Reason string
}

func (e *ArgError) Error() string { return "argument " + e.Param + ": " + e.Reason }

// MaxValueLength bounds one string value.
const MaxValueLength = 256

// CheckArgs validates what the model gave against the tool's declared parameters and returns the
// values as strings by name, defaults applied. An optional parameter that was not given and has no
// default is absent from the result. args holds JSON values (string, float64 or json.Number, bool).
//
// Whatever the declaration says, a string value is one argument and nothing else: it must match
// its declared pattern in full, be at most MaxValueLength bytes, not start with "-", and hold
// only the characters A-Z a-z 0-9 _ . : @ / , = + % -. An unknown name is refused.
func CheckArgs(t Tool, args map[string]any) (map[string]string, error) {
	declared := make(map[string]bool, len(t.Params))
	diagnostic := t.Kind() == KindDiagnostic
	for _, p := range t.Params {
		declared[p.Name] = true
	}
	for name := range args {
		if !declared[name] {
			return nil, &ArgError{Param: name, Reason: "unknown parameter"}
		}
	}

	values := make(map[string]string, len(t.Params))
	for _, p := range t.Params {
		if p.Type == TypeText && !diagnostic {
			return nil, &ArgError{Param: p.Name, Reason: "text is only allowed on diagnostic tools"}
		}
		value, present := args[p.Name]
		if !present {
			if p.Required {
				return nil, &ArgError{Param: p.Name, Reason: "required"}
			}
			if p.Default == "" {
				continue
			}
			value = p.Default
		}
		checked, reason := checkToolArgValue(t, p, value)
		if reason != "" && p.Type == TypeString && t.Kind() == KindOp &&
			(t.Component == "prometheus" && p.Pattern == promQLPattern || t.Component == "loki" && p.Pattern == logSelector) {
			// Query expressions are encoded as HTTP values, never command arguments.
			if s, ok := value.(string); ok && len(s) <= 500*utf8.UTFMax && utf8.ValidString(s) && matchHTTPPattern(p.Pattern, s) {
				checked, reason = s, ""
			}
		}
		if reason != "" && p.Type == TypeString && t.Component == ComponentKafka && (diagnostic || t.Kind() == KindOp) {
			// Native Kafka fields are protocol values. Allow the all-groups marker and list lengths.
			limit := MaxValueLength
			switch p.Pattern {
			case kafkaTopicList:
				limit = 64*250 - 1
			case kafkaBrokerList:
				limit = 64*11 - 1
			}
			if s, ok := value.(string); ok && len(s) <= limit &&
				(s == "*" || stringArgPattern.MatchString(s)) && matchHTTPPattern(p.Pattern, s) {
				checked, reason = s, ""
			}
		}
		if reason != "" {
			return nil, &ArgError{Param: p.Name, Reason: reason}
		}
		values[p.Name] = checked
	}
	return values, nil
}

var stringArgPattern = regexp.MustCompile("^[A-Za-z0-9_.:@/,=+%-]+$")

func checkToolArgValue(t Tool, p Param, value any) (string, string) {
	if t.Component == ProtocolRocketMQ && t.Kind() == KindOp && p.Type == TypeString &&
		(p.Pattern == rocketName || p.Pattern == rocketNumber) {
		if s, ok := value.(string); ok && matchHTTPPattern(p.Pattern, s) {
			return s, ""
		}
	}
	// 通配符只用于 Elasticsearch 原生目录请求，命令和脚本仍使用通用字符集。
	if t.Component == "elasticsearch" && t.Kind() == KindOp && p.Type == TypeString && p.Pattern == elasticsearchIndex {
		if index, ok := value.(string); ok && !strings.HasPrefix(index, "-") && matchHTTPPattern(p.Pattern, index) {
			return index, ""
		}
	}
	return checkArgValue(p, value)
}

func checkArgValue(p Param, value any) (string, string) {
	switch p.Type {
	case TypeInt:
		n, ok := intArg(value)
		if !ok {
			break
		}
		if n < p.Min || n > p.Max {
			return "", "out of range"
		}
		return strconv.Itoa(n), ""
	case TypeBool:
		switch v := value.(type) {
		case bool:
			return strconv.FormatBool(v), ""
		case string:
			if v == "true" || v == "false" {
				return v, ""
			}
		}
	case TypeEnum:
		s, ok := value.(string)
		if !ok {
			break
		}
		if !slices.Contains(p.Values, s) {
			return "", "not an allowed value"
		}
		return s, ""
	case TypeText:
		s, ok := value.(string)
		if !ok {
			break
		}
		if len(s) == 0 || len(s) > 4000 {
			return "", "invalid length"
		}
		if !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return "", "invalid characters"
		}
		return s, ""
	case TypeString:
		s, ok := value.(string)
		if !ok {
			break
		}
		if len(s) == 0 || len(s) > MaxValueLength {
			return "", "invalid length"
		}
		if strings.HasPrefix(s, "-") || !stringArgPattern.MatchString(s) {
			return "", "invalid characters"
		}
		pattern, err := regexp.Compile("\\A(?:" + p.Pattern + ")\\z")
		if err != nil {
			return "", "invalid pattern"
		}
		if !pattern.MatchString(s) {
			return "", "does not match the pattern"
		}
		return s, ""
	}
	return "", "wrong type"
}

func intArg(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		n, err := strconv.Atoi(v)
		return n, err == nil
	case float64:
		limit := math.Ldexp(1, strconv.IntSize-1)
		if v >= -limit && v < limit && math.Trunc(v) == v {
			return int(v), true
		}
	case json.Number:
		return jsonIntArg(v.String())
	}
	return 0, false
}

var jsonIntPattern = regexp.MustCompile("^(-?)(0|[1-9][0-9]*)(?:\\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$")

func jsonIntArg(value string) (int, bool) {
	parts := jsonIntPattern.FindStringSubmatch(value)
	if parts == nil {
		return 0, false
	}
	digits := strings.TrimLeft(parts[2]+parts[3], "0")
	if digits == "" {
		return 0, true
	}
	exponent := 0
	if parts[4] != "" {
		var err error
		exponent, err = strconv.Atoi(parts[4])
		if err != nil {
			return 0, false
		}
	}
	// Move the decimal point exactly. Bound the shift before allocating any zero padding.
	fraction := len(parts[3])
	if exponent < fraction-len(digits) || exponent > fraction+19 {
		return 0, false
	}
	shift := exponent - fraction
	if shift < 0 {
		end := len(digits) + shift
		if strings.Trim(digits[end:], "0") != "" {
			return 0, false
		}
		digits = digits[:end]
	} else if len(digits)+shift <= 19 {
		digits += strings.Repeat("0", shift)
	} else {
		return 0, false
	}
	n, err := strconv.Atoi(parts[1] + digits)
	return n, err == nil
}

var placeholderPattern = regexp.MustCompile("\\{\\{([a-z][a-z0-9_]*)\\}\\}")

func wholePlaceholder(value string) (string, bool) {
	match := placeholderPattern.FindStringSubmatch(value)
	if match != nil && match[0] == value {
		return match[1], true
	}
	return "", false
}

func renderWhole(name string, values map[string]string, address string) (string, bool, error) {
	if name == AddressPlaceholder {
		if address == "" {
			return "", false, errors.New("address is required")
		}
		return address, true, nil
	}
	value, present := values[name]
	return value, present, nil
}

// Render turns an argument template (Command.Args, Script.Args) into the final arguments.
// values come from CheckArgs; address replaces {{address}} and is "" when the template must not
// use it. A whole-element placeholder becomes the value as one element; a placeholder inside a
// literal (int and enum parameters only) is replaced in place. When an optional parameter is
// absent, its whole-element placeholder is dropped together with the element before it when that
// one starts with "-" and is not "--". The result never goes through a shell.
func Render(template []string, values map[string]string, address string) ([]string, error) {
	args := make([]string, 0, len(template))
	previousLiteralOption := false
	for _, element := range template {
		if name, whole := wholePlaceholder(element); whole {
			value, present, err := renderWhole(name, values, address)
			if err != nil {
				return nil, err
			}
			if present {
				args = append(args, value)
			} else if previousLiteralOption {
				args = args[:len(args)-1]
			}
			previousLiteralOption = false
			continue
		}

		var renderErr error
		value := placeholderPattern.ReplaceAllStringFunc(element, func(match string) string {
			name := match[2 : len(match)-2]
			replacement, present := values[name]
			if renderErr == nil {
				switch {
				case name == AddressPlaceholder:
					renderErr = errors.New("address must occupy a whole argument")
				case !present:
					renderErr = fmt.Errorf("missing value for parameter %s", name)
				}
			}
			return replacement
		})
		if renderErr != nil {
			return nil, renderErr
		}
		args = append(args, value)
		previousLiteralOption = strings.HasPrefix(element, "-") && value != "--"
	}
	return args, nil
}

// RenderBuiltin does the same for the arguments of a builtin, by key.
func RenderBuiltin(template map[string]string, values map[string]string, address string) (map[string]string, error) {
	args := make(map[string]string, len(template))
	for key, element := range template {
		name, whole := wholePlaceholder(element)
		if !whole {
			result, err := Render([]string{element}, values, address)
			if err != nil {
				return nil, err
			}
			args[key] = result[0]
			continue
		}
		value, present, err := renderWhole(name, values, address)
		if err != nil {
			return nil, err
		}
		if present {
			args[key] = value
		}
	}
	return args, nil
}
