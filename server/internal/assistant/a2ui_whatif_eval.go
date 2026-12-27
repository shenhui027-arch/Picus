package assistant

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"picus/internal/genui"
	"picus/internal/pages"
)

const (
	whatIfModeOriginal       = "original"
	whatIfModeAdjusted       = "adjusted"
	whatIfAssumptionOriginal = "original_reply"
	whatIfAssumptionAdjusted = "user_adjusted"
)

type WhatIfOverride struct {
	StepID      int64        `json:"step_id"`
	ComponentID string       `json:"component_id"`
	Values      whatIfValues `json:"values"`
}

// A missing adjustment is not a numeric zero, even on grids that include zero.
type whatIfValues map[string]float64

func (values *whatIfValues) UnmarshalJSON(raw []byte) error {
	var input map[string]*float64
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	out := make(whatIfValues, len(input))
	for key, value := range input {
		if value == nil {
			return fmt.Errorf("what_if_overrides values must be numbers")
		}
		out[key] = *value
	}
	*values = out
	return nil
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
		controls, _ := comp["controls"].([]any)
		bounds := make(map[string]genui.WhatIfGrid, len(controls))
		for _, raw := range controls {
			ctrl, _ := raw.(map[string]any)
			grid, ok := genui.NewWhatIfGrid(ctrl)
			if !ok {
				return nil, bad(at, "推演组件控制项定义无效")
			}
			bounds[stringField(ctrl["key"])] = grid
		}
		cleanValues := make(map[string]float64, len(ov.Values))
		for key, val := range ov.Values {
			b, exists := bounds[key]
			if !exists {
				return nil, bad(at+".values."+key, "推演覆盖包含未知控制项: "+key)
			}
			if !b.Aligned(val) {
				return nil, bad(at+".values."+key, fmt.Sprintf("控制项 %s 必须在 [%v, %v] 内，按 min + n × step（%v + n × %v）取值", key, b.Min, b.Max, b.Min, b.Step))
			}
			cleanValues[key] = b.Snap(val)
		}
		validated[target] = cleanValues
	}
	return validated, nil
}

func isFiniteNumber(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// Keep the exact metric value for thresholds. Only the display cell follows
// the browser's toFixed precision (one decimal from 100, two below 100).
func whatIfMetricCell(value float64, unit string) any {
	if math.Trunc(value) != value {
		places := 2
		if math.Abs(value) >= 100 {
			places = 1
		}
		display := new(big.Rat).SetFloat64(value).FloatString(places)
		value, _ = strconv.ParseFloat(display, 64)
		if value == 0 {
			value = 0
		}
	}
	return whatIfScalarCell(value, unit)
}

func whatIfScalarCell(value float64, unit string) any {
	if unit == "" {
		return value
	}
	return formatWhatIfScalar(value, unit)
}

func formatWhatIfScalar(val float64, unit string) string {
	if val == 0 {
		val = 0
	}
	// JSON uses the same exponent thresholds as the browser's String(number).
	raw, _ := json.Marshal(val)
	return compareCardCell(string(raw), unit).(string)
}

// Both scenarios use the same immutable syntax trees. A nil tree marks an
// invalid legacy expression and produces a missing result, never a zero.
func evalWhatIfScenario(c map[string]any, formulas map[string]*genui.WhatIfExpr, overrides, baselineVars map[string]float64, baselineMetrics []any) (map[string]any, map[string]float64, []any, [][]any, bool) {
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
		grid, ok := genui.NewWhatIfGrid(ctrl)
		defVal, valOK := ctrl["value"].(float64)
		if !ok || key == "" || strings.TrimSpace(label) == "" || !valOK || !isFiniteNumber(defVal) {
			return nil, nil, nil, nil, false
		}
		val := grid.Snap(defVal)
		changed := false
		if ov, has := overrides[key]; has {
			changed = ov != val
			val = ov // Already validated and snapped by validateWhatIfOverrides.
		}
		vars[key] = val
		unit := figureUnit("", stringField(ctrl["unit"]))
		display := whatIfScalarCell(val, unit)
		entry := map[string]any{
			"key":     key,
			"label":   label,
			"value":   val,
			"display": display,
			"min":     grid.Min,
			"max":     grid.Last,
		}
		if unit != "" {
			entry["unit"] = unit
		}
		parts := []string{
			"key=" + key,
			fmt.Sprintf("range=%s–%s", formatWhatIfScalar(grid.Min, unit), formatWhatIfScalar(grid.Last, unit)),
		}
		entry["step"] = grid.Step
		parts = append(parts, "step="+formatWhatIfScalar(grid.Step, ""))
		if overrides != nil {
			entry["changed"] = changed
			if baseVal, ok := baselineVars[key]; ok {
				entry["baseline_value"] = baseVal
				entry["baseline_display"] = whatIfScalarCell(baseVal, unit)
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
		unit := figureUnit("", stringField(m["unit"]))
		var numVal any
		var cell any
		formula, compiled := formulas[expr]
		if !compiled {
			formula, _ = genui.ParseWhatIfExpr(expr, vars)
			formulas[expr] = formula
		}
		if val, ok := formula.Eval(vars); ok {
			numVal = val
			cell = whatIfMetricCell(val, unit)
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
				entry["baseline_display"] = whatIfMetricCell(bv, unit)
				parts = append(parts, fmt.Sprint("baseline=", entry["baseline_display"]))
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
	formulas := make(map[string]*genui.WhatIfExpr)
	baseline, baseVars, baseMetrics, rows, ok := evalWhatIfScenario(c, formulas, nil, nil, nil)
	if !ok {
		return nil, 0
	}
	source := whatIfAssumptionOriginal
	var adjusted map[string]any
	if len(override) > 0 {
		adj, _, _, adjRows, adjOK := evalWhatIfScenario(c, formulas, override, baseVars, baseMetrics)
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
		"formula_version":     genui.WhatIfFormulaVersion,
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
	notes := []string{strings.TrimSpace(stringField(c["note"]))}
	aligned, invalid := "历史初值已对齐到最近的可选值", "历史公式无效，该指标不可用"
	switch language {
	case "zh-TW":
		aligned, invalid = "歷史初值已對齊到最近的可選值", "歷史公式無效，該指標不可用"
	case "en":
		aligned, invalid = "Original value aligned to the nearest available step", "Invalid saved formula. Metric unavailable"
	}
	controls, _ := c["controls"].([]any)
	for _, raw := range controls {
		control := raw.(map[string]any)
		grid, _ := genui.NewWhatIfGrid(control)
		if v := baseVars[stringField(control["key"])]; !grid.Aligned(control["value"].(float64)) {
			notes = append(notes, fmt.Sprintf("%s · %s (%v → %v)", control["label"], aligned, control["value"], v))
		}
	}
	metrics, _ := c["metrics"].([]any)
	for _, raw := range metrics {
		metric := raw.(map[string]any)
		if formulas[stringField(metric["expr"])] == nil {
			notes = append(notes, fmt.Sprintf("%s · %s", metric["label"], invalid))
		}
	}
	if note := strings.TrimSpace(strings.Join(notes, "\n")); note != "" {
		out["note"] = note
	}
	if adjusted != nil {
		out["adjusted"] = adjusted
	}
	// The compatibility table also carries a provenance note, not a scenario input or result.
	return out, len(controls) + len(metrics)
}

func whatIfTable(c map[string]any) ([]string, [][]any) {
	_, _, _, rows, ok := evalWhatIfScenario(c, make(map[string]*genui.WhatIfExpr), nil, nil, nil)
	if !ok {
		return nil, nil
	}
	return []string{"item", "kind", "value", "detail"}, rows
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}
