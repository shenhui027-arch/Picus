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
	maxKnowledgeLimit     = 8
	maxSnippetRunes       = 300
	// knowledgeResultBytes is what one search result may weigh with its sections: the agent cuts a
	// tool result at 12 KiB (agent/limits.go), and a result cut there is one the model has to page.
	knowledgeResultBytes = 10 << 10
)

const knowledgeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "可以用自然语言描述现象，也可以用报错原文、服务名；配置了向量模型时两种都会查，没有配置时只按关键词。"},
    "type": {"type": "string", "enum": ["sop", "runbook", "case", "manual", "code"], "description": "只在这类文档里找：sop 操作规程、runbook 故障手册、case 历史案例、manual 产品手册、code 代码仓库里的文件。不填则不限。"},
    "source": {"type": "string", "description": "只在指定来源里找：imported 为导入文档，case 为历史案例，也可以填写代码仓库的名字。不填则不限。"},
    "repo": {"type": "string", "description": "只在这个代码仓库来源里找，填来源名；与 source 填仓库名相同，和 find_definition、repo_versions、trace_versions 等工具的 repo 是同一个名字。"},
    "service": {"type": "string", "description": "只在属于这个服务或组件的文档里找。用户明确说了服务时才填，取值要与知识库里的一致。"},
    "environment": {"type": "string", "description": "只在属于这个环境的文档里找。用户明确说了环境时才填，取值要与知识库里的一致。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 8, "description": "最多返回多少篇文档，默认 5，上限 8。"},
    "neighbors": {"type": "boolean", "description": "需要顺着文档之间的链接找相关文档时才开。默认不开。"}
  },
  "required": ["query"]
}`

func (t *toolset) searchKnowledge() agent.Tool {
	return knowledgeTool("search_knowledge",
		brief("要找 SOP、Runbook、历史案例、手册或报错所在代码时用：返回命中的文档段落和代码片段。", agent.RoleAssistant, agent.RoleInvestigation),
		"在知识库（SOP、Runbook、历史案例、产品手册、代码仓库）里查找相关内容。可以用自然语言描述现象，也可以用报错原文、服务名；配置了向量模型时两种都会查，没有配置时只按关键词。每篇匹配的文档返回标题、类型、来源路径、更新时间、章节标题、最相关的一段摘录和所在整节，并给出总命中数。"+
			"何时用：调查时找有没有处理过类似问题的案例、对应的排查或处置步骤；报错原文在代码里的位置。代码命中带所在的函数或类型（heading），要看某个函数、类型的定义或调用处时，改用 find_definition、find_references。"+
			"参数：query 必填；type、source、repo（代码仓库来源名，与其它代码工具相同）、service、environment 可选；limit 默认 5，上限 8；neighbors 默认不开，开了会另给 linked。"+
			"文档类命中直接返回所在的整节（content），snippet 是其中匹配上的那一段；整节被截断或没有给出时（content_truncated），用 read_knowledge 带上它的 ref 读全，想看相邻的节也用它。代码命中不变。"+
			"只按关键词检索时（note 会写明），没有命中只说明文档里没有这些词，可以换近义词或更短的词再试。每条命中带 ref 和 link，引用时写成 Markdown 链接 [标题](link)，用户点了能回到原文的那一段。历史案例带 incident_id，可据此指出是哪次事件。",
		knowledgeSchema, t.runKnowledge)
}

func (t *toolset) runKnowledge(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Query       string `json:"query"`
		Type        string `json:"type"`
		Source      string `json:"source"`
		Repo        string `json:"repo"`
		Service     string `json:"service"`
		Environment string `json:"environment"`
		Limit       *int   `json:"limit"`
		Neighbors   bool   `json:"neighbors"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	query := strings.TrimSpace(a.Query)
	limit := defaultKnowledgeLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 1 || limit > maxKnowledgeLimit {
		return agent.ToolResult{}, userError("limit 必须在 1 到 %d 之间", maxKnowledgeLimit)
	}
	q := url.Values{"q": {query}, "page_size": {strconv.Itoa(limit)}, "page": {"1"}, "wait_ms": {"5000"}}
	if a.Type != "" {
		q.Set("type", a.Type)
	}
	if a.Neighbors {
		q.Set("neighbors", "true")
	}
	if service := strings.TrimSpace(a.Service); service != "" {
		q.Set("service", service)
	}
	if environment := strings.TrimSpace(a.Environment); environment != "" {
		q.Set("environment", environment)
	}
	source, repo := strings.TrimSpace(a.Source), strings.TrimSpace(a.Repo)
	if repo != "" {
		if source != "" && source != repo {
			return agent.ToolResult{}, userError("source 和 repo 指向不同的来源，只填一个（代码仓库用 repo）")
		}
		source = repo
	}
	if source != "" {
		if source != "imported" && source != "case" {
			var repos struct {
				Items []struct {
					ID   int64  `json:"id"`
					Name string `json:"name"`
				} `json:"items"`
			}
			if err := t.get(ctx, user, "/api/v1/knowledge/repos", nil, &repos); err != nil {
				return agent.ToolResult{}, err
			}
			var repoID int64
			for _, repo := range repos.Items {
				if repo.Name == source {
					repoID = repo.ID
					break
				}
			}
			if repoID == 0 {
				return agent.ToolResult{}, userError("没有名为 %q 的代码仓库", source)
			}
			source = "repo:" + strconv.FormatInt(repoID, 10)
		}
		q.Set("source", source)
	}
	var resp struct {
		Items []struct {
			Document struct {
				ID                int64     `json:"id"`
				Version           string    `json:"version"`
				Title             string    `json:"title"`
				Type              string    `json:"type"`
				Source            string    `json:"source"`
				Path              string    `json:"path"`
				UpdatedAt         time.Time `json:"updated_at"`
				NeedsReview       bool      `json:"needs_review"`
				IncidentID        *int64    `json:"incident_id"`
				RepoID            *int64    `json:"repo_id"`
				RepoPath          string    `json:"repo_path"`
				RepoCommit        string    `json:"repo_commit"`
				Service           string    `json:"service"`
				Environment       string    `json:"environment"`
				VerifiedAt        *string   `json:"verified_at"`
				NeedsVerification bool      `json:"needs_verification"`
			} `json:"document"`
			Chunk struct {
				Ordinal     int    `json:"ordinal"`
				Heading     string `json:"heading"`
				HeadingPath string `json:"heading_path"`
				Section     int    `json:"section"`
				StartLine   *int   `json:"start_line"`
				EndLine     *int   `json:"end_line"`
			} `json:"chunk"`
			Snippet  string   `json:"snippet"`
			MoreHits int      `json:"more_hits"`
			Via      []string `json:"via"`
			Section  *struct {
				Content   string `json:"content"`
				Truncated bool   `json:"truncated"`
			} `json:"section_body"`
		} `json:"items"`
		Total           int      `json:"total"`
		Match           string   `json:"match"`
		Terms           []string `json:"terms"`
		IgnoredKeywords int      `json:"ignored_keywords"`
		Semantic        struct {
			Used         bool     `json:"used"`
			Unreliable   bool     `json:"unreliable"`
			Coverage     *float64 `json:"coverage"`
			Reason       string   `json:"reason"`
			Reranked     bool     `json:"reranked"`
			RerankReason string   `json:"rerank_reason"`
		} `json:"semantic"`
		Neighbors []struct {
			Document struct {
				ID      int64  `json:"id"`
				Version string `json:"version"`
				Title   string `json:"title"`
				Type    string `json:"type"`
				Path    string `json:"path"`
			} `json:"document"`
			ViaDocument struct {
				Title string `json:"title"`
			} `json:"via_document"`
			Direction string `json:"direction"`
		} `json:"neighbors"`
	}
	if err := t.get(ctx, user, "/api/v1/knowledge/search", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	// Nothing under the filter says little about the knowledge base: the value may differ by a
	// letter, and code files and incident cases carry neither attribute. Look once more without
	// it and say so, rather than report that nothing is known.
	var dropped []string
	if len(resp.Items) == 0 {
		for _, name := range []string{"service", "environment"} {
			if value := q.Get(name); value != "" {
				dropped = append(dropped, name+"="+value)
				q.Del(name)
			}
		}
		if len(dropped) > 0 {
			resp.Items, resp.Total, resp.Neighbors = nil, 0, nil
			if err := t.get(ctx, user, "/api/v1/knowledge/search", q, &resp); err != nil {
				return agent.ToolResult{}, err
			}
		}
	}

	excluded := 0
	if own := t.ownIncidents(ctx, user); own != nil {
		kept := resp.Items[:0]
		page := resp
		for n := 1; ; n++ {
			for _, item := range page.Items {
				if id := item.Document.IncidentID; id != nil && own[*id] {
					excluded++
					continue
				}
				kept = append(kept, item)
			}
			if len(kept) >= limit || n >= 3 || n*limit >= resp.Total {
				break
			}
			q.Set("page", strconv.Itoa(n+1))
			page.Items = nil
			if err := t.get(ctx, user, "/api/v1/knowledge/search", q, &page); err != nil {
				return agent.ToolResult{}, err
			}
		}
		resp.Items = kept[:min(len(kept), limit)]
		resp.Total -= excluded
	}

	type hit struct {
		DocumentID  int64  `json:"document_id"`
		Ref         string `json:"ref"`
		Title       string `json:"title"`
		Type        string `json:"type"`
		Path        string `json:"path,omitempty"`
		Source      string `json:"source,omitempty"`
		Service     string `json:"service,omitempty"`
		Environment string `json:"environment,omitempty"`
		UpdatedAt   string `json:"updated_at"`
		AgeDays     int    `json:"age_days"`
		NeedsReview bool   `json:"needs_review,omitempty"`
		// When someone last checked the document against reality, which a recent edit does not
		// say: "unverified" (never), "expired" (too long ago), absent when the check is current
		// and for repository files and cases, which are not checked this way.
		VerifiedAt       string   `json:"verified_at,omitempty"`
		Verification     string   `json:"verification,omitempty"`
		IncidentID       *int64   `json:"incident_id,omitempty"`
		Heading          string   `json:"heading,omitempty"`
		HeadingPath      string   `json:"heading_path"`
		Via              []string `json:"via"`
		Snippet          string   `json:"snippet"`
		Content          string   `json:"content,omitempty"`
		ContentTruncated bool     `json:"content_truncated,omitempty"`
		ReadMore         string   `json:"read_more,omitempty"`
		MoreHits         int      `json:"more_hits_in_document,omitempty"`
		Repo             string   `json:"repo,omitempty"`
		Commit           string   `json:"commit,omitempty"`
		Lines            string   `json:"lines,omitempty"`
		Link             string   `json:"link"`
	}
	// linked carries no snippet: a neighbour is a document to consider, not a passage that matched.
	type linked struct {
		DocumentID int64  `json:"document_id"`
		Title      string `json:"title"`
		Path       string `json:"path"`
		Type       string `json:"type"`
		Link       string `json:"link"`
		ViaTitle   string `json:"via_title"`
		Direction  string `json:"direction"`
	}
	out := struct {
		Query           string        `json:"query"`
		Terms           []string      `json:"terms,omitempty"`
		Match           string        `json:"match,omitempty"`
		IgnoredKeywords int           `json:"ignored_keywords,omitempty"`
		Total           int           `json:"total"`
		Returned        int           `json:"returned"`
		Hits            []hit         `json:"hits"`
		Linked          *[]linked     `json:"linked,omitempty"`
		Note            string        `json:"note,omitempty"`
		PartialRepos    []partialRepo `json:"partial_repos,omitempty"`
	}{Query: query, Terms: resp.Terms, Match: resp.Match, IgnoredKeywords: resp.IgnoredKeywords, Total: resp.Total, Returned: len(resp.Items), Hits: []hit{}}
	if a.Neighbors {
		list := []linked{}
		for _, n := range resp.Neighbors {
			list = append(list, linked{DocumentID: n.Document.ID, Title: n.Document.Title, Path: n.Document.Path, Type: n.Document.Type,
				Link: fmt.Sprintf("/knowledge/documents/%d", n.Document.ID), ViaTitle: n.ViaDocument.Title, Direction: n.Direction})
		}
		out.Linked = &list
	}
	now := t.now()
	expired := false
	for _, item := range resp.Items {
		d := item.Document
		h := hit{
			DocumentID: d.ID, Ref: fmt.Sprintf("K%d:%d@%s", d.ID, item.Chunk.Ordinal, d.Version), Title: d.Title, Type: d.Type, Path: d.Path, Source: d.Source,
			Service: d.Service, Environment: d.Environment, UpdatedAt: t.formatTime(d.UpdatedAt),
			AgeDays: max(0, int(now.Sub(d.UpdatedAt)/(24*time.Hour))), NeedsReview: d.NeedsReview, IncidentID: d.IncidentID,
			Heading: item.Chunk.Heading, HeadingPath: item.Chunk.HeadingPath, Via: item.Via, Snippet: clip(singleLine(item.Snippet), maxSnippetRunes), MoreHits: item.MoreHits,
			Link: fmt.Sprintf("/knowledge/documents/%d?version=%s", d.ID, d.Version),
		}
		switch {
		case d.RepoID != nil || d.IncidentID != nil:
		case d.VerifiedAt == nil:
			h.Verification = "unverified"
		default:
			h.VerifiedAt = *d.VerifiedAt
			if d.NeedsVerification {
				h.Verification, expired = "expired", true
			}
		}
		if d.RepoID != nil {
			h.Path, h.Repo, h.Commit = d.RepoPath, d.Source, d.RepoCommit[:min(12, len(d.RepoCommit))]
			if c := item.Chunk; c.StartLine != nil && c.EndLine != nil {
				h.Lines = fmt.Sprintf("L%d-L%d", *c.StartLine, *c.EndLine)
				h.Link += fmt.Sprintf("&lines=%d-%d", *c.StartLine, *c.EndLine)
			}
		} else if item.Chunk.Section >= 0 {
			h.Link += fmt.Sprintf("&section=%d", item.Chunk.Section)
		} else {
			h.Link += fmt.Sprintf("&ordinal=%d", item.Chunk.Ordinal)
		}
		if section := item.Section; d.RepoID == nil && section != nil {
			h.Content, h.ContentTruncated = section.Content, section.Truncated
		}
		out.Hits = append(out.Hits, h)
	}
	// Sections are given up from the last hit backwards until the result fits: the best hits keep theirs.
	for i := len(out.Hits) - 1; i >= 0; i-- {
		if data, err := json.Marshal(out); err != nil || len(data) <= knowledgeResultBytes {
			break
		}
		if h := &out.Hits[i]; h.Content != "" {
			h.Content, h.ContentTruncated = "", true
		}
	}
	contentCut := false
	for i := range out.Hits {
		if h := &out.Hits[i]; h.ContentTruncated {
			h.ReadMore = "read_knowledge ref=" + h.Ref
			contentCut = true
		}
	}
	var notes []string
	if excluded > 0 {
		notes = append(notes, fmt.Sprintf("已排除本事件及同一故障组的 %d 条案例", excluded))
	}
	if len(dropped) > 0 {
		filter := strings.Join(dropped, "、")
		if len(resp.Items) > 0 {
			notes = append(notes, "按 "+filter+" 过滤后没有文档，以下是不带过滤的结果；这两项要与知识库里的取值完全一致。")
		} else {
			notes = append(notes, "按 "+filter+" 过滤后没有文档，去掉过滤再查也没有。")
		}
	}
	if expired {
		notes = append(notes, "verification 为 expired 的文档上次核实已超过期限，内容可能与现状不符；更新时间近不等于核实过。")
	}
	if !resp.Semantic.Used {
		notes = append(notes, "本次只做了关键词检索，因为"+knowledgeSemanticReason(resp.Semantic.Reason)+"。")
	} else if coverage := resp.Semantic.Coverage; coverage != nil && *coverage < 1 {
		notes = append(notes, fmt.Sprintf("向量只覆盖了 %d%% 的片段，其余只按关键词查。", int(*coverage*100)))
	}
	if resp.Semantic.Unreliable {
		notes = append(notes, "向量服务的输出与建索引时不一致，向量一路的结果可能不可靠，以关键词命中为准。")
	}
	if !resp.Semantic.Reranked && resp.Semantic.RerankReason != "" && resp.Semantic.RerankReason != "not_configured" {
		notes = append(notes, "本次没有重排，因为"+knowledgeRerankReason(resp.Semantic.RerankReason)+"。")
	}
	if len(resp.Items) == 0 {
		notes = append(notes, "知识库里没有匹配的文档，可以换一种描述或用更短的关键词再试。")
	} else {
		switch resp.Match {
		case "any":
			notes = append(notes, "没有文档同时包含全部关键词，下面是包含部分关键词的文档。")
		case "fuzzy":
			notes = append(notes, "较长的中文词没有原样出现，下面是包含其中大部分字词的近似匹配，相关性要自己判断。")
		}
	}
	if out.Linked != nil && len(*out.Linked) > 0 {
		notes = append(notes, "linked 是命中文档链接到的或链接到它们的文档，没有按相关性排序。")
	}
	// A search with no hits, or with code hits, may have missed what a cut-short source left out.
	if names := reposOf(out.Hits, func(h hit) string { return h.Repo }); len(out.Hits) == 0 || len(names) > 0 {
		var hint string
		if out.PartialRepos, hint = t.partialHint(ctx, user, names); hint != "" {
			notes = append(notes, hint)
		}
	}
	if slices.ContainsFunc(out.Hits, func(h hit) bool { return h.Repo == "" }) {
		notes = append(notes, "知识库内容只是参考线索，不是结论：采用前用本次的证据核对，与证据矛盾时以证据为准。")
	}
	if contentCut {
		notes = append(notes, "部分命中的整节没有全部给出（单节上限或本次结果总量上限），要看全文用 read_knowledge 带上那条的 ref。")
	}
	out.Note = strings.Join(notes, " ")
	if len(resp.Items) == 0 {
		return result(out, "没有匹配的文档")
	}
	return result(out, fmt.Sprintf("%d 篇文档匹配，返回 %d 篇", resp.Total, len(resp.Items)))
}

