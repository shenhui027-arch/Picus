package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/textutil"
)

// SimilarIncidentsName is the tool an investigation prefetches to find what people concluded about
// incidents like this one before.
const SimilarIncidentsName = "similar_incidents"

// Case sources (knowledge.SourceConfirmed, knowledge.SourceRejected and the postmortem's): the
// knowledge base is read through its API, so the names are repeated here.
const (
	sourceConfirmed  = "调查确认"
	sourceRejected   = "调查驳回"
	sourcePostmortem = "事件复盘"
)

const (
	similarMax         = 4
	similarSearch      = 16
	similarContentRune = 600
	similarLessonRune  = 300
	// similarResultBytes bounds the whole result, under the engine's cut (agent.Limits.MaxResultBytes).
	similarResultBytes = 8 << 10
)

const similarSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "incident_id": {"type": "integer", "description": "要找相似历史的事件编号"}
  },
  "required": ["incident_id"]
}`

func (t *toolset) similarIncidents() agent.Tool {
	tool := knowledgeTool(SimilarIncidentsName, "事件", []string{"历史故障", "相似案例", "incident history", "similarity"},
		brief("调查开始时找与这次事件相似的历史：人确认过的根因、被人否定过的结论和复盘案例。", agent.RoleInvestigation),
		"按告警名、服务、标签和事件标题，在知识库的历史案例里找与这次事件最相近的几条：人确认过的调查结论（confirmed）、被人否定过的调查结论及更正（rejected）、事件复盘（postmortem）。"+
			"每条给出类型、标题、所属事件、匹配上的特征和内容。历史案例只是参考线索，可以作为假设来源，但根因的依据不能只有它们，必须用本次的指标、日志、调用链核对。"+
			"rejected 的意思是：上次这样判断被人否定了，lesson 写明原因，这次不要不加核对地得出同样的结论。没有相似案例时只返回一句结论。",
		similarSchema, t.runSimilar)
	return tool
}

type similarCase struct {
	Kind       string   `json:"kind"` // confirmed | rejected | postmortem
	Title      string   `json:"title"`
	IncidentID int64    `json:"incident_id"`
	ReportID   int64    `json:"report_id,omitempty"`
	Matched    []string `json:"matched"`
	Lesson     string   `json:"lesson,omitempty"`
	Content    string   `json:"content"`
	score      int
	id         int64     // document id, to order cases saved at the same time
	at         time.Time // when the case was saved
}

func (t *toolset) runSimilar(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		IncidentID int64 `json:"incident_id"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	var detail struct {
		Incident incidents.Incident `json:"incident"`
		Group    incidents.Group    `json:"group"`
	}
	if err := t.get(ctx, user, "/api/v1/incidents/"+strconv.FormatInt(a.IncidentID, 10), nil, &detail); err != nil {
		return agent.ToolResult{}, err
	}
	inc := detail.Incident
	members := []incidents.Incident{inc}
	for _, member := range detail.Group.Members {
		if member.ID != inc.ID {
			members = append(members, member.Incident)
		}
	}
	var graph incidents.HistoryTopology
	if topo, ok := t.topology.(interface {
		HistorySnapshot(context.Context, auth.User, []incidents.Incident, int) (incidents.HistoryTopology, error)
	}); ok {
		graph, _ = topo.HistorySnapshot(ctx, user, members, 1)
	}
	base := HistoryTerms(inc)
	extra := HistoryExtraTerms(members, graph)
	type hit struct {
		Document struct {
			ID         int64  `json:"id"`
			Source     string `json:"source"`
			IncidentID *int64 `json:"incident_id"`
		} `json:"document"`
	}
	search := func(terms []string, keywordsOnly bool) ([]hit, error) {
		if len(terms) == 0 {
			return nil, nil
		}
		q := url.Values{"q": {textutil.ClipRunes(strings.Join(terms, " "), 1000)}, "type": {"case"}, "source": {"case"}, "page_size": {strconv.Itoa(similarSearch)}, "page": {"1"}, "wait_ms": {"3000"}}
		if keywordsOnly {
			q.Set("semantic", "false")
		}
		var resp struct {
			Items []hit `json:"items"`
		}
		err := t.get(ctx, user, "/api/v1/knowledge/search", q, &resp)
		return resp.Items, err
	}
	hits, err := search(base, false)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if len(extra) > 0 {
		more, err := search(extra, true)
		if err != nil {
			return agent.ToolResult{}, err
		}
		hits = append(hits, more...)
	}
	seen, own := map[int64]bool{}, map[int64]bool{inc.ID: true}
	for _, member := range members {
		own[member.ID] = true
	}
	var docs []HistoryDocument
	var failures similarReadFailures
	for rank, item := range hits {
		d := item.Document
		if d.IncidentID == nil || own[*d.IncidentID] || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		doc := HistoryDocument{ID: d.ID, IncidentID: *d.IncidentID, Source: d.Source, Rank: rank}
		err := t.get(ctx, user, "/api/v1/knowledge/documents/"+strconv.FormatInt(d.ID, 10), nil, &doc)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return agent.ToolResult{}, ctxErr
		}
		var route *routeError
		_ = errors.As(err, &route)
		switch {
		case err == nil:
			docs = append(docs, doc)
		case route != nil && route.status == http.StatusNotFound && route.code == "knowledge.document_not_found":
			// A document may have been deleted since the search.
		case errors.Is(err, context.DeadlineExceeded),
			route != nil && (route.status/100 == 5 || route.status == http.StatusRequestTimeout):
			failures.retryable++
		default:
			failures.permanent++
			reason := "响应无法解码"
			if route != nil {
				reason = strings.TrimSuffix(failureKind(route.status), "：")
				if reason == "" {
					reason = fmt.Sprintf("HTTP %d", route.status)
				}
			}
			if !slices.Contains(failures.reasons, reason) {
				failures.reasons = append(failures.reasons, reason)
			}
		}
	}
	if failures.retryable+failures.permanent > 0 && len(docs) == 0 {
		return agent.ToolResult{}, &agent.UserError{Message: "历史案例读取失败。" + failures.note()}
	}
	return rankHistory(members, graph, docs, false, failures)
}

