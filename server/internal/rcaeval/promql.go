package rcaeval

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// A small PromQL: enough of the language for the queries an algorithm or a model plausibly sends,
// parsed into a tree and evaluated against the store. What it does not support is rejected with an
// error, never answered with nothing.

type tokKind int

const (
	tEOF tokKind = iota
	tIdent
	tNumber
	tDuration
	tString
	tOp // + - * / % ^ == != <= >= < > = =~ !~
	tLParen
	tRParen
	tLBrace
	tRBrace
	tLBrack
	tRBrack
	tComma
	tColon
)

type token struct {
	kind tokKind
	text string
	num  float64
	pos  int
}

func lex(src string) ([]token, error) {
	var out []token
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '(':
			out = append(out, token{kind: tLParen, text: "(", pos: i})
			i++
		case c == ')':
			out = append(out, token{kind: tRParen, text: ")", pos: i})
			i++
		case c == '{':
			out = append(out, token{kind: tLBrace, text: "{", pos: i})
			i++
		case c == '}':
			out = append(out, token{kind: tRBrace, text: "}", pos: i})
			i++
		case c == '[':
			out = append(out, token{kind: tLBrack, text: "[", pos: i})
			i++
		case c == ']':
			out = append(out, token{kind: tRBrack, text: "]", pos: i})
			i++
		case c == ',':
			out = append(out, token{kind: tComma, text: ",", pos: i})
			i++
		case c == ':' && (len(out) == 0 || out[len(out)-1].kind != tIdent):
			out = append(out, token{kind: tColon, text: ":", pos: i})
			i++
		case c == '"' || c == '\'' || c == '`':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' && c != '`' {
					j++
				}
				j++
			}
			if j >= len(src) {
				return nil, fmt.Errorf("unterminated quoted string at position %d", i)
			}
			raw := src[i : j+1]
			var s string
			var err error
			switch c {
			case '`':
				s = raw[1 : len(raw)-1]
			case '\'':
				s, err = strconv.Unquote(`"` + strings.ReplaceAll(strings.ReplaceAll(raw[1:len(raw)-1], `\'`, `'`), `"`, `\"`) + `"`)
			default:
				s, err = strconv.Unquote(raw)
			}
			if err != nil {
				return nil, fmt.Errorf("invalid string %s: %v", raw, err)
			}
			out = append(out, token{kind: tString, text: s, pos: i})
			i = j + 1
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '.') {
				j++
			}
			if j < len(src) && strings.ContainsRune("smhdwy", rune(src[j])) {
				k := j
				for k < len(src) && (src[k] >= '0' && src[k] <= '9' || unicode.IsLetter(rune(src[k]))) {
					k++
				}
				secs, err := parseDuration(src[i:k])
				if err != nil {
					return nil, err
				}
				out = append(out, token{kind: tDuration, text: src[i:k], num: secs, pos: i})
				i = k
				continue
			}
			if j < len(src) && (src[j] == 'e' || src[j] == 'E') {
				j++
				if j < len(src) && (src[j] == '+' || src[j] == '-') {
					j++
				}
				for j < len(src) && src[j] >= '0' && src[j] <= '9' {
					j++
				}
			}
			v, err := strconv.ParseFloat(src[i:j], 64)
			if err != nil {
				return nil, fmt.Errorf("invalid number %q", src[i:j])
			}
			out = append(out, token{kind: tNumber, text: src[i:j], num: v, pos: i})
			i = j
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(src) && (src[j] == '_' || src[j] == ':' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9') {
				j++
			}
			word := src[i:j]
			switch strings.ToLower(word) {
			case "inf":
				out = append(out, token{kind: tNumber, text: word, num: math.Inf(1), pos: i})
			case "nan":
				out = append(out, token{kind: tNumber, text: word, num: math.NaN(), pos: i})
			default:
				out = append(out, token{kind: tIdent, text: word, pos: i})
			}
			i = j
		default:
			two := ""
			if i+1 < len(src) {
				two = src[i : i+2]
			}
			switch two {
			case "==", "!=", "<=", ">=", "=~", "!~":
				out = append(out, token{kind: tOp, text: two, pos: i})
				i += 2
				continue
			}
			if strings.ContainsRune("+-*/%^<>=", rune(c)) {
				out = append(out, token{kind: tOp, text: string(c), pos: i})
				i++
				continue
			}
			return nil, fmt.Errorf("unexpected character %q at position %d", c, i)
		}
	}
	return append(out, token{kind: tEOF, pos: len(src)}), nil
}

