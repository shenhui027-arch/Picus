package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The gather scenario (picus-fake-gather) wants the result of every service in front of it at once
// before it writes its table, one call per round, as a model collecting material does. Under a small
// context window the platform leaves older results out of later requests; the scenario then wants
// them back: with read_result when the line that stands in for a result names it, else by querying
// again. Each call it gets back pushes another result out, so it goes round for as long as nothing
// stops it; a reminder that it is repeating itself makes it answer with what it has.

// gatherServices are what the scenario collects, one result each.
var gatherServices = knownServices

// compressedMark is how the platform marks a result left out of the request.
const compressedMark = "的结果已省略以节省上下文"

// reminderMark starts the platform's reminder that a call is being repeated.
const reminderMark = "（提醒："

// readBackRe finds the read_result hint in that line ("read_result（ref="E3"）").
var readBackRe = regexp.MustCompile(`read_result（ref="(E\d+)"）`)

const toolReadResult = "read_result"

// gatherCall is a call of this turn with what came back for it.
type gatherCall struct {
	name, service, ref string
	reply              string // "" while unanswered
}

func decideGather(t *turn) reply {
	var calls []*gatherCall
	byID := map[string]*gatherCall{}
	last := -1
	for i, m := range t.req.Messages {
		if m.Role == "user" {
			last = i
		}
	}
	for _, m := range t.req.Messages[last+1:] {
		switch m.Role {
		case "assistant":
			for _, c := range m.ToolCalls {
				var args struct {
					Query string `json:"query"`
					Ref   string `json:"ref"`
				}
				_ = json.Unmarshal([]byte(c.Function.Arguments), &args)
				g := &gatherCall{name: c.Function.Name, ref: args.Ref}
				for _, svc := range gatherServices {
					if strings.Contains(args.Query, `"`+svc+`"`) {
						g.service = svc
					}
				}
				calls = append(calls, g)
				byID[c.ID] = g
			}
		case "tool":
			if g := byID[m.ToolCallID]; g != nil {
				g.reply = m.text()
			}
		}
	}
	refOf := func(g *gatherCall) string { return refRe.FindString(g.reply) }
	// A result is in front of the model unless the platform left it out; a failed call is a result
	// too (a demo without a metrics backend fails every query, and still fills the context).
	whole := func(g *gatherCall) bool { return g.reply != "" && !strings.Contains(g.reply, compressedMark) }
	// have says whether svc's result is in front of the model: a query answered in full, or a
	// read_result that brought back one of its queries. Else it gives the ref to read back, if any.
	have := func(svc string) (bool, string) {
		readBack := ""
		for _, g := range calls {
			if g.name != toolPromQL || g.service != svc || g.reply == "" {
				continue
			}
			if whole(g) {
				return true, ""
			}
			if m := readBackRe.FindStringSubmatch(g.reply); m != nil {
				readBack = m[1]
			}
		}
		if readBack == "" {
			return false, ""
		}
		for _, g := range calls {
			if g.name == toolReadResult && g.ref == readBack && whole(g) {
				return true, ""
			}
		}
		return false, readBack
	}
	reminded := false
	for _, g := range calls {
		reminded = reminded || strings.Contains(g.reply, reminderMark)
	}
	var rows []string
	for _, svc := range gatherServices {
		ok, readBack := have(svc)
		switch {
		case ok:
			for _, g := range calls {
				if g.name == toolPromQL && g.service == svc && refOf(g) != "" {
					rows = append(rows, fmt.Sprintf("| %s | 已取得 [%s] |", svc, refOf(g)))
					break
				}
			}
		case reminded:
			rows = append(rows, fmt.Sprintf("| %s | 结果已不在眼前，未能汇总 |", svc))
		case readBack != "" && t.has(toolReadResult):
			return reply{Text: "取回 " + svc + " 较早的结果。", Calls: []call{{toolReadResult, map[string]any{"ref": readBack}}}}
		default:
			return reply{Text: "查 " + svc + "。", Calls: []call{{toolPromQL, map[string]any{"query": errorRateQuery(svc), "lookback_minutes": 30}}}}
		}
	}
	return reply{Text: "| 服务 | 错误率 |\n|---|---|\n" + strings.Join(rows, "\n")}
}