type similarReadFailures struct {
	retryable, permanent int
	reasons              []string
}

func (f similarReadFailures) note() string {
	var note string
	if f.retryable > 0 {
		note = fmt.Sprintf("%d 条暂未能读取，可稍后重试。", f.retryable)
	}
	if f.permanent > 0 {
		note += fmt.Sprintf("%d 条读取失败（%s），需先处理错误。", f.permanent, strings.Join(f.reasons, "、"))
	}
	return note
}

// RankHistory scores the retrieved cases and renders the existing tool result without I/O.
// The legacy scoring is retained for evaluation against the same corpus.
// Live investigations use the cases available at lookup time. The replay cutoff is enforced
// separately when building the evaluation library.
func RankHistory(members []incidents.Incident, graph incidents.HistoryTopology, docs []HistoryDocument, legacy bool) (agent.ToolResult, error) {
	return rankHistory(members, graph, docs, legacy, similarReadFailures{})
}

func rankHistory(members []incidents.Incident, graph incidents.HistoryTopology, docs []HistoryDocument, legacy bool, failures similarReadFailures) (agent.ToolResult, error) {
	inc := members[0]
	terms := HistoryTerms(inc)
	missing := failures.retryable + failures.permanent
	out := struct {
		IncidentID int64         `json:"incident_id"`
		Searched   string        `json:"searched"`
		Cases      []similarCase `json:"cases"`
		Note       string        `json:"note"`
		Missing    int           `json:"missing,omitempty"`
	}{IncidentID: inc.ID, Searched: textutil.ClipRunes(strings.Join(terms, " "), 200), Cases: []similarCase{},
		Note: "历史案例只是参考线索：可以作为假设来源，根因依据必须有本次的工具结果。rejected 表示上次那样判断被人否定了。", Missing: missing}
	if !legacy {
		out.Note = "仅供参考，须用本次证据核对。"
	}
	var missingNote string
	if missing > 0 {
		note := "另有 " + failures.note()
		missingNote = "。" + note
		out.Note += " " + note
	}
	own := map[int64]bool{}
	for _, member := range members {
		own[member.ID] = true
	}
	profile := newHistoryProfile(members, graph, docs)
	for _, doc := range docs {
		if own[doc.IncidentID] {
			continue
		}
		c := similarCase{IncidentID: doc.IncidentID, score: max(1, similarSearch-doc.Rank), id: doc.ID}
		switch doc.Source {
		case sourceConfirmed:
			c.Kind = "confirmed"
		case sourceRejected:
			c.Kind = "rejected"
		case sourcePostmortem:
			c.Kind = "postmortem"
		default:
			continue
		}
		c.Title, c.ReportID, c.at = doc.Title, doc.ReportID, doc.ImportedAt
		fields := caseFields(doc.Body)
		c.Matched, c.score = profile.score(inc, fields, legacy, c.score)
		if len(c.Matched) == 0 {
			continue // only a word in common: not similar enough to show
		}
		c.Matched = c.Matched[:min(len(c.Matched), 6)]
		for i := range c.Matched {
			c.Matched[i] = textutil.ClipRunes(c.Matched[i], 120)
		}
		if c.Kind == "rejected" {
			c.Lesson = textutil.ClipRunes(rejectionLesson(fields), similarLessonRune)
		}
		c.Content = textutil.ClipRunes(caseDigest(doc.Body, !legacy), similarContentRune)
		out.Cases = append(out.Cases, c)
	}
	if len(out.Cases) == 0 {
		if missing > 0 {
			return result(out, "已读取的案例均不匹配"+missingNote)
		}
		return concluded(out, "没有相似的历史案例",
			fmt.Sprintf("没有找到与事件 %d 相似的已确认案例、驳回经验或复盘案例（按告警名、服务和事件标题「%s」在知识库的历史案例里查找）。", inc.ID, out.Searched))
	}
	out.Cases = oneRejectionPerReport(out.Cases)
	slices.SortStableFunc(out.Cases, func(x, y similarCase) int { return y.score - x.score })
	out.Cases = out.Cases[:min(len(out.Cases), similarMax)]
	// The result stays well under what the engine gives the model whole, so it is never cut and the
	// console reads the same cases the model did.
	for len(out.Cases) > 1 {
		if raw, _ := json.Marshal(out); len(raw) <= similarResultBytes {
			break
		}
		out.Cases = out.Cases[:len(out.Cases)-1]
	}
	if raw, _ := json.Marshal(out); len(raw) > similarResultBytes {
		c := &out.Cases[0]
		c.Content, c.Lesson = textutil.ClipRunes(c.Content, 200), textutil.ClipRunes(c.Lesson, 150)
		if raw, _ := json.Marshal(out); len(raw) > similarResultBytes {
			c.Content = ""
		}
	}
	kinds := map[string]int{}
	for _, c := range out.Cases {
		kinds[c.Kind]++
	}
	return result(out, fmt.Sprintf("相似历史 %d 条（已确认 %d、被否定 %d、复盘 %d）", len(out.Cases), kinds["confirmed"], kinds["rejected"], kinds["postmortem"])+missingNote)
}

