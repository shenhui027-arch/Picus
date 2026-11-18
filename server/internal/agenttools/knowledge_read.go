package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	// maxReadBytes is the text one call returns: with the fields around it the result stays under
	// the 12 KiB the agent passes on, so a section read is not cut a second time.
	maxReadBytes       = 9 << 10
	knowledgeStaleDays = 180
)

var knowledgeRefPattern = regexp.MustCompile(`^K(\d+):(\d+)@([0-9a-f]{12}\.\d+(?:\.\d+)?)$`)

// oldKnowledgeRef is a ref from before refs carried the content version: from an old conversation,
// or written from memory.
var oldKnowledgeRef = regexp.MustCompile(`^K\d+:\d+$`)

const knowledgeReadSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "ref": {"type": "string", "description": "search_knowledge 命中里的 ref，如 K12:3@1a2b3c4d5e6f.3。"},
    "from": {"type": "integer", "minimum": 0, "description": "接着读被截断的一节，填上一次结果里的 next_from。"},
    "offset": {"type": "integer", "minimum": 0, "description": "片段内的字节位置，填上一次结果里的 next_offset，默认 0。"}
  },
  "required": ["ref"]
}`

func (t *toolset) readKnowledge() agent.Tool {
	return knowledgeTool("read_knowledge",
		brief("search_knowledge 的命中被截断或要接着往下读时用：按 ref 返回整节或后续内容。", agent.RoleAssistant, agent.RoleInvestigation),
		"读出 search_knowledge 截断或没有给出的整节，也用于接着阅读（代码文件则是那个片段）；带命中的 ref 从这一节的开头读，一次最多约 9 KB（中文约 3000 字），超出会截断并给出 next_from、next_offset，带 from、offset 接着读；知识库内容只是参考，采用前要用本次证据核对。",
		knowledgeReadSchema, t.runReadKnowledge)
}

func (t *toolset) runReadKnowledge(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Ref    string `json:"ref"`
		From   *int   `json:"from"`
		Offset int    `json:"offset"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	match := knowledgeRefPattern.FindStringSubmatch(a.Ref)
	if match == nil {
		if oldKnowledgeRef.MatchString(a.Ref) {
			return agent.ToolResult{}, userError("这是旧格式的 ref（没有内容版本），不能再用：请重新 search_knowledge，用新结果里的 ref")
		}
		return agent.ToolResult{}, userError("ref 应为 search_knowledge 命中里的 ref，如 K12:3@1a2b3c4d5e6f.3；请重新 search_knowledge")
	}
	id, idErr := strconv.ParseInt(match[1], 10, 64)
	ordinal, ordinalErr := strconv.Atoi(match[2])
	if idErr != nil || ordinalErr != nil {
		return agent.ToolResult{}, userError("ref 应为 search_knowledge 命中里的 ref，如 K12:3@1a2b3c4d5e6f.3")
	}
	if a.From != nil && *a.From < 0 || a.Offset < 0 {
		return agent.ToolResult{}, userError("from 和 offset 应为上一次结果里的 next_from 和 next_offset")
	}
	q := url.Values{"ordinal": {strconv.Itoa(ordinal)}, "version": {match[3]}, "max_bytes": {strconv.Itoa(maxReadBytes)}, "offset": {strconv.Itoa(a.Offset)}}
	if a.From != nil {
		q.Set("from", strconv.Itoa(*a.From))
	}
	var page struct {
		Document struct {
			ID                int64     `json:"id"`
			Title             string    `json:"title"`
			Type              string    `json:"type"`
			Source            string    `json:"source"`
			Path              string    `json:"path"`
			UpdatedAt         time.Time `json:"updated_at"`
			NeedsReview       bool      `json:"needs_review"`
			VerifiedAt        string    `json:"verified_at"`
			NeedsVerification bool      `json:"needs_verification"`
			IncidentID        *int64    `json:"incident_id"`
			RepoID            *int64    `json:"repo_id"`
			RepoPath          string    `json:"repo_path"`
			RepoCommit        string    `json:"repo_commit"`
		} `json:"document"`
		Heading      string `json:"heading"`
		StartLine    *int   `json:"start_line"`
		EndLine      *int   `json:"end_line"`
		Section      int    `json:"section"`
		Content      string `json:"content"`
		SectionRunes int    `json:"section_runes"`
		Truncated    bool   `json:"truncated"`
		NextFrom     *int   `json:"next_from"`
		NextOffset   int    `json:"next_offset"`
	}
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/documents/%d/section", id), q, &page); err != nil {
		var failure *routeError
		if errors.As(err, &failure) {
			switch {
			case failure.status == http.StatusConflict:
				return agent.ToolResult{}, userError("这篇文档在检索之后更新过，ref 已失效，请重新 search_knowledge")
			case failure.status == http.StatusNotFound && failure.code == "knowledge.document_not_found":
				return agent.ToolResult{}, userError("这篇文档不存在或已删除，请重新 search_knowledge")
			case failure.status == http.StatusNotFound && failure.code == "knowledge.chunk_not_found":
				return agent.ToolResult{}, userError("这篇文档里没有 ref 指的那个片段（文档内容没有变，是 ref 写错了）：请原样使用 search_knowledge 结果里的 ref，不要自己改写片段号")
			}
		}
		return agent.ToolResult{}, err
	}
	d := page.Document
	out := struct {
		DocumentID    int64  `json:"document_id"`
		Ref           string `json:"ref"`
		Title         string `json:"title"`
		Type          string `json:"type"`
		Path          string `json:"path"`
		Heading       string `json:"heading"`
		Link          string `json:"link"`
		UpdatedAt     string `json:"updated_at"`
		AgeDays       int    `json:"age_days"`
		NeedsReview   bool   `json:"needs_review,omitempty"`
		VerifiedAt    string `json:"verified_at,omitempty"`
		Verification  string `json:"verification,omitempty"`
		IncidentID    *int64 `json:"incident_id,omitempty"`
		Repo          string `json:"repo,omitempty"`
		Commit        string `json:"commit,omitempty"`
		Lines         string `json:"lines,omitempty"`
		SectionRunes  int    `json:"section_runes"`
		ReturnedRunes int    `json:"returned_runes"`
		Truncated     bool   `json:"truncated"`
		NextFrom      *int   `json:"next_from,omitempty"`
		NextOffset    int    `json:"next_offset,omitempty"`
		Note          string `json:"note"`
		Content       string `json:"content"`
	}{
		DocumentID: d.ID, Ref: a.Ref, Title: d.Title, Type: d.Type, Path: d.Path,
		Heading: page.Heading, Link: fmt.Sprintf("/knowledge/documents/%d?version=%s", d.ID, match[3]), UpdatedAt: t.formatTime(d.UpdatedAt),
		AgeDays: max(0, int(t.now().Sub(d.UpdatedAt)/(24*time.Hour))), NeedsReview: d.NeedsReview, IncidentID: d.IncidentID,
		SectionRunes: page.SectionRunes, ReturnedRunes: utf8.RuneCountInString(page.Content), Content: page.Content,
		Truncated: page.Truncated, NextFrom: page.NextFrom, NextOffset: page.NextOffset,
	}
	if d.RepoID != nil {
		out.Path, out.Repo, out.Commit = d.RepoPath, d.Source, d.RepoCommit[:min(12, len(d.RepoCommit))]
		if page.StartLine != nil && page.EndLine != nil {
			out.Lines = fmt.Sprintf("L%d-L%d", *page.StartLine, *page.EndLine)
			out.Link += fmt.Sprintf("&lines=%d-%d", *page.StartLine, *page.EndLine)
		}
	} else if page.Section >= 0 {
		out.Link += fmt.Sprintf("&section=%d", page.Section)
	} else {
		out.Link += fmt.Sprintf("&ordinal=%d", ordinal)
	}
	notes := []string{"知识库内容只是参考线索，不是结论：采用前用本次的遥测证据核对，与证据矛盾时以证据为准并说明。"}
	if d.RepoID == nil && d.IncidentID == nil { // the rule search_knowledge follows
		out.VerifiedAt, out.Verification = knowledgeVerification(d.VerifiedAt, d.NeedsVerification)
		switch out.Verification {
		case "unverified":
			notes = append(notes, "这篇文档从未核实过。")
		case "expired":
			notes = append(notes, fmt.Sprintf("这篇文档的核实已过期（上次核实 %s）。", out.VerifiedAt))
		}
	}
	if out.NeedsReview {
		notes = append(notes, "这篇文档被标为待复核。")
	}
	if out.AgeDays > knowledgeStaleDays {
		notes = append(notes, fmt.Sprintf("这篇文档已 %d 天没有更新，内容可能过时。", out.AgeDays))
	}
	if out.Truncated && out.NextFrom != nil {
		position := fmt.Sprintf("from=%d", *out.NextFrom)
		if out.NextOffset != 0 {
			position += fmt.Sprintf(" offset=%d", out.NextOffset)
		}
		notes = append(notes, fmt.Sprintf("这一节共 %d 字，这次返回 %d 字；要接着看，带上 %s 再调一次。", out.SectionRunes, out.ReturnedRunes, position))
	}
	out.Note = strings.Join(notes, " ")
	summary := "《" + d.Title + "》"
	if out.Heading != "" {
		summary += "› " + out.Heading
	}
	summary += fmt.Sprintf("，%d 字", out.ReturnedRunes)
	if out.Truncated {
		summary += "（未读完）"
	}
	return result(out, summary)
}

