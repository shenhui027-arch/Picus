package agent

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	partialFindingsTokens = 1500 // Estimated token allowance for the evidence lines, including line breaks.
	partialExcerptBytes   = 600  // Byte limit for an individual excerpt before its truncation marker.
)

// msgPartialFindings introduces the unfinished handoff from a specialist.
const msgPartialFindings = "%s 的子任务在结案轮被预算截断，没有写完结论。下面是它已经查到的内容，引用号对应它取得的依据，可以直接在报告里引用：\n"

// partialRef matches whole evidence references, whether bracketed or bare.
var partialRef = regexp.MustCompile(`\bE[0-9]+\b`)

// partialFindings hands back the specialist's text so far and the evidence from its delegation
// step, by ref. Results that were only shown to the specialist stay available through read_result.
func (r *run) partialFindings(parent int64, text string) string {
	type finding struct {
		ref, line, short string
		normal           bool
	}
	var findings []finding
	var failed int
	var citedEvidence bool
	cited := partialRef.FindAllString(text, -1)
	for _, step := range r.steps {
		if step.ParentStepID == nil || *step.ParentStepID != parent || step.Kind != StepTool || step.Ref == "" || step.Origin != "" {
			continue
		}
		switch step.Name {
		case readResultToolName, skillToolName, LoadToolsName:
			continue
		}
		if slices.Contains(cited, step.Ref) {
			citedEvidence = citedEvidence || step.Status == StepOK
			continue
		}
		if step.Status != StepOK {
			failed++
			continue
		}
		_, given, _ := strings.Cut(step.Result, "\n") // past the line that names the call
		if _, kept := r.full[step.Ref]; !kept {
			if r.full == nil {
				r.full = make(map[string]string)
			}
			r.full[step.Ref] = given
		}
		prefix := fmt.Sprintf("- [%s] %s", step.Ref, step.Name)
		summary := strings.Join(strings.Fields(step.Summary), " ")
		f := finding{ref: step.Ref, normal: step.Concluded || step.Observation != ""}
		switch {
		case step.Concluded:
			conclusion, _, _ := strings.Cut(given, fmt.Sprintf(msgConclusionDetail, step.Ref))
			line, _, _ := strings.Cut(strings.TrimSpace(conclusion), "\n")
			f.line = prefix + "：" + strings.TrimSpace(line)
		case f.normal:
			f.line = prefix + "：" + cmp.Or(summary, "无数据")
		default:
			if summary != "" {
				prefix += "（" + summary + "）"
			}
			excerpt, cut := truncate(strings.Join(strings.Fields(given), " "), partialExcerptBytes)
			if cut {
				excerpt += "…"
			}
			f.line, f.short = prefix+"："+excerpt, prefix
		}
		findings = append(findings, f)
	}

	// Spend the allowance on findings first, newest first in each class. Keep each selected
	// line at its original index so both the list and the omitted refs read in step order.
	remaining := partialFindingsTokens * BytesPerToken
	selected := make([]string, len(findings))
	for _, normal := range []bool{false, true} {
		for i := len(findings) - 1; i >= 0; i-- {
			f := findings[i]
			if f.normal != normal {
				continue
			}
			line := f.line
			if len(line)+1 > remaining {
				line = f.short
			}
			if line != "" && len(line)+1 <= remaining {
				selected[i] = line
				remaining -= len(line) + 1
			}
		}
	}

	var lines, omitted []string
	if text != "" {
		lines = append(lines, text)
	}
	if len(findings) > 0 {
		lines = append(lines, "已取得的依据：")
	} else if !citedEvidence {
		lines = append(lines, "专家没有取得任何依据。")
	}
	for i, line := range selected {
		if line == "" {
			omitted = append(omitted, findings[i].ref)
		} else {
			lines = append(lines, line)
		}
	}
	if len(omitted) > 0 {
		lines = append(lines, fmt.Sprintf("另有 %d 次调用未展开：%s（需要时用 read_result 取回，不要重新查询）。", len(omitted), strings.Join(omitted, "、")))
	}
	if failed > 0 {
		lines = append(lines, fmt.Sprintf("另有 %d 次调用失败，没有结果。", failed))
	}
	return strings.Join(lines, "\n")
}