// oneRejectionPerReport leaves one rejected case for each report: its review and people's "not
// useful" feedback may each have rejected the same conclusion. The one kept is the latest, with the
// best score of them. A report that also has a confirmed case was borne out in the end: its
// rejection goes after the confirmation.
func oneRejectionPerReport(cases []similarCase) []similarCase {
	kept := map[int64]int{}      // report -> index in out of its rejected case
	confirmed := map[int64]int{} // report -> score of its confirmed case
	out := make([]similarCase, 0, len(cases))
	for _, c := range cases {
		if c.Kind == "confirmed" && c.ReportID != 0 {
			confirmed[c.ReportID] = max(confirmed[c.ReportID], c.score)
		}
		if c.Kind != "rejected" || c.ReportID == 0 {
			out = append(out, c)
			continue
		}
		i, ok := kept[c.ReportID]
		if !ok {
			kept[c.ReportID] = len(out)
			out = append(out, c)
			continue
		}
		best := max(out[i].score, c.score)
		if c.at.After(out[i].at) || c.at.Equal(out[i].at) && c.id > out[i].id {
			out[i] = c
		}
		out[i].score = best
	}
	for i, c := range out {
		if s, ok := confirmed[c.ReportID]; ok && c.Kind == "rejected" && c.score >= s {
			out[i].score = s - 1
		}
	}
	return out
}