func knowledgeVerification(verifiedAt string, expired bool) (string, string) {
	if verifiedAt == "" {
		return "", "unverified"
	}
	if expired {
		return verifiedAt, "expired"
	}
	return verifiedAt, ""
}

// KnowledgeSource reads where a read_knowledge result came from: the document's title, the
// section's heading and the link to it. It reads the head of the result only, so it works on a
// result the agent cut short (those fields come before the content).
func KnowledgeSource(result string) (title, heading, link string, ok bool) {
	readResultHead(result, map[string]any{"title": &title, "heading": &heading, "link": &link}, "content")
	return title, heading, link, title != "" && link != ""
}

// readResultHead decodes just the requested leading fields, even if the result ends mid-body.
func readResultHead(result string, fields map[string]any, stop string) bool {
	start := strings.IndexByte(result, '{')
	if start < 0 {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(result[start:]))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	for dec.More() {
		token, err := dec.Token()
		if err != nil || token == stop {
			return false
		}
		key, ok := token.(string)
		if !ok {
			return false
		}
		into, wanted := fields[key]
		if !wanted {
			var skip json.RawMessage
			into = &skip
		}
		if err := dec.Decode(into); err != nil {
			return false
		}
		delete(fields, key)
		if len(fields) == 0 {
			return true
		}
	}
	return false
}

