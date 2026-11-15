package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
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

var knowledgeRefPattern = regexp.MustCompile(`^K(\d+):(\d+)$`)

const knowledgeReadSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "ref": {"type": "string", "description": "search_knowledge 命中里的 ref，如 K12:3。"},
    "from": {"type": "integer", "minimum": 0, "description": "接着读被截断的一节，填上一次结果里的 next_from。"}
  },
  "required": ["ref"]
}`

func (t *toolset) readKnowledge() agent.Tool {
	return knowledgeTool("read_knowledge",
		"读出 search_knowledge 截断或没有给出的整节，也用于接着阅读（代码文件则是那个片段）；带命中的 ref 从这一节的开头读，一次最多约 9 KB（中文约 3000 字），超出会截断并给出 next_from，带 from 接着读；知识库内容只是参考，采用前要用本次证据核对。",
		knowledgeReadSchema, t.runReadKnowledge)
}

func (t *toolset) runReadKnowledge(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Ref  string `json:"ref"`
		From *int   `json:"from"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	match := knowledgeRefPattern.FindStringSubmatch(a.Ref)
	if match == nil {
		return agent.ToolResult{}, userError("ref 应为 search_knowledge 命中里的 ref，如 K12:3")
	}
	id, idErr := strconv.ParseInt(match[1], 10, 64)
	ordinal, ordinalErr := strconv.Atoi(match[2])
	if idErr != nil || ordinalErr != nil {
		return agent.ToolResult{}, userError("ref 应为 search_knowledge 命中里的 ref，如 K12:3")
	}
	if a.From != nil && *a.From < 0 {
		return agent.ToolResult{}, userError("from 应为上一次结果里的 next_from")
	}
	type chunk struct {
		Ordinal   int    `json:"ordinal"`
		Heading   string `json:"heading"`
		Section   int    `json:"section"`
		Content   string `json:"content"`
		StartLine *int   `json:"start_line"`
		EndLine   *int   `json:"end_line"`
	}
	var d struct {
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
		Sections    []chunk   `json:"sections"`
	}
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/documents/%d", id), nil, &d); err != nil {
		var missing *agent.UserError
		if errors.As(err, &missing) && missing.Message == "文档不存在" {
			return agent.ToolResult{}, userError("这篇文档不存在或已删除，请重新 search_knowledge")
		}
		return agent.ToolResult{}, err
	}
	var hit *chunk
	for i := range d.Sections {
		if d.Sections[i].Ordinal == ordinal {
			hit = &d.Sections[i]
			break
		}
	}
	if hit == nil {
		return agent.ToolResult{}, userError("这篇文档已更新，没有这个片段了，请重新 search_knowledge")
	}
	chunks := []chunk{*hit}
	if d.RepoID == nil && hit.Section >= 0 {
		chunks = nil
		for _, c := range d.Sections {
			if c.Section == hit.Section {
				chunks = append(chunks, c)
			}
		}
		sort.Slice(chunks, func(i, j int) bool { return chunks[i].Ordinal < chunks[j].Ordinal })
	}
	start := 0
	if a.From != nil {
		start = -1
		for i, c := range chunks {
			if c.Ordinal == *a.From {
				start = i
				break
			}
		}
		if start < 0 {
			return agent.ToolResult{}, userError("from 应为上一次结果里的 next_from")
		}
	}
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
		IncidentID    *int64 `json:"incident_id,omitempty"`
		Repo          string `json:"repo,omitempty"`
		Commit        string `json:"commit,omitempty"`
		Lines         string `json:"lines,omitempty"`
		SectionRunes  int    `json:"section_runes"`
		ReturnedRunes int    `json:"returned_runes"`
		Truncated     bool   `json:"truncated"`
		NextFrom      *int   `json:"next_from,omitempty"`
		Note          string `json:"note"`
		Content       string `json:"content"`
	}{
		DocumentID: d.ID, Ref: a.Ref, Title: d.Title, Type: d.Type, Path: d.Path,
		Heading: chunks[start].Heading, Link: fmt.Sprintf("/knowledge/documents/%d", d.ID), UpdatedAt: t.formatTime(d.UpdatedAt),
		AgeDays: max(0, int(t.now().Sub(d.UpdatedAt)/(24*time.Hour))), NeedsReview: d.NeedsReview, IncidentID: d.IncidentID,
	}
	if d.RepoID != nil {
		out.Path, out.Repo, out.Commit = d.RepoPath, d.Source, d.RepoCommit[:min(12, len(d.RepoCommit))]
		if c := chunks[start]; c.StartLine != nil && c.EndLine != nil {
			out.Lines = fmt.Sprintf("L%d-L%d", *c.StartLine, *c.EndLine)
			out.Link += fmt.Sprintf("?lines=%d-%d", *c.StartLine, *c.EndLine)
		}
	} else if hit.Section >= 0 {
		out.Link += fmt.Sprintf("?section=%d", hit.Section)
	}
	for _, c := range chunks {
		out.SectionRunes += utf8.RuneCountInString(c.Content)
	}
	out.Content = chunks[start].Content
	clipped := len(out.Content) > maxReadBytes
	if clipped { // cut at a rune's start
		cut := maxReadBytes
		for !utf8.RuneStart(out.Content[cut]) {
			cut--
		}
		out.Content = out.Content[:cut]
	}
	end := start + 1
	for !clipped && end < len(chunks) && len(out.Content)+2+len(chunks[end].Content) <= maxReadBytes {
		out.Content += "\n\n" + chunks[end].Content
		end++
	}
	out.ReturnedRunes = utf8.RuneCountInString(out.Content)
	notes := []string{"知识库内容只是参考线索，不是结论：采用前用本次的遥测证据核对，与证据矛盾时以证据为准并说明。"}
	if out.NeedsReview {
		notes = append(notes, "这篇文档被标为待复核。")
	}
	if out.AgeDays > knowledgeStaleDays {
		notes = append(notes, fmt.Sprintf("这篇文档已 %d 天没有更新，内容可能过时。", out.AgeDays))
	}
	if clipped {
		out.Truncated = true
		notes = append(notes, "这个片段本身超过了一次能返回的长度，只给了开头；完整内容请打开 link 看原文。")
	}
	if end < len(chunks) {
		out.Truncated, out.NextFrom = true, &chunks[end].Ordinal
		notes = append(notes, fmt.Sprintf("这一节共 %d 字，这次返回 %d 字；要接着看，带上 from=%d 再调一次。", out.SectionRunes, out.ReturnedRunes, *out.NextFrom))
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

// KnowledgeSource reads where a read_knowledge result came from: the document's title, the
// section's heading and the link to it. It reads the head of the result only, so it works on a
// result the agent cut short (those fields come before the content).
func KnowledgeSource(result string) (title, heading, link string, ok bool) {
	start := strings.IndexByte(result, '{')
	if start < 0 {
		return "", "", "", false
	}
	dec := json.NewDecoder(strings.NewReader(result[start:]))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return "", "", "", false
	}
	seen := 0
	for dec.More() {
		token, err := dec.Token()
		if err != nil || token == "content" {
			break
		}
		var into *string
		switch token {
		case "title":
			into, seen = &title, seen|1
		case "heading":
			into, seen = &heading, seen|2
		case "link":
			into, seen = &link, seen|4
		}
		if into != nil {
			if err := dec.Decode(into); err != nil {
				break
			}
		} else {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				break
			}
		}
		if seen == 7 {
			break
		}
	}
	return title, heading, link, title != "" && link != ""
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
