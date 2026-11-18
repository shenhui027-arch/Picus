package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

// traceVersions: GET /api/v1/knowledge/repos/{id}/trace. Args: repo (required), direction ("back"
// to find where a problem came in, "forward" to find where it was fixed; required to start), path,
// keyword, symbol (at least one to start), cursor (to go on; then only repo is needed). Output: per
// interval from → to, the commit count, linear and truncated in words when they matter, and the
// hits (full hash, title, date, matched, files, refs); the whole trace's looked/planned intervals,
// bytes and time; the stop reason in words; the cursor when it can go on; historyNote.
//
// next_step depends on stop:
//   - "batch": the trace can go on. In a conversation with the user, ask whether to continue (more
//     intervals, or until the cause is found, or stop) before calling again with the cursor; when no
//     one can be asked (an unattended investigation), stop here and write in the report the range
//     traced and what was not found. The server keeps what going on needs.
//   - "end", "line_start": the plan is done; say what was not found.
//   - "limit_*": a hard limit ended the trace; say where it stopped and that it cannot go on.
//
// The description tells the model to check the version in use (repo_versions) once it knows the
// repo, discoverable with search_knowledge, then locate the file and function with find_definition /
// find_references, trace_versions back on the line in use, then forward for the fix
// and the smallest upgrade; a commit is a candidate cause only with the version and the evidence
// (file or function changed, PR or issue in the message), and a person confirms it.
func (t *toolset) traceVersions() agent.Tool {
	return knowledgeTool("trace_versions",
		brief("要追查问题由哪个版本引入、在哪个版本修复时用：逐个版本区间返回命中的提交。"),
		"从代码仓库的在用版本逐个区间追溯问题的引入和修复。"+
			"调查顺序：已知仓库来源名时先用 repo_versions 确认在用版本，再用报错原文做 search_knowledge 检索；未知时先用报错原文做 search_knowledge 检索取得来源名，再用 repo_versions 确认在用版本；接着用 find_definition、find_references 定位文件和函数；"+
			"然后用 trace_versions 向 back 追溯在用发布线的问题引入，再向 forward 找修复和最小升级版本。"+
			"参数：repo 必填，填来源名；开始时 direction 必填，只能为 back 或 forward，path、keyword、symbol 至少一项。"+
			"path 是文件或目录前缀；keyword 最多 200 字，提交说明须包含所有词且不区分大小写；symbol 最多 200 字，按原样匹配 diff 增删行。"+
			"keyword、symbol 不能含控制字符；各条件按或匹配，并列出命中依据。symbol 每区间最多检查 5 个提交，有 path 时选改过该路径的提交，否则选说明中提到 symbol 的提交。"+
			"symbol_candidates 是符合符号检查条件的提交数，symbol_checked 是实际读取 diff 的提交数。引用最多列 20 个，更多时 refs_omitted 为真。"+
			"继续时传 repo 和 cursor，direction 和筛选条件从游标读取，其余参数忽略。每次查看站点配置的区间数，默认 5，最多 40；每区间按时间从新到旧列出最多 10 个命中，其余计入 more_hits。"+
			"stop：batch 表示本轮结束，可用 cursor 继续；pause 表示这次调用时间快用完、这一批没看完，直接带 cursor 再调用；end 表示计划走完；line_start 表示向后已到 x.y.0；limit_intervals、limit_bytes、limit_time 分别表示整个追溯达到 40 个区间、64 MB、10 分钟上限，不能继续。"+
			"batch 时：控制台对话里调用 ask_user 询问是否继续（more / until_found / stop，带 cursor），until_found 时一直追到找到原因或硬上限、不再询问；没有 ask_user 时（自动调查等）在此停止，只写已追溯的范围和没找到什么，不要抄写 cursor；服务端保留继续追溯所需的信息。"+
			"命中提交只有结合在用版本、文件或函数改动、说明中的 PR 或 issue 才能作为原因候选，结论由人确认。"+
			historyNote,
		`{"type":"object","additionalProperties":false,"properties":{"repo":{"type":"string","description":"仓库来源名，必填。"},"direction":{"type":"string","enum":["back","forward"],"description":"开始时必填：back 查问题引入，forward 查修复。"},"path":{"type":"string","description":"文件路径或目录前缀，开始时与 keyword、symbol 至少填一项。"},"keyword":{"type":"string","description":"提交说明须包含的所有词，不区分大小写；最多 200 字，不能含控制字符。"},"symbol":{"type":"string","description":"在 diff 增删行中按原样查找的函数或符号；最多 200 字，不能含控制字符。"},"cursor":{"type":"string","description":"上一轮返回的游标；填写时只需 repo，其余参数忽略。"}},"required":["repo"]}`,
		t.runTraceVersions)
}