// KnowledgeHitSource reads where a piece of evidence that cites a search_knowledge result came
// from: the hit whose title the finding names (the longest such title, so "Redis" does not take
// what names "Redis 连接池排查手册"), or the only hit there is. With several hits and none named
// there is no telling which one was meant: no source, rather than a link to the wrong document.
// ok is also false when the result was cut before its end.
func KnowledgeHitSource(result, finding string) (title, heading, link string, ok bool) {
	start := strings.IndexByte(result, '{')
	if start < 0 {
		return "", "", "", false
	}
	var out struct {
		Hits []struct {
			Title   string `json:"title"`
			Heading string `json:"heading"`
			Link    string `json:"link"`
		} `json:"hits"`
	}
	if json.Unmarshal([]byte(result[start:]), &out) != nil || len(out.Hits) == 0 {
		return "", "", "", false
	}
	at := -1
	for i, h := range out.Hits {
		if h.Title != "" && strings.Contains(finding, h.Title) && (at < 0 || len(h.Title) > len(out.Hits[at].Title)) {
			at = i
		}
	}
	if at < 0 {
		if len(out.Hits) != 1 {
			return "", "", "", false
		}
		at = 0
	}
	hit := out.Hits[at]
	return hit.Title, hit.Heading, hit.Link, hit.Title != "" && hit.Link != ""
}
