package assistant

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"picus/internal/pages"
)

const (
	whatIfModeOriginal       = "original"
	whatIfModeAdjusted       = "adjusted"
	whatIfAssumptionOriginal = "original_reply"
	whatIfAssumptionAdjusted = "user_adjusted"
)

type WhatIfOverride struct {
	StepID      int64              `json:"step_id"`
	ComponentID string             `json:"component_id"`
	Values      map[string]float64 `json:"values"`
}

type whatIfTarget struct {
	stepID      int64
	componentID string
}

func whatIfAssumptionNote(source, language string) (string, string) {
	if source == whatIfAssumptionAdjusted {
		switch language {
		case "en":
			return "User-adjusted assumptions · not observed metrics", "pages.whatIf.userAdjusted"
		case "zh-TW":
			return "使用者調整的假設 · 非觀測指標", "pages.whatIf.userAdjusted"
		default:
			return "用户调整的假设 · 非观测指标", "pages.whatIf.userAdjusted"
		}
	}
	switch language {
	case "en":
		return "Original reply assumptions · adjustments not saved", "pages.whatIf.originalReply"
	case "zh-TW":
		return "原回答的假設 · 未儲存本次調整", "pages.whatIf.originalReply"
	default:
		return "原回答的假设 · 未保存本次调整", "pages.whatIf.originalReply"
	}
}

func validateWhatIfOverrides(panels []uiPanel, mode string, overrides []WhatIfOverride) (map[whatIfTarget]map[string]float64, *pages.Issue) {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = whatIfModeOriginal
	}
	bad := func(at, hint string) *pages.Issue {
		return &pages.Issue{At: at, Code: "whatif_override_invalid", Hint: hint}
	}
	switch mode {
	case whatIfModeOriginal:
		if len(overrides) > 0 {
			return nil, bad("what_if_overrides", "默认原回答假设模式不接受覆盖参数，请显式指定 what_if_mode 为 adjusted")
		}
		return nil, nil
	case whatIfModeAdjusted:
		if len(overrides) == 0 {
			return nil, bad("what_if_overrides", "adjusted 模式必须提供至少一组推演参数覆盖")
		}
	default:
		return nil, bad("what_if_mode", "what_if_mode 仅支持 original 或 adjusted")
	}

	available := map[whatIfTarget]map[string]any{}
	for _, panel := range panels {
		for _, c := range panel.args.Components {
			if name, _ := c["component"].(string); name != "WhatIf" {
				continue
			}
			id, _ := c["id"].(string)
			if panel.step.ID > 0 && id != "" {
				available[whatIfTarget{stepID: panel.step.ID, componentID: id}] = c
			}
		}
	}

	validated := make(map[whatIfTarget]map[string]float64, len(overrides))
	for i, ov := range overrides {
		at := fmt.Sprintf("what_if_overrides[%d]", i)
		ov.ComponentID = strings.TrimSpace(ov.ComponentID)
		if ov.StepID <= 0 || ov.ComponentID == "" || len(ov.Values) == 0 {
			return nil, bad(at, "推演覆盖必须包含有效的 step_id、component_id 和参数值")
		}
		target := whatIfTarget{stepID: ov.StepID, componentID: ov.ComponentID}
		if _, dup := validated[target]; dup {
			return nil, bad(at, "同一推演组件不能重复提交覆盖参数")
		}
		comp, ok := available[target]
		if !ok {
			return nil, bad(at, "推演组件引用无效、已过期或不属于当前回复")
		}
		bounds, ok := whatIfControlBounds(comp)
		if !ok {
			return nil, bad(at, "推演组件控制项定义无效")
		}
		cleanValues := make(map[string]float64, len(ov.Values))
		for key, val := range ov.Values {
			b, exists := bounds[key]
			if !exists {
				return nil, bad(at+".values."+key, "推演覆盖包含未知控制项: "+key)
			}
			if !isFiniteNumber(val) || val < b[0] || val > b[1] {
				return nil, bad(at+".values."+key, fmt.Sprintf("控制项 %s 的值超出允许范围 [%v, %v]", key, b[0], b[1]))
			}
			if val == 0 {
				val = 0
			}
			cleanValues[key] = val
		}
		validated[target] = cleanValues
	}
	return validated, nil
}

