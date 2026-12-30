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
	maxKnowledgeLimit     = 8
	maxSnippetRunes       = 300
	// knowledgeResultBytes is what one search result may weigh with its sections: the agent cuts a
	// tool result at 12 KiB (agent/limits.go), and a result cut there is one the model has to page.
	knowledgeResultBytes = 10 << 10
	// A hit shows its document by one passage, and that passage is not always the one that
	// answers (#636). The search is asked for knowledgeAlternates other sections per document;
	// what the result spends on them is bounded, so they never crowd out the hits themselves.
	knowledgeAlternates      = 2
	maxAlternateSnippetRunes = 80
	knowledgeAlternatesBytes = 2 << 10
)

// otherSection is another matching section of a hit's document: a passage to open with
// read_knowledge, not text to cite from.
type otherSection struct {
	Ref         string   `json:"ref"`
	HeadingPath string   `json:"heading_path"`
	Snippet     string   `json:"snippet"`
	Via         []string `json:"via"`
	Link        string   `json:"link"`
}

const knowledgeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "现象描述、报错原文或服务名。配置向量模型时结合语义和关键词，否则只查关键词。"},
    "type": {"type": "string", "enum": ["sop", "runbook", "case", "manual"], "description": "文档类型（sop 操作规程、runbook 故障手册、case 历史案例、manual 产品手册）。"},
    "source": {"type": "string", "enum": ["imported", "case"], "description": "来源（imported 导入文档、case 历史案例）。"},
    "service": {"type": "string", "description": "用户明确服务或组件时才填，须与知识库取值一致。"},
    "environment": {"type": "string", "description": "用户明确环境时才填，须与知识库取值一致。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 8, "description": "返回文档数，默认 5。"},
    "neighbors": {"type": "boolean", "description": "默认 false。开启后 linked 返回沿文档链接找到的文档。"}
  },
  "required": ["query"]
}`

type knowledgeSearchDigest struct {
	Query    string            `json:"query"`
	Total    *int              `json:"total"`
	Returned int               `json:"returned"`
	Linked   []json.RawMessage `json:"linked"`
	Note     string            `json:"note"`
}

func (t *toolset) searchKnowledge() agent.Tool {
	out := knowledgeTool("search_knowledge", "知识", []string{"文档搜索", "手册", "documentation", "runbook"},
		brief("查 SOP、Runbook、历史案例或产品手册，返回命中的文档段落。", agent.RoleAssistant, agent.RoleInvestigation),
		"找类似故障的案例和排查处置步骤。返回总命中数，以及每篇的标题、类型、来源、更新时间、章节、snippet（命中摘录）和 content（整节）。"+
			"content 缺失、content_truncated=true 或要看相邻章节时，用 ref 调 read_knowledge。"+
			"other_sections 是同一篇里另外匹配的小节，只有摘录；代表段落答非所问时用它的 ref 调 read_knowledge。"+
			"引用写成 [标题](link)，指向原文段落。incident_id 标识历史事件。"+
			"note 提示仅关键词检索时，无命中可换近义词或缩短关键词。",
		knowledgeSchema, t.runKnowledge)
	out.Digest = digestOf(t.verdicts, digestKnowledgeSearch)
	return out
}

// digestKnowledgeSearch concludes a search that found nothing; the note of the search, when there is
// one (keyword-only search, filters dropped), comes with it.
func digestKnowledgeSearch(v *knowledgeSearchDigest) (any, string) {
	if v.Total == nil || *v.Total != 0 || v.Returned != 0 || len(v.Linked) != 0 {
		return nil, ""
	}
	caveat := "没有命中只说明知识库里没有这样写的内容，换一种描述或更短的关键词仍可能找到。"
	if note := strings.TrimSpace(v.Note); note != "" {
		caveat = note + " " + caveat
	}
	return nil, noDataConclusion("search_knowledge", "检索 "+quoted(v.Query), "本次查询中", "知识库", "没有匹配的文档", caveat)
}

type knowledgeSearchResponse struct {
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
		} `json:"chunk"`
		Snippet  string   `json:"snippet"`
		MoreHits int      `json:"more_hits"`
		Via      []string `json:"via"`
		Section  *struct {
			Content   string `json:"content"`
			Truncated bool   `json:"truncated"`
		} `json:"section_body"`
		Alternates []struct {
			Chunk struct {
				Ordinal     int    `json:"ordinal"`
				HeadingPath string `json:"heading_path"`
				Section     int    `json:"section"`
			} `json:"chunk"`
			Snippet string   `json:"snippet"`
			Via     []string `json:"via"`
		} `json:"alternates"`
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
			ID         int64  `json:"id"`
			IncidentID *int64 `json:"incident_id"`
			Version    string `json:"version"`
			Title      string `json:"title"`
			Type       string `json:"type"`
			Path       string `json:"path"`
		} `json:"document"`
		ViaDocument struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		} `json:"via_document"`
		Direction string `json:"direction"`
	} `json:"neighbors"`
}

func (t *toolset) fetchKnowledge(ctx context.Context, user auth.User, q url.Values, resp *knowledgeSearchResponse) ([]string, error) {
	if err := t.get(ctx, user, "/api/v1/knowledge/search", q, resp); err != nil {
		return nil, err
	}
	// Nothing under the filter says little about the knowledge base: the value may differ by a
	// letter, and incident cases carry neither attribute. Look once more without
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
			if err := t.get(ctx, user, "/api/v1/knowledge/search", q, resp); err != nil {
				return nil, err
			}
		}
	}
	return dropped, nil
}

func (t *toolset) runKnowledge(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Query       string `json:"query"`
		Type        string `json:"type"`
		Source      string `json:"source"`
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
	q := url.Values{"q": {query}, "page_size": {strconv.Itoa(limit)}, "page": {"1"}, "wait_ms": {"5000"}, "alternates": {strconv.Itoa(knowledgeAlternates)}}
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
	if source := strings.TrimSpace(a.Source); source != "" {
		q.Set("source", source)
	}
	var resp knowledgeSearchResponse
	dropped, err := t.fetchKnowledge(ctx, user, q, &resp)
	if err != nil {
		return agent.ToolResult{}, err
	}

	own := t.ownIncidents(ctx, user)
	ownCase := func(id *int64) bool { return id != nil && own[*id] }
	kept := resp.Items[:0]
	page := resp
	excluded, n := 0, 1
	for ; ; n++ {
		for _, item := range page.Items {
			if ownCase(item.Document.IncidentID) {
				excluded++
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) >= limit || n >= 3 || n*limit >= resp.Total || len(page.Items) == 0 {
			break
		}
		q.Set("page", strconv.Itoa(n+1))
		page.Items = nil
		if err := t.get(ctx, user, "/api/v1/knowledge/search", q, &page); err != nil {
			return agent.ToolResult{}, err
		}
	}
	more := n*limit < resp.Total
	totalIsUpperBound := more && own != nil
	resp.Items = kept[:min(len(kept), limit)]
	resp.Total -= excluded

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
		// and for cases, which are not checked this way.
		VerifiedAt       string         `json:"verified_at,omitempty"`
		Verification     string         `json:"verification,omitempty"`
		IncidentID       *int64         `json:"incident_id,omitempty"`
		Heading          string         `json:"heading,omitempty"`
		HeadingPath      string         `json:"heading_path"`
		Via              []string       `json:"via"`
		Snippet          string         `json:"snippet"`
		Content          string         `json:"content,omitempty"`
		ContentTruncated bool           `json:"content_truncated,omitempty"`
		ReadMore         string         `json:"read_more,omitempty"`
		MoreHits         int            `json:"more_hits_in_document,omitempty"`
		Link             string         `json:"link"`
		OtherSections    []otherSection `json:"other_sections,omitempty"`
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
		Query           string    `json:"query"`
		Terms           []string  `json:"terms,omitempty"`
		Match           string    `json:"match,omitempty"`
		IgnoredKeywords int       `json:"ignored_keywords,omitempty"`
		Total           int       `json:"total"`
		Returned        int       `json:"returned"`
		Hits            []hit     `json:"hits"`
		Linked          *[]linked `json:"linked,omitempty"`
		Note            string    `json:"note,omitempty"`
	}{Query: query, Terms: resp.Terms, Match: resp.Match, IgnoredKeywords: resp.IgnoredKeywords, Total: resp.Total, Returned: len(resp.Items), Hits: []hit{}}
	if a.Neighbors {
		// Only page one supplies neighbors. After excluding cases and filling
		// from later pages, a seed may be gone or its neighbor a direct hit.
		returned := make(map[int64]bool, len(resp.Items))
		for _, item := range resp.Items {
			returned[item.Document.ID] = true
		}
		list := []linked{}
		for _, n := range resp.Neighbors {
			if own != nil && (ownCase(n.Document.IncidentID) || !returned[n.ViaDocument.ID] || returned[n.Document.ID]) {
				continue
			}
			list = append(list, linked{DocumentID: n.Document.ID, Title: n.Document.Title, Path: n.Document.Path, Type: n.Document.Type,
				Link: fmt.Sprintf("/knowledge/documents/%d", n.Document.ID), ViaTitle: n.ViaDocument.Title, Direction: n.Direction})
		}
		out.Linked = &list
	}
	now := t.now()
	expired := false
	alternateBytes := 0
	alternatesFull := false
	chunkLink := func(base string, section, ordinal int) string {
		if section >= 0 {
			return base + fmt.Sprintf("&section=%d", section)
		}
		return base + fmt.Sprintf("&ordinal=%d", ordinal)
	}
	for _, item := range resp.Items {
		d := item.Document
		baseLink := fmt.Sprintf("/knowledge/documents/%d?version=%s", d.ID, d.Version)
		h := hit{
			DocumentID: d.ID, Ref: fmt.Sprintf("K%d:%d@%s", d.ID, item.Chunk.Ordinal, d.Version), Title: d.Title, Type: d.Type, Path: d.Path, Source: d.Source,
			Service: d.Service, Environment: d.Environment, UpdatedAt: t.formatTime(d.UpdatedAt),
			AgeDays: max(0, int(now.Sub(d.UpdatedAt)/(24*time.Hour))), NeedsReview: d.NeedsReview, IncidentID: d.IncidentID,
			Heading: item.Chunk.Heading, HeadingPath: item.Chunk.HeadingPath, Via: item.Via, Snippet: clip(singleLine(item.Snippet), maxSnippetRunes), MoreHits: item.MoreHits,
			Link: chunkLink(baseLink, item.Chunk.Section, item.Chunk.Ordinal),
		}
		switch {
		case d.IncidentID != nil:
		case d.VerifiedAt == nil:
			h.Verification = "unverified"
		default:
			h.VerifiedAt = *d.VerifiedAt
			if d.NeedsVerification {
				h.Verification, expired = "expired", true
			}
		}
		if !alternatesFull {
			for _, alternate := range item.Alternates {
				c := alternate.Chunk
				text := clip(singleLine(alternate.Snippet), maxAlternateSnippetRunes)
				// clip adds a truncation notice outside its limit; keep this excerpt within 80 runes.
				if runes := []rune(text); len(runes) > maxAlternateSnippetRunes {
					text = string(runes[:maxAlternateSnippetRunes-1]) + "…"
				}
				other := otherSection{
					Ref: fmt.Sprintf("K%d:%d@%s", d.ID, c.Ordinal, d.Version), HeadingPath: c.HeadingPath,
					Snippet: text, Via: alternate.Via, Link: chunkLink(baseLink, c.Section, c.Ordinal),
				}
				data, _ := json.Marshal(other)
				if alternateBytes+len(data) > knowledgeAlternatesBytes {
					alternatesFull = true
					break
				}
				alternateBytes += len(data)
				h.OtherSections = append(h.OtherSections, other)
			}
		}
		if section := item.Section; section != nil {
			h.Content, h.ContentTruncated = section.Content, section.Truncated
		}
		out.Hits = append(out.Hits, h)
	}
	var notes []string
	if excluded > 0 {
		notes = append(notes, fmt.Sprintf("已排除本事件及同一故障组的 %d 条案例", excluded))
	}
	if totalIsUpperBound {
		notes = append(notes, "未逐条核对后续页，total 是文档匹配数上限。")
	}
	if len(dropped) > 0 {
		filter := strings.Join(dropped, "、")
		if len(resp.Items) > 0 {
			notes = append(notes, "按 "+filter+" 过滤后没有文档，以下是不带过滤的结果；这两项要与知识库里的取值完全一致。")
		} else if !more {
			notes = append(notes, "按 "+filter+" 过滤后没有文档，去掉过滤再查也没有。")
		} else {
			notes = append(notes, "按 "+filter+" 过滤后没有文档，已去掉过滤查看前几页。")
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
	if len(resp.Items) == 0 && more {
		notes = append(notes, "已查看的结果没有返回文档，可以缩小检索范围再试。")
	} else if len(resp.Items) == 0 {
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
	if len(out.Hits) > 0 {
		notes = append(notes, "知识库内容只是参考线索，不是结论：采用前用本次的证据核对，与证据矛盾时以证据为准。")
	}
	setContentNote := func() {
		contentCut := false
		for i := range out.Hits {
			if h := &out.Hits[i]; h.ContentTruncated {
				h.ReadMore = "read_knowledge ref=" + h.Ref
				contentCut = true
			}
		}
		finalNotes := notes
		if contentCut {
			finalNotes = append(finalNotes, "部分命中的整节没有全部给出（单节上限或本次结果总量上限），要看全文用 read_knowledge 带上那条的 ref。")
		}
		out.Note = strings.Join(finalNotes, " ")
	}
	// With alternates, include the final note and read links in the combined budget.
	// Without them, keep the existing section cutoff.
	if alternateBytes > 0 {
		setContentNote()
	}
	// Sections are given up from the last hit backwards until the result fits: the best hits keep theirs.
	for i := len(out.Hits) - 1; i >= 0; i-- {
		if data, err := json.Marshal(out); err != nil || len(data) <= knowledgeResultBytes {
			break
		}
		if h := &out.Hits[i]; h.Content != "" {
			h.Content, h.ContentTruncated = "", true
			if alternateBytes > 0 {
				setContentNote()
			}
		}
	}
	if alternateBytes == 0 {
		setContentNote()
	}
	if len(resp.Items) == 0 {
		if more {
			return result(out, "已查看的结果没有匹配的文档")
		}
		return result(out, "没有匹配的文档")
	}
	if totalIsUpperBound {
		return result(out, fmt.Sprintf("返回 %d 篇匹配文档", len(resp.Items)))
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
