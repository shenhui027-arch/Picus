package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	defaultKnowledgeLimit = 5
	maxSnippetRunes       = 400
)

const knowledgeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "关键词，用空格分隔多个词（文档需包含全部词，没有这样的文档时退而求其次）。是关键词检索，不是语义检索，请用文档里可能出现的原词，例如服务名、报错关键字。"},
    "type": {"type": "string", "enum": ["sop", "runbook", "case", "manual", "code"], "description": "只在这类文档里找：sop 操作规程、runbook 故障手册、case 历史案例、manual 产品手册、code 代码仓库里的文件。不填则不限。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 10, "description": "最多返回多少篇文档，默认 5，上限 10。"}
  },
  "required": ["query"]
}`

func (t *toolset) searchKnowledge() agent.Tool {
	return tool("search_knowledge",
		"在知识库（SOP、Runbook、历史案例、产品手册、代码仓库）里按关键词检索。每篇匹配的文档返回标题、类型、来源路径、更新时间、命中的章节标题和最相关的一段摘录，并给出总命中数。"+
			"何时用：调查时找有没有处理过类似问题的案例、对应的排查或处置步骤；报错原文在代码里的位置。代码命中带所在的函数或类型（heading），要看某个函数、类型的定义或调用处时，改用 find_definition、find_references。"+
			"参数：query 必填（关键词，空格分隔）；type 可选；limit 默认 5，上限 10。"+
			"这是关键词匹配：没有命中只说明文档里没有这些词，不代表知识库里没有相关内容，可以换近义词或更短的词再试。每条命中带 link，引用时写成 Markdown 链接 [标题](link)，用户点了能回到原文的那一段。历史案例带 incident_id，可据此指出是哪次事件。",
		knowledgeSchema, t.runKnowledge)
}

func (t *toolset) runKnowledge(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Query string `json:"query"`
		Type  string `json:"type"`
		Limit *int   `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	query := strings.TrimSpace(a.Query)
	limit := defaultKnowledgeLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	q := url.Values{"q": {query}, "page_size": {strconv.Itoa(limit)}, "page": {"1"}}
	if a.Type != "" {
		q.Set("type", a.Type)
	}
	var resp struct {
		Items []struct {
			Document struct {
				ID          int64     `json:"id"`
				Title       string    `json:"title"`
				Type        string    `json:"type"`
				Source      string    `json:"source"`
				Path        string    `json:"path"`
				UpdatedAt   time.Time `json:"updated_at"`
				NeedsReview bool      `json:"needs_review"`
				IncidentID  *int64    `json:"incident_id"`
				RepoID      *int64    `json:"repo_id"`
				RepoPath    string    `json:"repo_path"`
				RepoCommit  string    `json:"repo_commit"`
			} `json:"document"`
			Chunk struct {
				Heading   string `json:"heading"`
				Section   int    `json:"section"`
				StartLine *int   `json:"start_line"`
				EndLine   *int   `json:"end_line"`
			} `json:"chunk"`
			Snippet  string `json:"snippet"`
			MoreHits int    `json:"more_hits"`
		} `json:"items"`
		Total           int      `json:"total"`
		Match           string   `json:"match"`
		Terms           []string `json:"terms"`
		IgnoredKeywords int      `json:"ignored_keywords"`
	}
	if err := t.get(ctx, user, "/api/v1/knowledge/search", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	type hit struct {
		DocumentID  int64  `json:"document_id"`
		Title       string `json:"title"`
		Type        string `json:"type"`
		Path        string `json:"path,omitempty"`
		Source      string `json:"source,omitempty"`
		UpdatedAt   string `json:"updated_at"`
		NeedsReview bool   `json:"needs_review,omitempty"`
		IncidentID  *int64 `json:"incident_id,omitempty"`
		Heading     string `json:"heading,omitempty"`
		Snippet     string `json:"snippet"`
		MoreHits    int    `json:"more_hits_in_document,omitempty"`
		Repo        string `json:"repo,omitempty"`
		Commit      string `json:"commit,omitempty"`
		Lines       string `json:"lines,omitempty"`
		Link        string `json:"link"`
	}
	out := struct {
		Query           string   `json:"query"`
		Terms           []string `json:"terms,omitempty"`
		Match           string   `json:"match,omitempty"`
		IgnoredKeywords int      `json:"ignored_keywords,omitempty"`
		Total           int      `json:"total"`
		Returned        int      `json:"returned"`
		Hits            []hit    `json:"hits"`
		Note            string   `json:"note,omitempty"`
	}{Query: query, Terms: resp.Terms, Match: resp.Match, IgnoredKeywords: resp.IgnoredKeywords, Total: resp.Total, Returned: len(resp.Items), Hits: []hit{}}
	for _, item := range resp.Items {
		d := item.Document
		h := hit{
			DocumentID: d.ID, Title: d.Title, Type: d.Type, Path: d.Path, Source: d.Source, UpdatedAt: t.formatTime(d.UpdatedAt),
			NeedsReview: d.NeedsReview, IncidentID: d.IncidentID, Heading: item.Chunk.Heading, Snippet: clip(singleLine(item.Snippet), maxSnippetRunes), MoreHits: item.MoreHits,
			Link: fmt.Sprintf("/knowledge/documents/%d", d.ID),
		}
		if d.RepoID != nil {
			h.Path, h.Repo, h.Commit = d.RepoPath, d.Source, d.RepoCommit[:min(12, len(d.RepoCommit))]
			if c := item.Chunk; c.StartLine != nil && c.EndLine != nil {
				h.Lines = fmt.Sprintf("L%d-L%d", *c.StartLine, *c.EndLine)
				h.Link += fmt.Sprintf("?lines=%d-%d", *c.StartLine, *c.EndLine)
			}
		} else if item.Chunk.Section >= 0 {
			h.Link += fmt.Sprintf("?section=%d", item.Chunk.Section)
		}
		out.Hits = append(out.Hits, h)
	}
	if len(resp.Items) == 0 {
		out.Note = "知识库里没有包含这些关键词的文档。这是关键词匹配，可以换近义词或更短的词再试。"
		return result(out, "没有匹配的文档")
	}
	switch resp.Match {
	case "any":
		out.Note = "没有文档同时包含全部关键词，下面是包含部分关键词的文档。"
	case "fuzzy":
		out.Note = "较长的中文词没有原样出现，下面是包含其中大部分字词的近似匹配，相关性要自己判断。"
	}
	return result(out, fmt.Sprintf("%d 篇文档匹配，返回 %d 篇", resp.Total, len(resp.Items)))
}
