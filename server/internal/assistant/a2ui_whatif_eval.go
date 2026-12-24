package assistant

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	whatIfMaxExprLen    = 256
	whatIfMaxParseDepth = 32
)

type whatIfTokenKind int

const (
	whatIfTokNumber whatIfTokenKind = iota
	whatIfTokIdent
	whatIfTokOp
	whatIfTokLParen
	whatIfTokRParen
	whatIfTokComma
)

type whatIfToken struct {
	kind whatIfTokenKind
	num  float64
	text string
}

func isFiniteNumber(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func tokenizeWhatIf(expr string) ([]whatIfToken, bool) {
	if len(expr) == 0 || len(expr) > whatIfMaxExprLen || strings.TrimSpace(expr) == "" {
		return nil, false
	}
	var tokens []whatIfToken
	for i := 0; i < len(expr); {
		ch := expr[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if (ch >= '0' && ch <= '9') || ch == '.' {
			start := i
			sawDigit, sawDot := false, false
			for i < len(expr) {
				c := expr[i]
				if c >= '0' && c <= '9' {
					sawDigit = true
					i++
				} else if c == '.' && !sawDot {
					sawDot = true
					i++
				} else {
					break
				}
			}
			if !sawDigit || expr[i-1] == '.' || (i < len(expr) && expr[i] == '.') {
				return nil, false
			}
			val, err := strconv.ParseFloat(expr[start:i], 64)
			if err != nil || !isFiniteNumber(val) {
				return nil, false
			}
			tokens = append(tokens, whatIfToken{kind: whatIfTokNumber, num: val})
			continue
		}
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' {
			start := i
			i++
			for i < len(expr) {
				c := expr[i]
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
					i++
				} else {
					break
				}
			}
			tokens = append(tokens, whatIfToken{kind: whatIfTokIdent, text: expr[start:i]})
			continue
		}
		switch ch {
		case '+', '-', '*', '/':
			tokens = append(tokens, whatIfToken{kind: whatIfTokOp, text: string(ch)})
		case '(':
			tokens = append(tokens, whatIfToken{kind: whatIfTokLParen})
		case ')':
			tokens = append(tokens, whatIfToken{kind: whatIfTokRParen})
		case ',':
			tokens = append(tokens, whatIfToken{kind: whatIfTokComma})
		default:
			return nil, false
		}
		i++
	}
	return tokens, len(tokens) > 0
}

type whatIfParser struct {
	tokens []whatIfToken
	pos    int
	vars   map[string]float64
}

func (p *whatIfParser) peek() (whatIfToken, bool) {
	if p.pos >= len(p.tokens) {
		return whatIfToken{}, false
	}
	return p.tokens[p.pos], true
}

func (p *whatIfParser) consume() whatIfToken {
	tok := p.tokens[p.pos]
	p.pos++
	return tok
}

func (p *whatIfParser) parseAddSub(depth int) (float64, bool) {
	if depth > whatIfMaxParseDepth {
		return 0, false
	}
	left, ok := p.parseMulDiv(depth + 1)
	if !ok {
		return 0, false
	}
	for {
		tok, has := p.peek()
		if !has || tok.kind != whatIfTokOp || (tok.text != "+" && tok.text != "-") {
			break
		}
		p.consume()
		right, ok := p.parseMulDiv(depth + 1)
		if !ok {
			return 0, false
		}
		if tok.text == "+" {
			left += right
		} else {
			left -= right
		}
		if !isFiniteNumber(left) {
			return 0, false
		}
	}
	return left, true
}

func (p *whatIfParser) parseMulDiv(depth int) (float64, bool) {
	if depth > whatIfMaxParseDepth {
		return 0, false
	}
	left, ok := p.parseUnary(depth + 1)
	if !ok {
		return 0, false
	}
	for {
		tok, has := p.peek()
		if !has || tok.kind != whatIfTokOp || (tok.text != "*" && tok.text != "/") {
			break
		}
		p.consume()
		right, ok := p.parseUnary(depth + 1)
		if !ok {
			return 0, false
		}
		if tok.text == "*" {
			left *= right
		} else {
			if right == 0 {
				return 0, false
			}
			left /= right
		}
		if !isFiniteNumber(left) {
			return 0, false
		}
	}
	return left, true
}