var durationPart = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)(ms|s|m|h|d|w|y)`)

func parseDuration(s string) (float64, error) {
	parts := durationPart.FindAllStringSubmatchIndex(s, -1)
	total, at := 0.0, 0
	for _, p := range parts {
		if p[0] != at {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		v, _ := strconv.ParseFloat(s[p[2]:p[3]], 64)
		total += v * map[string]float64{"ms": 0.001, "s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800, "y": 31536000}[s[p[4]:p[5]]]
		at = p[1]
	}
	if at != len(s) || total <= 0 {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	return total, nil
}

// ---- the tree ----

type pExpr interface{}

type numberLit struct{ v float64 }

type matcher struct {
	name, op, value string
	re              *regexp.Regexp
}

func (m matcher) matches(v string) bool {
	switch m.op {
	case "=":
		return v == m.value
	case "!=":
		return v != m.value
	case "=~":
		return m.re.MatchString(v)
	}
	return !m.re.MatchString(v)
}

type selector struct {
	matchers []matcher
	rng      float64 // seconds; 0 for an instant vector
	offset   float64
}

// subquery is expr[range:step]: the inner expression evaluated at every multiple of step in
// (t-range, t], giving a range vector, the way Prometheus evaluates subqueries.
type subquery struct {
	e         pExpr
	rng, step float64 // seconds
}

type funcCall struct {
	name string
	args []pExpr
}

type aggregation struct {
	op       string
	by       []string
	without  bool
	grouped  bool
	param    pExpr
	expr     pExpr
	hasParam bool
}

type binaryExpr struct {
	op       string
	lhs, rhs pExpr
	boolMod  bool
	on       bool
	ignoring bool
	labels   []string
}

type unary struct {
	neg bool
	e   pExpr
}

// ---- the parser ----

type parser struct {
	toks []token
	i    int
}

func (p *parser) peek() token { return p.toks[p.i] }
func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}
	return t
}

func (p *parser) expect(kind tokKind, what string) (token, error) {
	t := p.next()
	if t.kind != kind {
		return t, fmt.Errorf("unexpected %s at position %d, expected %s", describe(t), t.pos, what)
	}
	return t, nil
}

func describe(t token) string {
	if t.kind == tEOF {
		return "end of input"
	}
	return fmt.Sprintf("%q", t.text)
}

func parsePromQL(src string) (pExpr, error) {
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	e, err := p.expr(0)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tEOF {
		return nil, fmt.Errorf("unexpected %s at position %d", describe(t), t.pos)
	}
	return e, nil
}

var precedence = map[string]int{"or": 1, "and": 2, "unless": 2, "==": 3, "!=": 3, "<=": 3, ">=": 3, "<": 3, ">": 3, "+": 4, "-": 4, "*": 5, "/": 5, "%": 5, "^": 6}

func isComparison(op string) bool {
	switch op {
	case "==", "!=", "<=", ">=", "<", ">":
		return true
	}
	return false
}

func isSetOp(op string) bool { return op == "and" || op == "or" || op == "unless" }

func (p *parser) binOp() (string, bool) {
	t := p.peek()
	switch {
	case t.kind == tOp && t.text != "=" && t.text != "=~" && t.text != "!~":
		return t.text, true
	case t.kind == tIdent && (t.text == "and" || t.text == "or" || t.text == "unless"):
		return t.text, true
	}
	return "", false
}

func (p *parser) expr(minPrec int) (pExpr, error) {
	lhs, err := p.unaryExpr()
	if err != nil {
		return nil, err
	}
	for {
		op, ok := p.binOp()
		if !ok || precedence[op] < minPrec {
			return lhs, nil
		}
		p.next()
		b := &binaryExpr{op: op, lhs: lhs}
		if t := p.peek(); t.kind == tIdent && t.text == "bool" {
			if !isComparison(op) {
				return nil, fmt.Errorf("bool modifier can only be used on comparison operators")
			}
			p.next()
			b.boolMod = true
		}
		if t := p.peek(); t.kind == tIdent && (t.text == "on" || t.text == "ignoring") {
			p.next()
			b.on, b.ignoring = t.text == "on", t.text == "ignoring"
			if b.labels, err = p.labelList(); err != nil {
				return nil, err
			}
		}
		if t := p.peek(); t.kind == tIdent && (t.text == "group_left" || t.text == "group_right") {
			return nil, fmt.Errorf("%s (many-to-one matching) is not supported by this stand-in", t.text)
		}
		next := precedence[op] + 1
		if op == "^" {
			next = precedence[op] // right-associative
		}
		if b.rhs, err = p.expr(next); err != nil {
			return nil, err
		}
		lhs = b
	}
}

func (p *parser) unaryExpr() (pExpr, error) {
	if t := p.peek(); t.kind == tOp && (t.text == "-" || t.text == "+") {
		p.next()
		e, err := p.unaryExpr()
		if err != nil {
			return nil, err
		}
		if t.text == "+" {
			return e, nil
		}
		if n, ok := e.(*numberLit); ok {
			return &numberLit{-n.v}, nil
		}
		return &unary{neg: true, e: e}, nil
	}
	return p.postfix()
}

func (p *parser) postfix() (pExpr, error) {
	e, err := p.primary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		switch {
		case t.kind == tLBrack:
			sel, ok := e.(*selector)
			p.next()
			d := p.next()
			if d.kind != tDuration {
				return nil, fmt.Errorf("unexpected %s at position %d, expected a duration like 5m", describe(d), d.pos)
			}
			if c := p.peek(); c.kind == tColon {
				p.next()
				step, err := p.expect(tDuration, "a subquery step like 5s (this stand-in has no default step)")
				if err != nil {
					return nil, err
				}
				if _, err := p.expect(tRBrack, "]"); err != nil {
					return nil, err
				}
				e = &subquery{e: e, rng: d.num, step: step.num}
				continue
			}
			if _, err := p.expect(tRBrack, "]"); err != nil {
				return nil, err
			}
			if !ok || sel.rng > 0 {
				return nil, fmt.Errorf("ranges only allowed for vector selectors")
			}
			sel.rng = d.num
		case t.kind == tIdent && t.text == "offset":
			sel, ok := e.(*selector)
			if !ok {
				return nil, fmt.Errorf("offset is only supported on selectors here")
			}
			p.next()
			neg := false
			if m := p.peek(); m.kind == tOp && m.text == "-" {
				p.next()
				neg = true
			}
			d, err := p.expect(tDuration, "a duration")
			if err != nil {
				return nil, err
			}
			sel.offset = d.num
			if neg {
				sel.offset = -d.num
			}
		default:
			return e, nil
		}
	}
}

var aggregations = map[string]bool{"sum": true, "max": true, "min": true, "avg": true, "count": true, "group": true, "topk": true, "bottomk": true}
var unsupportedAggs = map[string]bool{"stddev": true, "stdvar": true, "quantile": true, "count_values": true, "limitk": true, "limit_ratio": true}

func (p *parser) primary() (pExpr, error) {
	t := p.next()
	switch t.kind {
	case tNumber:
		return &numberLit{t.num}, nil
	case tDuration:
		return &numberLit{t.num}, nil
	case tString:
		return nil, fmt.Errorf("string literals are not supported here (position %d)", t.pos)
	case tLParen:
		e, err := p.expr(0)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(tRParen, ")"); err != nil {
			return nil, err
		}
		return e, nil
	case tLBrace:
		p.i--
		return p.selector("")
	case tIdent:
		name := t.text
		if unsupportedAggs[name] {
			return nil, fmt.Errorf("aggregation %s is not supported by this stand-in", name)
		}
		if aggregations[name] {
			if n := p.peek(); n.kind == tLParen || n.kind == tIdent && (n.text == "by" || n.text == "without") {
				return p.aggregation(name)
			}
		}
		if n := p.peek(); n.kind == tLParen {
			if _, ok := functions[name]; !ok {
				return nil, fmt.Errorf("function %q is not supported by this stand-in", name)
			}
			p.next()
			var args []pExpr
			if p.peek().kind != tRParen {
				for {
					a, err := p.expr(0)
					if err != nil {
						return nil, err
					}
					args = append(args, a)
					if p.peek().kind != tComma {
						break
					}
					p.next()
				}
			}
			if _, err := p.expect(tRParen, ")"); err != nil {
				return nil, err
			}
			return &funcCall{name: name, args: args}, nil
		}
		switch name {
		case "by", "without", "on", "ignoring", "bool", "offset", "and", "or", "unless", "group_left", "group_right":
			return nil, fmt.Errorf("unexpected keyword %q at position %d", name, t.pos)
		}
		return p.selector(name)
	}
	return nil, fmt.Errorf("unexpected %s at position %d", describe(t), t.pos)
}

func (p *parser) labelList() ([]string, error) {
	if _, err := p.expect(tLParen, "("); err != nil {
		return nil, err
	}
	var out []string
	if p.peek().kind == tRParen {
		p.next()
		return out, nil
	}
	for {
		t, err := p.expect(tIdent, "a label name")
		if err != nil {
			return nil, err
		}
		out = append(out, t.text)
		n := p.next()
		if n.kind == tRParen {
			return out, nil
		}
		if n.kind != tComma {
			return nil, fmt.Errorf("unexpected %s at position %d in a label list", describe(n), n.pos)
		}
		if p.peek().kind == tRParen {
			p.next()
			return out, nil
		}
	}
}

func (p *parser) aggregation(op string) (pExpr, error) {
	a := &aggregation{op: op}
	grouping := func() error {
		if t := p.peek(); t.kind == tIdent && (t.text == "by" || t.text == "without") {
			if a.grouped {
				return fmt.Errorf("grouping given twice for %s", op)
			}
			p.next()
			a.grouped, a.without = true, t.text == "without"
			var err error
			a.by, err = p.labelList()
			return err
		}
		return nil
	}
	if err := grouping(); err != nil {
		return nil, err
	}
	if _, err := p.expect(tLParen, "("); err != nil {
		return nil, err
	}
	first, err := p.expr(0)
	if err != nil {
		return nil, err
	}
	if op == "topk" || op == "bottomk" {
		if _, err := p.expect(tComma, ","); err != nil {
			return nil, err
		}
		a.param, a.hasParam = first, true
		if first, err = p.expr(0); err != nil {
			return nil, err
		}
	}
	a.expr = first
	if _, err := p.expect(tRParen, ")"); err != nil {
		return nil, err
	}
	if err := grouping(); err != nil {
		return nil, err
	}
	return a, nil
}

func (p *parser) selector(name string) (pExpr, error) {
	s := &selector{}
	if name != "" {
		s.matchers = append(s.matchers, matcher{name: "__name__", op: "=", value: name})
	}
	if p.peek().kind == tLBrace {
		p.next()
		for p.peek().kind != tRBrace {
			lt, err := p.expect(tIdent, "a label name")
			if err != nil {
				return nil, err
			}
			ot := p.next()
			if ot.kind != tOp || ot.text != "=" && ot.text != "!=" && ot.text != "=~" && ot.text != "!~" {
				return nil, fmt.Errorf("unexpected %s at position %d, expected a label matcher operator", describe(ot), ot.pos)
			}
			vt, err := p.expect(tString, "a quoted label value")
			if err != nil {
				return nil, err
			}
			m := matcher{name: lt.text, op: ot.text, value: vt.text}
			if m.op == "=~" || m.op == "!~" {
				if m.re, err = regexp.Compile("^(?:" + vt.text + ")$"); err != nil {
					return nil, fmt.Errorf("invalid regular expression %q: %v", vt.text, err)
				}
			}
			s.matchers = append(s.matchers, m)
			if p.peek().kind == tComma {
				p.next()
			} else if p.peek().kind != tRBrace {
				t := p.peek()
				return nil, fmt.Errorf("unexpected %s at position %d in a selector", describe(t), t.pos)
			}
		}
		p.next()
	}
	if len(s.matchers) == 0 {
		return nil, fmt.Errorf("vector selector must contain at least one matcher")
	}
	empty := true
	for _, m := range s.matchers {
		if !m.matches("") {
			empty = false
		}
	}
	if empty {
		return nil, fmt.Errorf("vector selector must contain at least one non-empty matcher")
	}
	return s, nil
}
