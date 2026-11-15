package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

// The two code navigation tools read the knowledge base's symbol index through its GET routes,
// like search_knowledge. Both match by name only, and say so in every result.

const (
	defaultDefinitionLimit = 10
	defaultReferenceLimit  = 30
	symbolNote             = "按名字匹配，不做类型解析：同名的不同符号会一起出现，同名的局部变量、字段也可能算作引用。只覆盖按语法树切片的文件（Go、Python、JavaScript、TypeScript、Java），解析失败或其它语言的文件不在其中。"
)

const symbolSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "description": "符号名，按原样精确匹配（区分大小写），只写名字本身，不带包名、类名或括号，例如 handleRequest、Config、parse_args。"},
    "repo": {"type": "string", "description": "只在这个代码仓库来源里找（search_knowledge 结果里的 repo）。不填则找全部来源。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": %d, "description": "最多返回多少条，默认 %d，上限 %d。"}
  },
  "required": ["name"]
}`

// findDefinition: GET /api/v1/knowledge/symbols/definitions. Each hit: repo, path, kind, the
// symbol path (container › name), lines "L10-L48", the signature line, and link
// "/knowledge/documents/<id>?lines=<start>-<end>". The result carries total, returned, the note
// above, and when the name is declared in more than one place, a line saying so. An unknown repo
// name is the model's error: say which sources exist.
func (t *toolset) findDefinition() agent.Tool {
	return knowledgeTool("find_definition",
		brief("已知函数或类型名、要找它在哪里定义时用：返回定义所在的仓库、文件和声明行。"),
		"在知识库的代码仓库来源里按符号名找定义，返回来源、路径、所属符号、声明行和原文链接。"+
			"何时用：报错已经定位到某个函数后，找它的定义，查看它在哪个文件、属于哪个类型。"+
			"参数：name 必填，只写符号名，区分大小写；repo 可选，填仓库来源名，不填则查全部来源；limit 默认 10，上限 50。"+
			symbolNote+"没结果不代表代码里没有，可以再用 search_knowledge 按关键词找。"+
			"每条结果带 link，引用时写成 Markdown 链接 [路径与行号](link)，用户可以回到原文。",
		fmt.Sprintf(symbolSchema, 50, defaultDefinitionLimit, 50), t.runDefinition)
}

func (t *toolset) runDefinition(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	q, err := t.symbolQuery(ctx, user, raw, defaultDefinitionLimit)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var resp struct {
		Items []struct {
			Name       string `json:"name"`
			Kind       string `json:"kind"`
			Container  string `json:"container"`
			DocumentID int64  `json:"document_id"`
			Repo       string `json:"repo"`
			Path       string `json:"path"`
			Commit     string `json:"commit"`
			StartLine  int    `json:"start_line"`
			EndLine    int    `json:"end_line"`
			Signature  string `json:"signature"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := t.get(ctx, user, "/api/v1/knowledge/symbols/definitions", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	type hit struct {
		Repo      string `json:"repo"`
		Path      string `json:"path"`
		Commit    string `json:"commit"`
		Kind      string `json:"kind"`
		Symbol    string `json:"symbol"`
		Lines     string `json:"lines"`
		Signature string `json:"signature"`
		Link      string `json:"link"`
	}
	out := struct {
		Name     string        `json:"name"`
		Total    int           `json:"total"`
		Returned int           `json:"returned"`
		Hits     []hit         `json:"hits"`
		Note     string        `json:"note"`
		Partial  []partialRepo `json:"partial_repos,omitempty"`
	}{Name: q.Get("name"), Total: resp.Total, Returned: len(resp.Items), Hits: []hit{}, Note: symbolNote}
	for _, item := range resp.Items {
		h := hit{
			Repo: item.Repo, Path: item.Path, Commit: item.Commit[:min(12, len(item.Commit))], Kind: item.Kind,
			Symbol: item.Name, Lines: fmt.Sprintf("L%d", item.StartLine), Signature: clip(singleLine(item.Signature), maxSnippetRunes),
			Link: fmt.Sprintf("/knowledge/documents/%d?lines=%d-%d", item.DocumentID, item.StartLine, item.EndLine),
		}
		if item.Container != "" {
			h.Symbol = item.Container + " › " + item.Name
		}
		if item.EndLine != item.StartLine {
			h.Lines = fmt.Sprintf("L%d-L%d", item.StartLine, item.EndLine)
		}
		out.Hits = append(out.Hits, h)
	}
	var hint string
	out.Partial, hint = t.partialHint(ctx, user, reposOf(out.Hits, func(h hit) string { return h.Repo }))
	out.Note += hint
	if resp.Total > 1 {
		out.Note += fmt.Sprintf("这个名字有 %d 处定义，可能不是同一个符号，请按路径和所属类型分辨。", resp.Total)
	}
	if len(resp.Items) == 0 {
		out.Note += "没有找到定义：名字可能不同，仓库来源可能尚未同步，或文件没有成功按语法树切片。没结果不代表代码里没有，可以再用 search_knowledge 按关键词找。"
		return result(out, "没有匹配的定义")
	}
	return result(out, fmt.Sprintf("%d 处定义匹配，返回 %d 处", resp.Total, len(resp.Items)))
}

