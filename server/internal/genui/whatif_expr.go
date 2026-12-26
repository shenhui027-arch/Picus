package genui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// WhatIfFormulaVersion identifies newly evaluated scenarios. Existing reports
// keep their frozen numbers and display cells, regardless of formula version.
const WhatIfFormulaVersion = 1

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

// WhatIfExpr is a parsed formula. Parsing checks the entire grammar, including
// arity and declared names, without depending on any current slider value.
type WhatIfExpr struct {
	whatIfToken
	args []*WhatIfExpr
}

func ParseWhatIfExpr(expr string, vars map[string]float64) (*WhatIfExpr, error) {
	tokens, ok := tokenizeWhatIf(expr)
	if !ok {
		return nil, fmt.Errorf("请使用 1–%d 字节的变量、十进制数、四则运算或支持的函数", whatIfMaxExprLen)
	}
	p := whatIfParser{tokens: tokens, vars: vars}
	root, err := p.parseBinary(0, 0)
	if err != nil {
		return nil, err
	}
	if p.pos != len(tokens) {
		return nil, fmt.Errorf("多余的符号，请检查运算符或括号")
	}
	return root, nil
}

func (p *whatIfParser) take(kind whatIfTokenKind) bool {
	if p.pos >= len(p.tokens) || p.tokens[p.pos].kind != kind {
		return false
	}
	p.pos++
	return true
}

// The depth budget counts precedence levels just like the browser parser.
func (p *whatIfParser) parseBinary(level, depth int) (*WhatIfExpr, error) {
	if level == 2 {
		return p.parseUnary(depth)
	}
	left, err := p.parseBinary(level+1, depth+1)
	if err != nil {
		return nil, err
	}
	for p.pos < len(p.tokens) {
		op := p.tokens[p.pos]
		if op.kind != whatIfTokOp || !strings.Contains([]string{"+-", "*/"}[level], op.text) {
			break
		}
		p.pos++
		right, err := p.parseBinary(level+1, depth+1)
		if err != nil {
			return nil, err
		}
		left = &WhatIfExpr{op, []*WhatIfExpr{left, right}}
	}
	return left, nil
}

func (p *whatIfParser) parseUnary(depth int) (*WhatIfExpr, error) {
	if depth+1 > whatIfMaxParseDepth {
		return nil, fmt.Errorf("表达式嵌套过深，请简化")
	}
	if p.pos >= len(p.tokens) {
		return nil, fmt.Errorf("表达式不完整，请补全操作数")
	}
	t := p.tokens[p.pos]
	p.pos++
	switch t.kind {
	case whatIfTokNumber:
		return &WhatIfExpr{whatIfToken: t}, nil
	case whatIfTokOp:
		if t.text == "+" || t.text == "-" {
			arg, err := p.parseUnary(depth + 1)
			if err != nil {
				return nil, err
			}
			return &WhatIfExpr{t, []*WhatIfExpr{arg}}, nil
		}
	case whatIfTokLParen:
		inner, err := p.parseBinary(0, depth+2)
		if err != nil {
			return nil, err
		}
		if !p.take(whatIfTokRParen) {
			return nil, fmt.Errorf("缺少右括号")
		}
		return inner, nil
	case whatIfTokIdent:
		if !p.take(whatIfTokLParen) {
			if _, ok := p.vars[t.text]; !ok {
				return nil, fmt.Errorf("未声明的变量 %q，请使用 controls 中的 key", t.text)
			}
			return &WhatIfExpr{whatIfToken: t}, nil
		}
		var args []*WhatIfExpr
		for {
			arg, err := p.parseBinary(0, depth+2)
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			if !p.take(whatIfTokComma) {
				break
			}
		}
		if !p.take(whatIfTokRParen) {
			return nil, fmt.Errorf("函数 %s 缺少逗号或右括号", t.text)
		}
		switch t.text {
		case "abs", "ceil", "floor":
			if len(args) != 1 {
				return nil, fmt.Errorf("%s 需要 1 个参数", t.text)
			}
		case "round":
			if len(args) > 2 {
				return nil, fmt.Errorf("round 需要 1 或 2 个参数")
			}
		case "pow":
			if len(args) != 2 {
				return nil, fmt.Errorf("pow 需要 2 个参数")
			}
		case "clamp":
			if len(args) != 3 {
				return nil, fmt.Errorf("clamp 需要 3 个参数")
			}
		case "min", "max":
		default:
			return nil, fmt.Errorf("不支持函数 %q", t.text)
		}
		return &WhatIfExpr{t, args}, nil
	}
	return nil, fmt.Errorf("应为数字、变量、函数或括号内的表达式")
}

// For integer powers the browser and Go square in the same order. Native pow
// implementations can differ by one ulp and cross a later round() boundary.
func whatIfPow(base, exponent float64) float64 {
	if exponent != math.Trunc(exponent) {
		return math.Pow(base, exponent)
	}
	if exponent < 0 {
		base, exponent = 1/base, -exponent
	}
	result := 1.0
	for exponent > 0 {
		half := math.Trunc(exponent / 2)
		if exponent != 2*half {
			result *= base
		}
		exponent = half
		if exponent > 0 {
			base *= base
		}
	}
	return result
}

// Eval returns false for unavailable results (e.g. a temporary zero divisor).
// An unavailable subexpression cannot be hidden by an outer min, max or clamp.
func (e *WhatIfExpr) Eval(vars map[string]float64) (float64, bool) {
	if e == nil {
		return 0, false
	}
	if e.kind == whatIfTokNumber {
		return e.num, true
	}
	if e.kind == whatIfTokIdent && len(e.args) == 0 {
		value, ok := vars[e.text]
		return value, ok && isFiniteNumber(value)
	}
	args := make([]float64, len(e.args))
	for i, arg := range e.args {
		v, ok := arg.Eval(vars)
		if !ok {
			return 0, false
		}
		args[i] = v
	}
	out := args[0]
	switch e.text {
	case "+":
		if len(args) == 2 {
			out += args[1]
		}
	case "-":
		if len(args) == 1 {
			out = -out
		} else {
			out -= args[1]
		}
	case "*":
		out *= args[1]
	case "/":
		if args[1] == 0 {
			return 0, false
		}
		out /= args[1]
	case "min":
		for _, v := range args[1:] {
			out = min(out, v)
		}
	case "max":
		for _, v := range args[1:] {
			out = max(out, v)
		}
	case "clamp":
		out = min(max(args[1], args[2]), max(min(args[1], args[2]), out))
	case "abs":
		out = math.Abs(out)
	case "ceil":
		out = math.Ceil(out)
	case "floor":
		out = math.Floor(out)
	case "round":
		digits := 0.0
		if len(args) == 2 {
			digits = math.Trunc(args[1])
			if digits < -10 || digits > 10 {
				return 0, false
			}
		}
		factor := math.Pow10(int(digits))
		// Math.round resolves exact halves toward +∞. Adding 0.5 first would
		// incorrectly round representable values immediately below a half.
		whole, frac := math.Modf(out * factor)
		if frac >= 0.5 {
			whole++
		} else if frac < -0.5 {
			whole--
		}
		out = whole / factor
	case "pow":
		out = whatIfPow(out, args[1])
	}
	if out == 0 {
		return 0, true
	}
	return out, isFiniteNumber(out)
}