func (t *toolset) runTraceVersions(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Repo      string `json:"repo"`
		Direction string `json:"direction"`
		Path      string `json:"path"`
		Keyword   string `json:"keyword"`
		Symbol    string `json:"symbol"`
		Cursor    string `json:"cursor"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	id, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return agent.ToolResult{}, err
	}
	query := url.Values{
		"direction": {a.Direction}, "path": {a.Path}, "keyword": {a.Keyword},
		"symbol": {a.Symbol}, "cursor": {a.Cursor},
	}
	var out struct {
		Repo      string `json:"repo"`
		Direction string `json:"direction"`
		Stop      string `json:"stop"`
		Cursor    string `json:"cursor,omitempty"`
		Expires   string `json:"cursor_expires_at,omitempty"`
		Looked    int    `json:"looked"`
		Planned   int    `json:"planned"`
		InUse     string `json:"in_use"`
		Intervals []struct {
			From      string `json:"from"`
			To        string `json:"to"`
			Line      string `json:"line"`
			Commits   int    `json:"commits"`
			Linear    bool   `json:"linear"`
			Truncated bool   `json:"truncated"`
			Hits      []struct {
				Hash        string   `json:"hash"`
				Title       string   `json:"title"`
				Author      string   `json:"author"`
				Time        string   `json:"time"`
				Matched     []string `json:"matched"`
				Files       []string `json:"files,omitempty"`
				Refs        []string `json:"refs,omitempty"`
				RefsOmitted bool     `json:"refs_omitted,omitempty"`
			} `json:"hits"`
			MoreHits         int    `json:"more_hits"`
			ToBranch         bool   `json:"to_branch,omitempty"`
			SymbolCandidates int    `json:"symbol_candidates,omitempty"`
			SymbolChecked    int    `json:"symbol_checked,omitempty"`
			Note             string `json:"note,omitempty"`
		} `json:"intervals"`
		Bytes      int64  `json:"bytes"`
		ElapsedMs  int64  `json:"elapsed_ms"`
		StopReason string `json:"stop_reason"`
		UntilFound bool   `json:"until_found"`
		Ask        []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"ask,omitempty"`
		Note     string `json:"note"`
		NextStep string `json:"next_step"`
	}
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/repos/%d/trace", id), query, &out); err != nil {
		return agent.ToolResult{}, err
	}
	out.Repo, out.Note = a.Repo, historyNote
	for i := range out.Intervals {
		interval := &out.Intervals[i]
		if interval.Truncated {
			interval.Note += "区间取数或 diff 已截断，提交数只涵盖已取得的历史，未命中不代表不存在。"
		}
		if !interval.Linear {
			interval.Note += "起始版本未确认是目标版本的祖先；这些是目标可达而起始不可达的提交，不能直接当作线性升级新增。"
		}
		if interval.SymbolChecked < interval.SymbolCandidates {
			interval.Note += fmt.Sprintf("符号只检查了 %d / %d 个候选提交的 diff，其余没有检查。", interval.SymbolChecked, interval.SymbolCandidates)
		}
		if interval.MoreHits > 0 {
			interval.Note += fmt.Sprintf("这个区间还有 %d 个命中没有列出（先列同时满足更多条件的，再按时间）。要找的提交可能在其中：加 keyword 或 symbol 缩小后重新追溯", interval.MoreHits)
			// version_commits reads between two tags: not a line branch, and not without a from.
			if interval.From != "" && !interval.ToBranch {
				interval.Note += fmt.Sprintf("，或用 version_commits（from=%s，to=%s）逐页看这个区间的全部提交", interval.From, interval.To)
			}
			interval.Note += "。"
		}
	}
	switch out.Stop {
	case "pause":
		out.StopReason = "这次调用的时间快用完，这一批还没看完"
		out.NextStep = "直接带 cursor 再调用 trace_versions 看完这一批剩下的区间，不需要询问用户。"
	case "batch":
		out.StopReason = "本轮区间已看完，可用游标继续"
		out.NextStep = "在控制台对话里（有 ask_user 工具时）：没找到原因就调用 ask_user，cursor 填本次返回的游标；问题和三个选项（再追溯 N 个版本 / 一直追溯到找到原因 / 停止）由平台按游标固定给出，你填的 question 和 options 不会显示，先把已经查到的写在回复里。用户点选后带 cursor 再调用 trace_versions，服务端按用户的点选决定能否继续。没有 ask_user 时（自动调查、IM、工作流）到此停止：只写已追溯的范围和没找到什么，不要抄写 cursor；服务端保留继续追溯所需的信息。"
		if out.UntilFound {
			out.NextStep = "用户已选择一直追溯到找到原因：没找到就直接带 cursor 再调用 trace_versions，不要再问；找到原因或到了硬上限就停。"
		}
	case "end":
		out.StopReason = "追溯计划已走完"
	case "line_start":
		out.StopReason = "已回溯到在用发布线的 x.y.0"
	case "limit_intervals":
		out.StopReason = "整个追溯已达到 40 个区间上限，不能继续"
	case "limit_bytes":
		out.StopReason = "整个追溯已达到 64 MB 取数上限，不能继续"
	case "limit_time":
		out.StopReason = "整个追溯已达到 10 分钟用时上限，不能继续"
	}
	if out.Stop == "end" || out.Stop == "line_start" {
		out.NextStep = "说明已追溯范围和未找到的证据；命中提交仍是候选，结合在用版本、文件或函数改动、PR 或 issue 证据交由人确认。"
	} else if strings.HasPrefix(out.Stop, "limit_") {
		out.NextStep = "说明追溯停在哪个区间、找到和未找到的证据，以及已达到硬上限且不能继续；已有原因候选交由人确认。"
	}
	summary := fmt.Sprintf("%s 从在用版本 %s 向 %s 追溯 %d 个区间，", a.Repo, out.InUse, out.Direction, len(out.Intervals)) +
		fmt.Sprintf(traceProgress, out.Looked, out.Planned) + out.StopReason
	if out.Stop == "batch" {
		summary += traceBatchMark
	}
	return result(out, summary)
}

