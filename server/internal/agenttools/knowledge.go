package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	defaultKnowledgeLimit = 5
	maxKnowledgeLimit     = 10
	maxSnippetRunes       = 400
)

var knowledgeTypes = []string{"sop", "runbook", "case", "manual"}

const knowledgeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "关键词，用空格分隔多个词（文档需包含全部词，没有这样的文档时退而求其次）。是关键词检索，不是语义检索，请用文档里可能出现的原词，例如服务名、报错关键字。"},
    "type": {"type": "string", "enum": ["sop", "runbook", "case", "manual"], "description": "只在这类文档里找：sop 操作规程、runbook 故障手册、case 历史案例、manual 产品手册。不填则不限。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 10, "description": "最多返回多少篇文档，默认 5，上限 10。"}
  },
  "required": ["query"]
}`

func (t *toolset) searchKnowledge() agent.Tool {
	return tool("search_knowledge",
		"在知识库（SOP、Runbook、历史案例、产品手册）里按关键词检索。每篇匹配的文档返回标题、类型、来源路径、更新时间、命中的章节标题和最相关的一段摘录，并给出总命中数。"+
			"何时用：调查时找有没有处理过类似问题的案例、对应的排查或处置步骤。"+
			"参数：query 必填（关键词，空格分隔）；type 可选；limit 默认 5，上限 10。"+
			"这是关键词匹配：没有命中只说明文档里没有这些词，不代表知识库里没有相关内容，可以换近义词或更短的词再试。引用时请写明文档标题。",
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
	if query == "" {
		return agent.ToolResult{}, userError("query 不能为空，请给出关键词")
	}
	if a.Type != "" && !slices.Contains(knowledgeTypes, a.Type) {
		return agent.ToolResult{}, userError("type 只能是 sop、runbook、case、manual 之一")
	}
	limit := defaultKnowledgeLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 1 || limit > maxKnowledgeLimit {
		return agent.ToolResult{}, userError("limit 需要在 1 到 %d 之间", maxKnowledgeLimit)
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
			} `json:"document"`
			Chunk struct {
				Heading string `json:"heading"`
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
		Heading     string `json:"heading,omitempty"`
		Snippet     string `json:"snippet"`
		MoreHits    int    `json:"more_hits_in_document,omitempty"`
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
		out.Hits = append(out.Hits, hit{
			DocumentID: d.ID, Title: d.Title, Type: d.Type, Path: d.Path, Source: d.Source, UpdatedAt: t.formatTime(d.UpdatedAt),
			NeedsReview: d.NeedsReview, Heading: item.Chunk.Heading, Snippet: clip(singleLine(item.Snippet), maxSnippetRunes), MoreHits: item.MoreHits,
		})
	}
	if len(resp.Items) == 0 {
		out.Note = "知识库里没有包含这些关键词的文档。这是关键词匹配，可以换近义词或更短的词再试。"
		return result(out, "没有匹配的文档")
	}
	if resp.Match == "any" {
		out.Note = "没有文档同时包含全部关键词，下面是包含部分关键词的文档。"
	}
	return result(out, fmt.Sprintf("%d 篇文档匹配，返回 %d 篇", resp.Total, len(resp.Items)))
}