// findReferences: GET /api/v1/knowledge/symbols/references. Hits grouped by file in the order
// returned: repo, path, link to the file, and its lines (line, the enclosing symbol path, the
// line's text), each line linking "/knowledge/documents/<id>?lines=<line>". The result carries
// total lines, files, returned lines, and the note above.
func (t *toolset) findReferences() agent.Tool {
	return knowledgeTool("find_references",
		brief("已知函数或配置项名、要找谁调用或用到它时用：返回按文件分组的引用行。"),
		"在知识库的代码仓库来源里按符号名找引用，按文件分组返回引用行、所在符号和原文链接。"+
			"何时用：看谁调用了某个函数、哪些地方用到某个配置项，了解改动可能影响哪些代码。"+
			"参数：name 必填，只写符号名，区分大小写；repo 可选，填仓库来源名，不填则查全部来源；limit 默认 30，上限 200，按引用行计数。"+
			symbolNote+"没结果不代表代码里没有，可以再用 search_knowledge 按关键词找。"+
			"每个文件和每条引用带 link，引用时写成 Markdown 链接 [路径与行号](link)，用户可以回到原文。",
		fmt.Sprintf(symbolSchema, 200, defaultReferenceLimit, 200), t.runReferences)
}

func (t *toolset) runReferences(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	q, err := t.symbolQuery(ctx, user, raw, defaultReferenceLimit)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var resp struct {
		Items []struct {
			DocumentID int64  `json:"document_id"`
			Repo       string `json:"repo"`
			Path       string `json:"path"`
			Commit     string `json:"commit"`
			Line       int    `json:"line"`
			Text       string `json:"text"`
			In         string `json:"in"`
		} `json:"items"`
		Total int `json:"total"`
		Files int `json:"files"`
	}
	if err := t.get(ctx, user, "/api/v1/knowledge/symbols/references", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	type line struct {
		Line string `json:"line"`
		In   string `json:"in"`
		Text string `json:"text"`
		Link string `json:"link"`
	}
	type hit struct {
		Repo   string `json:"repo"`
		Path   string `json:"path"`
		Commit string `json:"commit"`
		Link   string `json:"link"`
		Lines  []line `json:"lines"`
	}
	out := struct {
		Name     string        `json:"name"`
		Total    int           `json:"total"`
		Files    int           `json:"files"`
		Returned int           `json:"returned"`
		Hits     []hit         `json:"hits"`
		Note     string        `json:"note"`
		Partial  []partialRepo `json:"partial_repos,omitempty"`
	}{Name: q.Get("name"), Total: resp.Total, Files: resp.Files, Returned: len(resp.Items), Hits: []hit{}, Note: symbolNote}
	byDocument := map[int64]int{}
	for _, item := range resp.Items {
		i, ok := byDocument[item.DocumentID]
		if !ok {
			i = len(out.Hits)
			byDocument[item.DocumentID] = i
			out.Hits = append(out.Hits, hit{
				Repo: item.Repo, Path: item.Path, Commit: item.Commit[:min(12, len(item.Commit))],
				Link: fmt.Sprintf("/knowledge/documents/%d", item.DocumentID), Lines: []line{},
			})
		}
		out.Hits[i].Lines = append(out.Hits[i].Lines, line{
			Line: fmt.Sprintf("L%d", item.Line), In: item.In, Text: clip(singleLine(item.Text), maxSnippetRunes),
			Link: fmt.Sprintf("/knowledge/documents/%d?lines=%d", item.DocumentID, item.Line),
		})
	}
	var hint string
	out.Partial, hint = t.partialHint(ctx, user, reposOf(out.Hits, func(h hit) string { return h.Repo }))
	out.Note += hint
	if len(resp.Items) == 0 {
		out.Note += "没有找到引用：名字可能不同，仓库来源可能尚未同步，或文件没有成功按语法树切片。没结果不代表代码里没有，可以再用 search_knowledge 按关键词找。"
		return result(out, "没有匹配的引用")
	}
	return result(out, fmt.Sprintf("%d 行引用，涉及 %d 个文件，返回 %d 行", resp.Total, resp.Files, len(resp.Items)))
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

func (t *toolset) symbolQuery(ctx context.Context, user auth.User, raw json.RawMessage, defaultLimit int) (url.Values, error) {
	var a struct {
		Name  string `json:"name"`
		Repo  string `json:"repo"`
		Limit *int   `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	repoID, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return nil, err
	}
	limit := defaultLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	q := url.Values{"name": {strings.TrimSpace(a.Name)}, "limit": {strconv.Itoa(limit)}}
	if repoID != 0 {
		q.Set("repo", strconv.FormatInt(repoID, 10))
	}
	return q, nil
}