func whatIfControlBounds(c map[string]any) (map[string][2]float64, bool) {
	controls, _ := c["controls"].([]any)
	if len(controls) == 0 {
		return nil, false
	}
	bounds := make(map[string][2]float64, len(controls))
	for _, raw := range controls {
		ctrl, _ := raw.(map[string]any)
		key, _ := ctrl["key"].(string)
		minVal, minOK := ctrl["min"].(float64)
		maxVal, maxOK := ctrl["max"].(float64)
		if key == "" || !minOK || !maxOK || !isFiniteNumber(minVal) || !isFiniteNumber(maxVal) || maxVal <= minVal {
			return nil, false
		}
		bounds[key] = [2]float64{minVal, maxVal}
	}
	return bounds, true
}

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

func evalWhatIfScenario(c map[string]any, overrides map[string]float64, baselineVars map[string]float64, baselineMetrics []any) (map[string]any, map[string]float64, []any, [][]any, bool) {
	controls, _ := c["controls"].([]any)
	metrics, _ := c["metrics"].([]any)
	if len(controls) == 0 || len(metrics) == 0 {
		return nil, nil, nil, nil, false
	}
	vars := make(map[string]float64, len(controls))
	ctrlItems := make([]map[string]any, 0, len(controls))
	rows := make([][]any, 0, len(controls)+len(metrics)+1)
	for _, raw := range controls {
		ctrl, _ := raw.(map[string]any)
		key, _ := ctrl["key"].(string)
		label, _ := ctrl["label"].(string)
		minVal, minOK := ctrl["min"].(float64)
		maxVal, maxOK := ctrl["max"].(float64)
		defVal, valOK := ctrl["value"].(float64)
		if key == "" || strings.TrimSpace(label) == "" || !minOK || !maxOK || !valOK ||
			!isFiniteNumber(minVal) || !isFiniteNumber(maxVal) || !isFiniteNumber(defVal) || maxVal <= minVal {
			return nil, nil, nil, nil, false
		}
		val := min(maxVal, max(minVal, defVal))
		changed := false
		if overrides != nil {
			if ov, has := overrides[key]; has {
				if !isFiniteNumber(ov) || ov < minVal || ov > maxVal {
					return nil, nil, nil, nil, false
				}
				changed = ov != val
				val = ov
			}
		}
		if val == 0 {
			val = 0
		}
		vars[key] = val
		unit := strings.TrimSpace(stringField(ctrl["unit"]))
		display := compareCardCell(val, unit)
		entry := map[string]any{
			"key":     key,
			"label":   label,
			"value":   val,
			"display": display,
			"min":     minVal,
			"max":     maxVal,
		}
		if unit != "" {
			entry["unit"] = unit
		}
		parts := []string{
			"key=" + key,
			fmt.Sprintf("range=%s–%s", formatWhatIfScalar(minVal, unit), formatWhatIfScalar(maxVal, unit)),
		}
		if step, ok := ctrl["step"].(float64); ok && isFiniteNumber(step) && step > 0 {
			entry["step"] = step
			parts = append(parts, "step="+formatWhatIfScalar(step, ""))
		}
		if overrides != nil {
			entry["changed"] = changed
			if baseVal, ok := baselineVars[key]; ok {
				entry["baseline_value"] = baseVal
				entry["baseline_display"] = compareCardCell(baseVal, unit)
				if changed {
					parts = append(parts, "baseline="+formatWhatIfScalar(baseVal, unit))
				}
			}
		}
		ctrlItems = append(ctrlItems, entry)
		rows = append(rows, []any{label, "input", display, strings.Join(parts, " · ")})
	}

	metricItems := make([]map[string]any, 0, len(metrics))
	metricValues := make([]any, 0, len(metrics))
	for i, raw := range metrics {
		m, _ := raw.(map[string]any)
		label, _ := m["label"].(string)
		expr, _ := m["expr"].(string)
		if strings.TrimSpace(label) == "" || strings.TrimSpace(expr) == "" {
			return nil, nil, nil, nil, false
		}
		unit := strings.TrimSpace(stringField(m["unit"]))
		var numVal any
		var cell any
		if val, ok := evalWhatIfExpr(expr, vars); ok {
			numVal = val
			cell = compareCardCell(val, unit)
		}
		metricValues = append(metricValues, numVal)
		entry := map[string]any{
			"label":   label,
			"expr":    strings.TrimSpace(expr),
			"value":   numVal,
			"display": cell,
		}
		if unit != "" {
			entry["unit"] = unit
		}
		parts := []string{"expr=" + strings.TrimSpace(expr)}
		if warnAt, ok := m["warnAt"].(float64); ok && isFiniteNumber(warnAt) {
			entry["warn_at"] = warnAt
			parts = append(parts, "warnAt="+formatWhatIfScalar(warnAt, unit))
		}
		if badAt, ok := m["badAt"].(float64); ok && isFiniteNumber(badAt) {
			entry["bad_at"] = badAt
			parts = append(parts, "badAt="+formatWhatIfScalar(badAt, unit))
		}
		if maxVal, ok := m["max"].(float64); ok && isFiniteNumber(maxVal) && maxVal > 0 {
			entry["max"] = maxVal
			parts = append(parts, "max="+formatWhatIfScalar(maxVal, unit))
		}
		if inv, ok := m["invertTone"].(bool); ok && inv {
			entry["invert_tone"] = true
		}
		if overrides != nil && i < len(baselineMetrics) {
			baseVal := baselineMetrics[i]
			entry["baseline_value"] = baseVal
			if bv, ok := baseVal.(float64); ok {
				entry["baseline_display"] = compareCardCell(bv, unit)
				parts = append(parts, "baseline="+formatWhatIfScalar(bv, unit))
			} else {
				entry["baseline_display"] = nil
			}
		}
		metricItems = append(metricItems, entry)
		rows = append(rows, []any{label, "metric", cell, strings.Join(parts, " · ")})
	}
	scenario := map[string]any{"controls": ctrlItems, "metrics": metricItems}
	return scenario, vars, metricValues, rows, true
}