func (p *whatIfParser) parseUnary(depth int) (float64, bool) {
	if depth > whatIfMaxParseDepth {
		return 0, false
	}
	if tok, has := p.peek(); has && tok.kind == whatIfTokOp && (tok.text == "+" || tok.text == "-") {
		p.consume()
		val, ok := p.parseUnary(depth + 1)
		if !ok {
			return 0, false
		}
		if tok.text == "-" {
			val = -val
		}
		if !isFiniteNumber(val) {
			return 0, false
		}
		return val, true
	}
	return p.parsePrimary(depth + 1)
}

func (p *whatIfParser) parsePrimary(depth int) (float64, bool) {
	if depth > whatIfMaxParseDepth {
		return 0, false
	}
	tok, has := p.peek()
	if !has {
		return 0, false
	}
	switch tok.kind {
	case whatIfTokNumber:
		p.consume()
		return tok.num, isFiniteNumber(tok.num)
	case whatIfTokLParen:
		p.consume()
		val, ok := p.parseAddSub(depth + 1)
		if !ok {
			return 0, false
		}
		next, has := p.peek()
		if !has || next.kind != whatIfTokRParen {
			return 0, false
		}
		p.consume()
		return val, true
	case whatIfTokIdent:
		p.consume()
		if next, has := p.peek(); has && next.kind == whatIfTokLParen {
			return p.parseCall(tok.text, depth+1)
		}
		val, ok := p.vars[tok.text]
		if !ok || !isFiniteNumber(val) {
			return 0, false
		}
		return val, true
	default:
		return 0, false
	}
}

func (p *whatIfParser) parseCall(name string, depth int) (float64, bool) {
	p.consume() // '('
	if next, has := p.peek(); !has || next.kind == whatIfTokRParen {
		return 0, false
	}
	var args []float64
	for {
		arg, ok := p.parseAddSub(depth + 1)
		if !ok {
			return 0, false
		}
		args = append(args, arg)
		if next, has := p.peek(); has && next.kind == whatIfTokComma {
			p.consume()
			continue
		}
		break
	}
	next, has := p.peek()
	if !has || next.kind != whatIfTokRParen {
		return 0, false
	}
	p.consume()
	return evalWhatIfFunc(name, args)
}

func evalWhatIfFunc(name string, args []float64) (float64, bool) {
	var out float64
	switch name {
	case "abs":
		if len(args) != 1 {
			return 0, false
		}
		out = math.Abs(args[0])
	case "floor":
		if len(args) != 1 {
			return 0, false
		}
		out = math.Floor(args[0])
	case "ceil":
		if len(args) != 1 {
			return 0, false
		}
		out = math.Ceil(args[0])
	case "round":
		switch len(args) {
		case 1:
			out = math.Round(args[0])
		case 2:
			digits := int(math.Trunc(args[1]))
			if digits < -10 || digits > 10 {
				return 0, false
			}
			factor := math.Pow(10, float64(digits))
			out = math.Round(args[0]*factor) / factor
		default:
			return 0, false
		}
	case "pow":
		if len(args) != 2 {
			return 0, false
		}
		out = math.Pow(args[0], args[1])
	case "clamp":
		if len(args) != 3 {
			return 0, false
		}
		x, lo, hi := args[0], args[1], args[2]
		if lo <= hi {
			out = min(hi, max(lo, x))
		} else {
			out = min(lo, max(hi, x))
		}
	case "min":
		if len(args) < 1 {
			return 0, false
		}
		out = args[0]
		for _, v := range args[1:] {
			out = min(out, v)
		}
	case "max":
		if len(args) < 1 {
			return 0, false
		}
		out = args[0]
		for _, v := range args[1:] {
			out = max(out, v)
		}
	default:
		return 0, false
	}
	if !isFiniteNumber(out) {
		return 0, false
	}
	return out, true
}

