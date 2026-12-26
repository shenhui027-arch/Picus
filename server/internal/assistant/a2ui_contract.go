package assistant

import (
	"encoding/json"
	"picus/internal/genui"
)

type uiNode struct {
	name  string
	props map[string]any
}

func checkShowUI(raw json.RawMessage) (showUIArgs, []string) {
	visible := map[string]bool{}
	args, problems := inspectUI(raw, false, func(id string, _ uiNode, _ any) { visible[id] = true })
	args.visible = visible
	if len(args.scopeConflicts) > 0 {
		problems = append(problems, `服务请求量和错误率必须按入站请求统计。请在分子、分母均按 span_kind 筛选 SERVER 和 CONSUMER（含 SPAN_KIND_ 前缀），或明确标注为原始 Span 统计。请勿混合两个口径。`)
	}
	return args, problems
}

// Retain numeric literals from the wire for selections; scope and ranking
// checks use the same component tree validated by the standalone renderer.
func inspectUI(raw json.RawMessage, stored bool, figure func(string, uiNode, any)) (showUIArgs, []string) {
	var args showUIArgs
	inspect := genui.Inspect
	if stored {
		inspect = genui.InspectStored
	}
	components, problems := inspect(raw, func(id, name string, props map[string]any, base any) {
		if figure != nil {
			figure(id, uiNode{name: name, props: props}, base)
		}
	})
	if len(problems) > 0 {
		return args, problems
	}
	args.rankGroups = serviceRankings(components)
	args.scopeConflicts = scopeConflicts(components)
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, []string{err.Error()}
	}
	return args, nil
}

func resolveUIPath(root, base any, path string) (any, bool) {
	return genui.ResolvePath(root, base, path)
}

func uiID(path string, value any) error   { return genui.CheckID(path, value) }
func uiCell(path string, value any) error { return genui.CheckCell(path, value) }