func frozenWhatIfBlock(stepID int64, c map[string]any, override map[string]float64, language string) (map[string]any, int) {
	baseline, baseVars, baseMetrics, rows, ok := evalWhatIfScenario(c, nil, nil, nil)
	if !ok {
		return nil, 0
	}
	source := whatIfAssumptionOriginal
	var adjusted map[string]any
	if len(override) > 0 {
		adj, _, _, adjRows, adjOK := evalWhatIfScenario(c, override, baseVars, baseMetrics)
		if !adjOK {
			return nil, 0
		}
		source = whatIfAssumptionAdjusted
		adjusted = adj
		rows = adjRows
	}
	assumptionNote, assumptionNoteKey := whatIfAssumptionNote(source, language)
	rows = append(rows, []any{"assumption", "note", assumptionNote, "source=" + source})

	cols := []pages.Column{
		{Key: "c1", Label: "item"},
		{Key: "c2", Label: "kind"},
		{Key: "c3", Label: "value"},
		{Key: "c4", Label: "detail"},
	}
	tableRows := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		tableRows = append(tableRows, map[string]any{
			"c1": r[0], "c2": r[1], "c3": r[2], "c4": r[3],
		})
	}

	out := map[string]any{
		"kind":                "what_if",
		"assumption_source":   source,
		"assumption_note":     assumptionNote,
		"assumption_note_key": assumptionNoteKey,
		"baseline":            baseline,
		"columns":             cols,
		"rows":                tableRows,
		"total":               len(tableRows),
		"figure": map[string]any{
			"component":         "WhatIf",
			"assumption_source": source,
			"assumption_note":   assumptionNote,
		},
	}
	if stepID > 0 {
		out["step_id"] = stepID
	}
	if cid := strings.TrimSpace(stringField(c["id"])); cid != "" {
		out["component_id"] = cid
	}
	if title := strings.TrimSpace(stringField(c["title"])); title != "" {
		out["title"] = title
	}
	if subtitle := strings.TrimSpace(stringField(c["subtitle"])); subtitle != "" {
		out["subtitle"] = subtitle
	}
	if note := strings.TrimSpace(stringField(c["note"])); note != "" {
		out["note"] = note
	}
	if adjusted != nil {
		out["adjusted"] = adjusted
	}
	return out, len(tableRows)
}

func whatIfTable(c map[string]any) ([]string, [][]any) {
	_, _, _, rows, ok := evalWhatIfScenario(c, nil, nil, nil)
	if !ok {
		return nil, nil
	}
	return []string{"item", "kind", "value", "detail"}, rows
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}
