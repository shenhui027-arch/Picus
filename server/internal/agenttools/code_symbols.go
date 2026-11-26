package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/redact"
)

const (
	defaultDefinitionLimit = 10
	defaultReferenceLimit  = 30
	symbolNote             = "按名字出现，未做解析。同名符号、局部变量和字段可能一起出现；要查调用关系用 code_calls。"
)

const symbolSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "description": "只填符号名，区分大小写，不带包名、类名或括号。"},
    "repo": {"type": "string", "description": "仓库来源名，省略时查所有已有图谱的来源。"},
    "path": {"type": "string", "description": "只查此路径前缀下的文件。"},
    "rev": {"type": "string", "description": "标签、分支或完整提交号，省略时查在用版本的图谱。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": %d, "description": "合计最多返回多少条，默认 %d，上限 %d。"}
  },
  "required": ["name"]
}`

type symbolQueryDigest struct {
	Name        string            `json:"name"`
	Hits        []json.RawMessage `json:"hits"`
	Truncated   bool              `json:"truncated"`
	SourceError string            `json:"source_error"`
	Failures    []json.RawMessage `json:"failures"`
	Note        string            `json:"note"`
}

func digestSymbolQuery(tool, found string) func(*symbolQueryDigest) (any, string) {
	return func(v *symbolQueryDigest) (any, string) {
		if v.Name == "" || v.Hits == nil || len(v.Hits) != 0 || v.Truncated || v.SourceError != "" ||
			len(v.Failures) != 0 || strings.Contains(v.Note, "没有可查询的代码图谱。") {
			return nil, ""
		}
		return nil, noDataConclusion(tool, "符号 "+quoted(v.Name), "本次查询中", "所查仓库版本的代码图谱",
			found, "这里只按名字查本次查询范围内的图谱记录。")
	}
}

func (t *toolset) findDefinition() agent.Tool {
	out := knowledgeTool("find_definition", "代码版本", []string{"符号定义", "跳转定义", "symbol", "definition"},
		brief("已知函数或类型名时，查代码图谱中的定义位置和声明。"),
		"按名字查代码图谱中的声明，返回仓库、完整提交号、路径、行号、符号和声明行。"+
			"日志或堆栈给出名字时，用 name 定位定义，有同名声明时按 repo 和 path 缩小范围，再用 read_code 看上下文。"+
			"省略 repo 时只查各来源的图谱位置，指定 repo 可读签名。显式指定 rev 时只查这个版本的图谱。limit 默认 10、上限 50。图谱里没找到时，可以用 search_code 按代码原文找。",
		fmt.Sprintf(symbolSchema, 50, defaultDefinitionLimit, 50), t.runDefinition)
	out.Digest = digestOf(t.verdicts, digestSymbolQuery("find_definition", "没有匹配该名称的定义"))
	return out
}

func (t *toolset) runDefinition(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	return t.symbolQuery(ctx, user, raw, "definitions", defaultDefinitionLimit)
}

func (t *toolset) findReferences() agent.Tool {
	out := knowledgeTool("find_references", "代码版本", []string{"符号引用", "使用位置", "symbol", "references"},
		brief("按名字查图谱，定位符号名出现在哪些代码行。"),
		"按名字查代码图谱，返回每次出现的仓库、完整提交号、路径、行号、所在符号和行文本。"+
			"查配置项或符号名的使用位置时，填 name，有目标范围时可按 repo 和 path 筛选。"+
			symbolNote+"省略 repo 时只查各来源的图谱位置，指定 repo 可读行文本。显式指定 rev 时只查这个版本的图谱。limit 默认 30、上限 200。",
		fmt.Sprintf(symbolSchema, 200, defaultReferenceLimit, 200), t.runReferences)
	out.Digest = digestOf(t.verdicts, digestSymbolQuery("find_references", "没有找到该名称出现的位置"))
	return out
}

func (t *toolset) runReferences(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	return t.symbolQuery(ctx, user, raw, "references", defaultReferenceLimit)
}

// repoID maps a source name to its id through GET /api/v1/knowledge/repos; 0 for "".
func (t *toolset) repoID(ctx context.Context, user auth.User, name string) (int64, error) {
	if name == "" {
		return 0, nil
	}
	var resp struct {
		Items []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := t.get(ctx, user, "/api/v1/knowledge/repos", nil, &resp); err != nil {
		return 0, err
	}
	names := make([]string, len(resp.Items))
	for i, repo := range resp.Items {
		if repo.Name == name {
			return repo.ID, nil
		}
		names[i] = repo.Name
	}
	available := strings.Join(names, "、")
	if len(names) == 0 {
		available = "（无）"
	}
	return 0, userError("没有名为 %q 的仓库来源。现有来源：%s", name, available)
}

func (t *toolset) symbolQuery(ctx context.Context, user auth.User, raw json.RawMessage, endpoint string, defaultLimit int) (agent.ToolResult, error) {
	var a struct {
		Name  string `json:"name"`
		Repo  string `json:"repo"`
		Path  string `json:"path"`
		Rev   string `json:"rev"`
		Limit *int   `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	type source = struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		GraphCommit string `json:"graph_commit"`
	}
	var repos struct {
		Items []source `json:"items"`
	}
	if a.Repo != "" {
		id, err := t.repoID(ctx, user, a.Repo)
		if err != nil {
			return agent.ToolResult{}, err
		}
		repos.Items = []source{{ID: id, Name: a.Repo}}
	} else if err := t.get(ctx, user, "/api/v1/knowledge/repos", nil, &repos); err != nil {
		return agent.ToolResult{}, err
	}
	limit := defaultLimit
	if a.Limit != nil {
		limit = *a.Limit
		if endpoint == "definitions" {
			limit = min(limit, 50)
		}
	}
	q := url.Values{"name": {a.Name}, "path": {a.Path}, "rev": {a.Rev}, "limit": {strconv.Itoa(limit)}}
	if a.Repo != "" {
		q.Set("lines", "1")
		ctx = redact.WithSource(ctx)
	}
	type hit = struct {
		Repo      string `json:"repo"`
		Commit    string `json:"commit"`
		Path      string `json:"path"`
		Kind      string `json:"kind,omitempty"`
		Symbol    string `json:"symbol"`
		Line      int    `json:"line,omitempty"`
		StartLine int    `json:"start_line,omitempty"`
		EndLine   int    `json:"end_line,omitempty"`
		Signature string `json:"signature,omitempty"`
		Text      string `json:"text,omitempty"`
		Link      string `json:"link"`
		Ref       string `json:"ref"`
	}
	type failure = struct {
		Repo   string `json:"repo"`
		Reason string `json:"reason"`
	}
	out := struct {
		Name        string    `json:"name"`
		Hits        []hit     `json:"hits"`
		Returned    int       `json:"returned"`
		Truncated   bool      `json:"truncated"`
		SourceError string    `json:"source_error,omitempty"`
		Failures    []failure `json:"failures,omitempty"`
		Note        string    `json:"note,omitempty"`
	}{Name: a.Name, Hits: []hit{}}
	kind := "定义"
	if endpoint == "references" {
		kind, out.Note = "引用", symbolNote
	}
	if a.Repo == "" {
		out.Note += "指定 repo 再查可得到签名和行文本。"
	}
	queried := 0
	for i, src := range repos.Items {
		if a.Repo == "" && src.GraphCommit == "" && user.Can("admin") {
			continue
		}
		base := fmt.Sprintf("/api/v1/knowledge/repos/%d/graph", src.ID)
		queryCtx, cancel := ctx, func() {}
		if deadline, ok := ctx.Deadline(); a.Repo == "" && ok {
			// Leave a share of the remaining time for replying, even if a source is slow.
			queryCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(repos.Items)-i+1))
		}
		q.Set("rev", a.Rev)
		var err error
		if a.Repo == "" && src.GraphCommit == "" {
			// The viewer's repository list does not contain graph_commit. Pin the version
			// resolved by coverage so the position query uses the same commit.
			var coverage struct {
				Commit string `json:"commit"`
			}
			err = t.get(queryCtx, user, base, url.Values{"rev": {a.Rev}}, &coverage)
			var route *routeError
			if errors.As(err, &route) && route.code == "knowledge.graph_not_built" && route.params["graph_commit"] == nil {
				cancel()
				continue
			}
			if coverage.Commit != "" {
				q.Set("rev", coverage.Commit)
			}
		}
		var resp struct {
			Commit      string `json:"commit"`
			Truncated   bool   `json:"truncated"`
			SourceError string `json:"source_error"`
			Definitions []struct {
				Path      string `json:"path"`
				Name      string `json:"name"`
				Kind      string `json:"kind"`
				Container string `json:"container"`
				StartLine int    `json:"start_line"`
				EndLine   int    `json:"end_line"`
				Signature string `json:"signature"`
			} `json:"definitions"`
			References []struct {
				Path  string `json:"path"`
				Lines []struct {
					Line   int    `json:"line"`
					Symbol string `json:"symbol"`
					Text   string `json:"text"`
				} `json:"lines"`
			} `json:"references"`
		}
		if err == nil {
			err = t.get(queryCtx, user, base+"/"+endpoint, q, &resp)
		}
		cancel()
		if err != nil {
			if a.Repo != "" || ctx.Err() != nil {
				return agent.ToolResult{}, err
			}
			out.Failures = append(out.Failures, failure{Repo: src.Name, Reason: clip(err.Error(), maxSnippetRunes)})
			continue
		}
		queried++
		out.Truncated = out.Truncated || resp.Truncated
		if out.SourceError == "" {
			out.SourceError = resp.SourceError
		}
		for _, d := range resp.Definitions {
			symbol := d.Name
			if d.Container != "" {
				symbol = d.Container + " › " + d.Name
			}
			out.Hits = append(out.Hits, hit{Repo: src.Name, Commit: resp.Commit, Path: d.Path, Kind: d.Kind, Symbol: symbol,
				StartLine: d.StartLine, EndLine: d.EndLine, Signature: clip(redact.Source(ctx, d.Signature), maxSnippetRunes),
				Link: codeLink(src.ID, resp.Commit, d.Path, d.StartLine, d.EndLine),
				Ref:  codeRef(src.Name, resp.Commit, d.Path, d.StartLine, d.EndLine)})
		}
		for _, f := range resp.References {
			for _, line := range f.Lines {
				out.Hits = append(out.Hits, hit{Repo: src.Name, Commit: resp.Commit, Path: f.Path, Symbol: line.Symbol,
					Line: line.Line, Text: clip(redact.Source(ctx, line.Text), maxSnippetRunes),
					Link: codeLink(src.ID, resp.Commit, f.Path, line.Line, line.Line),
					Ref:  codeRef(src.Name, resp.Commit, f.Path, line.Line, line.Line)})
			}
		}
		if len(out.Hits) > limit {
			out.Hits = out.Hits[:limit]
			out.Truncated = true
		}
	}
	failed := len(out.Failures)
	if queried == 0 && failed == 0 {
		out.Note += "没有可查询的代码图谱。"
		return result(out, "没有可查询的代码图谱")
	}
	if failed > 0 {
		out.Note += fmt.Sprintf("%d 个来源查询图谱失败。", failed)
		if queried == 0 {
			return result(out, fmt.Sprintf("%d 个来源查询图谱失败", failed))
		}
	}
	if out.SourceError != "" {
		out.Note += "部分源码行未能从 Git 服务读取，仍可查看图谱记录的位置。"
	}
	for len(out.Hits) > 0 {
		out.Returned = len(out.Hits)
		body, err := marshal(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if len(body) <= knowledgeResultBytes {
			break
		}
		out.Hits = out.Hits[:len(out.Hits)-1]
		out.Truncated = true
	}
	out.Returned = len(out.Hits)
	if out.Returned == 0 && !out.Truncated {
		if failed > 0 {
			return result(out, "部分图谱查询失败，已查询的图谱中没有匹配的"+kind)
		}
		return result(out, "图谱中没有匹配的"+kind)
	}
	return result(out, fmt.Sprintf("返回 %d 处%s", out.Returned, kind))
}