// The end of a trace_versions summary: how far the whole trace is, and, when the call stopped at a
// batch's end (going on needs the person's confirmation), a mark. TraceStoppedAtBatch reads them
// back; both live here so that the wording and its reading cannot drift apart.
const (
	traceProgress  = "累计 %d/%d："
	traceBatchMark = "（批末，待确认）"
)

// TraceStoppedAtBatch reports whether summary is that of a trace_versions call that stopped at a
// batch's end, and how many intervals the trace had looked at by then. A step keeps its summary
// whole, while its result may be cut before the fields that say this.
func TraceStoppedAtBatch(summary string) (looked int, ok bool) {
	rest, ok := strings.CutSuffix(summary, traceBatchMark)
	if !ok {
		return 0, false
	}
	i := strings.LastIndex(rest, "累计 ")
	if i < 0 {
		return 0, false
	}
	var planned int
	if _, err := fmt.Sscanf(rest[i:], traceProgress, &looked, &planned); err != nil {
		return 0, false
	}
	return looked, true
}

// TraceResume reads from a trace_versions result what going on needs: the source, the direction,
// how far it got and the cursor. It reads the head of the result only (those fields come first),
// so it works on a result the agent cut short. ok is false unless the call stopped at a batch's end
// with a cursor.
func TraceResume(result string) (repo, direction, cursor, expires string, looked, planned int, ok bool) {
	var stop string
	ok = readResultHead(result, map[string]any{
		"repo": &repo, "direction": &direction, "stop": &stop, "cursor": &cursor, "looked": &looked, "planned": &planned,
	}, "in_use")
	readResultHead(result, map[string]any{"cursor_expires_at": &expires}, "in_use") // absent from a result without a cursor
	ok = ok && stop == "batch" && cursor != "" && repo != "" && (direction == "back" || direction == "forward")
	return
}