// caseFields reads the "- name：value" lines a case document starts its items with
// (investigate.caseMarkdown, postmortem.caseDocument). Only lines that begin so count, and only the
// first of each name: a title or a label that happens to contain such a phrase is not a field.
// A postmortem's fields are read only from its impact section.
func caseFields(body string) map[string]string {
	fields := map[string]string{}
	sectioned := strings.HasPrefix(body, "## ") || strings.Contains(body, "\n## ")
	impact := !sectioned
	for _, line := range strings.Split(body, "\n") {
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			impact = strings.TrimSpace(heading) == "影响"
			continue
		}
		if !impact {
			continue
		}
		rest, ok := strings.CutPrefix(line, "- ")
		if !ok {
			continue
		}
		name, value, ok := strings.Cut(rest, "：")
		if !ok || strings.ContainsAny(name, " ：") {
			continue
		}
		if _, dup := fields[name]; !dup {
			fields[name] = strings.TrimSpace(value)
		}
	}
	return fields
}

// splitList splits a field that lists several values (services, labels).
func splitList(value string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '，' || r == '、' || r == ',' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// caseDigest is what of a case the model reads: an investigation case with its conclusion and
// evidence first; of a postmortem, its feature lines, root cause and lessons.
func caseDigest(body string, compact bool) string {
	if !strings.HasPrefix(body, "## ") && !strings.Contains(body, "\n## ") {
		lines := strings.Split(body, "\n")
		selected := make([]bool, len(lines))
		ordered := make([]string, 0, len(lines))
		for _, name := range []string{"结论", "根因", "根因对象", "当时的结论（已被人否定）", "否定的原因与更正", "关键证据", "处置建议"} {
			for i, line := range lines {
				if !strings.HasPrefix(line, "- "+name+"：") {
					continue
				}
				ordered = append(ordered, line)
				selected[i] = true
				if name == "关键证据" || name == "处置建议" {
					for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], "  - "); j++ {
						ordered = append(ordered, lines[j])
						selected[j] = true
					}
				}
			}
		}
		for i, line := range lines {
			if compact && (strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "- 事件：") ||
				strings.HasPrefix(line, "- 告警名：") || strings.HasPrefix(line, "- 服务：") ||
				strings.HasPrefix(line, "- 标签：") || strings.HasPrefix(line, "- 来源：")) {
				continue
			}
			if !selected[i] {
				ordered = append(ordered, line)
			}
		}
		text := strings.Join(ordered, "\n")
		if compact {
			text = strings.TrimSpace(text)
		}
		return text
	}
	var b strings.Builder
	for _, section := range strings.Split(strings.TrimPrefix(body, "## "), "\n## ") {
		heading, text, _ := strings.Cut(section, "\n")
		switch strings.TrimSpace(heading) {
		case "影响", "根因", "经验":
			fmt.Fprintf(&b, "%s：%s\n", strings.TrimSpace(heading), strings.Join(strings.Fields(text), " "))
		}
	}
	return b.String()
}

// rejectionLesson words a rejected conclusion the way the model is to read it.
func rejectionLesson(fields map[string]string) string {
	said, why := fields["当时的结论（已被人否定）"], fields["否定的原因与更正"]
	if said == "" {
		return ""
	}
	return fmt.Sprintf("上次判断「%s」被人否定了，原因是：%s", textutil.ClipRunes(said, 120), textutil.ClipRunes(why, 160))
}