// evalWhatIfExpr parses and evaluates a declarative WhatIf formula against numeric
// control values without reflection or dynamic code execution.
func evalWhatIfExpr(expr string, vars map[string]float64) (float64, bool) {
	tokens, ok := tokenizeWhatIf(expr)
	if !ok {
		return 0, false
	}
	p := whatIfParser{tokens: tokens, vars: vars}
	out, ok := p.parseAddSub(0)
	if !ok || p.pos != len(tokens) || !isFiniteNumber(out) {
		return 0, false
	}
	if out == 0 {
		out = 0
	}
	return out, true
}

func formatWhatIfScalar(val float64, unit string) string {
	if val == 0 {
		val = 0
	}
	formatted := compareCardCell(val, strings.TrimSpace(unit))
	if s, ok := formatted.(string); ok {
		return s
	}
	return strconv.FormatFloat(val, 'f', -1, 64)
}

func whatIfTable(c map[string]any) ([]string, [][]any) {
	controls, _ := c["controls"].([]any)
	metrics, _ := c["metrics"].([]any)
	if len(controls) == 0 || len(metrics) == 0 {
		return nil, nil
	}
	vars := make(map[string]float64, len(controls))
	rows := make([][]any, 0, len(controls)+len(metrics))
	for _, raw := range controls {
		ctrl, _ := raw.(map[string]any)
		key, _ := ctrl["key"].(string)
		label, _ := ctrl["label"].(string)
		minVal, minOK := ctrl["min"].(float64)
		maxVal, maxOK := ctrl["max"].(float64)
		val, valOK := ctrl["value"].(float64)
		if key == "" || strings.TrimSpace(label) == "" || !minOK || !maxOK || !valOK ||
			!isFiniteNumber(minVal) || !isFiniteNumber(maxVal) || !isFiniteNumber(val) || maxVal <= minVal {
			return nil, nil
		}
		clamped := min(maxVal, max(minVal, val))
		if clamped == 0 {
			clamped = 0
		}
		vars[key] = clamped
		unit := strings.TrimSpace(stringField(ctrl["unit"]))
		parts := []string{
			"key=" + key,
			fmt.Sprintf("range=%s–%s", formatWhatIfScalar(minVal, unit), formatWhatIfScalar(maxVal, unit)),
		}
		if step, ok := ctrl["step"].(float64); ok && isFiniteNumber(step) && step > 0 {
			parts = append(parts, "step="+formatWhatIfScalar(step, ""))
		}
		rows = append(rows, []any{label, "input", compareCardCell(clamped, unit), strings.Join(parts, " · ")})
	}
	for _, raw := range metrics {
		m, _ := raw.(map[string]any)
		label, _ := m["label"].(string)
		expr, _ := m["expr"].(string)
		if strings.TrimSpace(label) == "" || strings.TrimSpace(expr) == "" {
			return nil, nil
		}
		unit := strings.TrimSpace(stringField(m["unit"]))
		var cell any
		if val, ok := evalWhatIfExpr(expr, vars); ok {
			cell = compareCardCell(val, unit)
		}
		parts := []string{"expr=" + strings.TrimSpace(expr)}
		if warnAt, ok := m["warnAt"].(float64); ok && isFiniteNumber(warnAt) {
			parts = append(parts, "warnAt="+formatWhatIfScalar(warnAt, unit))
		}
		if badAt, ok := m["badAt"].(float64); ok && isFiniteNumber(badAt) {
			parts = append(parts, "badAt="+formatWhatIfScalar(badAt, unit))
		}
		if maxVal, ok := m["max"].(float64); ok && isFiniteNumber(maxVal) && maxVal > 0 {
			parts = append(parts, "max="+formatWhatIfScalar(maxVal, unit))
		}
		rows = append(rows, []any{label, "metric", cell, strings.Join(parts, " · ")})
	}
	return []string{"item", "kind", "value", "detail"}, rows
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}