// ownIncidents are the incident being investigated and the other incidents of the same fault.
// An unreadable detail leaves just the incident itself to exclude.
func (t *toolset) ownIncidents(ctx context.Context, user auth.User) map[int64]bool {
	id, ok := IncidentOf(ctx)
	if !ok {
		return nil
	}
	own := map[int64]bool{id: true}
	var detail struct {
		Group struct {
			Members []struct {
				ID int64 `json:"id"`
			} `json:"members"`
		} `json:"group"`
	}
	if err := t.get(ctx, user, "/api/v1/incidents/"+strconv.FormatInt(id, 10), nil, &detail); err != nil {
		return own
	}
	for _, member := range detail.Group.Members {
		own[member.ID] = true
	}
	return own
}

func knowledgeSemanticReason(reason string) string {
	switch reason {
	case "not_configured":
		return "未配置向量模型"
	case "extension_missing":
		return "数据库未安装向量扩展"
	case "extension_create_failed":
		return "数据库向量扩展创建失败"
	case "not_confirmed":
		return "向量模型主机尚未确认"
	case "key_lost":
		return "向量模型的密钥不可用"
	case "model_unreachable":
		return "向量模型暂时无法访问"
	case "model_changed":
		return "向量模型配置已变更，索引尚未就绪"
	case "fingerprint_mismatch":
		return "向量服务的输出与建索引时不一致"
	case "timeout":
		return "计算查询向量超时"
	case "query_failed":
		return "向量查询失败"
	case "disabled_by_request":
		return "本次请求关闭了向量检索"
	default:
		return "向量检索暂不可用"
	}
}

func knowledgeRerankReason(reason string) string {
	switch reason {
	case "timeout":
		return "重排超时"
	case "failed":
		return "重排服务调用失败"
	case "not_confirmed":
		return "重排模型主机尚未确认"
	case "key_lost":
		return "重排模型的密钥不可用"
	default:
		return "重排暂不可用"
	}
}
