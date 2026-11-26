package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
)

const (
	defaultIncidentLimit = 20
	maxTimelineShown     = 40
	maxTimelineRunes     = 300
	maxDescriptionRunes  = 1000
)

const incidentsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "id": {"type": "integer", "minimum": 1, "description": "事件 ID，看这个事件的详情和时间线。给了 id 就不要再给筛选条件。"},
    "status": {"type": "array", "items": {"type": "string", "enum": ["firing", "acknowledged", "resolved", "closed"]}, "description": "按状态筛选：firing 进行中、acknowledged 已认领、resolved 已恢复、closed 已关闭。可多选，不填则不限。"},
    "severity": {"type": "array", "items": {"type": "string", "enum": ["P1", "P2", "P3", "P4"]}, "description": "按级别筛选，P1 最严重。可多选，不填则不限。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "列表最多返回多少条，默认 20，上限 100。"},
    "page": {"type": "integer", "minimum": 1, "description": "第几页，从 1 开始，每页 limit 条。"}
  }
}`

type incidentListDigest struct {
	Total    *int `json:"total"`
	Page     int  `json:"page"`
	Returned int  `json:"returned"`
}

func (t *toolset) queryIncidents() agent.Tool {
	out := tool("query_incidents", "事件", []string{"事故", "告警", "incidents", "alerts"},
		brief("要了解有哪些事件或某个事件的经过时用：返回事件列表，或单个事件的详情与时间线。"),
		"查询事件（由告警归并而成）。不给 id 时列出事件（最近的在前）：级别、状态、服务、认领人、开始与最近触发时间，可按状态和级别筛选，并给出符合条件的总数；"+
			"给 id 时返回事件详情、本轮告警的新触发次数和本轮时间线（新的在前，最多保留最近 40 条并写明省略了多少条更早的）。"+
			"何时用：了解现在有哪些进行中的事件、某个事件从什么时候开始、有没有相关的历史事件。"+
			"注意：事件列表不支持关键字搜索，只能按状态和级别筛选；按服务找事件时，请在返回的 service 字段里自行比对。",
		incidentsSchema, t.runIncidents)
	out.Digest = digestOf(t.verdicts, func(v *incidentListDigest) (any, string) {
		if v.Total == nil || *v.Total != 0 || v.Returned != 0 {
			return nil, ""
		}
		return nil, noDataConclusion("query_incidents", fmt.Sprintf("事件列表第 %d 页", v.Page), "本次查询中", "平台事件记录",
			"符合本次状态和级别筛选条件的事件总数为 0", "这里只查已归并为事件的告警。")
	})
	return out
}

func (t *toolset) runIncidents(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		ID       *int64   `json:"id"`
		Status   []string `json:"status"`
		Severity []string `json:"severity"`
		Limit    *int     `json:"limit"`
		Page     *int     `json:"page"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.ID != nil {
		if len(a.Status) > 0 || len(a.Severity) > 0 || a.Limit != nil || a.Page != nil {
			return agent.ToolResult{}, userError("给了 id 就只看这一个事件，不要同时给 status、severity、limit、page")
		}
		return t.incidentDetail(ctx, user, *a.ID)
	}
	limit := defaultIncidentLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	page := 1
	if a.Page != nil {
		page = *a.Page
	}
	q := url.Values{"page_size": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}}
	if len(a.Status) > 0 {
		q.Set("status", strings.Join(a.Status, ","))
	}
	if len(a.Severity) > 0 {
		q.Set("severity", strings.Join(a.Severity, ","))
	}
	var resp struct {
		Items []incidentView `json:"items"`
		Total int            `json:"total"`
	}
	if err := t.get(ctx, user, "/api/v1/incidents", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	type item struct {
		ID          int64  `json:"id"`
		Title       string `json:"title"`
		Severity    string `json:"severity"`
		Status      string `json:"status"`
		Service     string `json:"service,omitempty"`
		Assignee    string `json:"assignee,omitempty"`
		StartedAt   string `json:"started_at"`
		LastSeenAt  string `json:"last_seen_at"`
		ResolvedAt  string `json:"resolved_at,omitempty"`
		FiringCount int    `json:"firing_count"`
	}
	out := struct {
		Total    int    `json:"total"`
		Page     int    `json:"page"`
		Returned int    `json:"returned"`
		Items    []item `json:"incidents"`
		Note     string `json:"note,omitempty"`
	}{Total: resp.Total, Page: page, Returned: len(resp.Items), Items: []item{}}
	for _, inc := range resp.Items {
		out.Items = append(out.Items, item{
			ID: inc.ID, Title: inc.Title, Severity: inc.Severity, Status: inc.Status, Service: inc.Service,
			Assignee: cmp.Or(inc.AssigneeName, inc.Assignee), StartedAt: t.formatTime(inc.StartedAt),
			LastSeenAt: t.formatTime(inc.LastSeenAt), ResolvedAt: t.formatTimePtr(inc.ResolvedAt),
			FiringCount: inc.FiringCount,
		})
	}
	if len(resp.Items) == 0 {
		out.Note = "没有符合条件的事件。"
		return result(out, "没有符合条件的事件")
	}
	summary := fmt.Sprintf("共 %d 个事件，返回 %d 个", resp.Total, len(resp.Items))
	if resp.Total > page*limit {
		out.Note = "还有更多，可以加大 page 翻页，或加筛选条件。"
	}
	return result(out, summary)
}

type incidentView struct {
	ID           int64             `json:"id"`
	GroupKey     string            `json:"group_key"`
	Title        string            `json:"title"`
	Description  string            `json:"description"`
	Severity     string            `json:"severity"`
	Status       string            `json:"status"`
	Service      string            `json:"service"`
	Assignee     string            `json:"assignee"`
	AssigneeName string            `json:"assignee_name"`
	Labels       map[string]string `json:"labels"`
	AlertCount   int               `json:"alert_count"`
	FiringCount  int               `json:"firing_count"`
	StartedAt    time.Time         `json:"started_at"`
	LastSeenAt   time.Time         `json:"last_seen_at"`
	ResolvedAt   *time.Time        `json:"resolved_at"`
	ClosedAt     *time.Time        `json:"closed_at"`
}

func (t *toolset) incidentDetail(ctx context.Context, user auth.User, id int64) (agent.ToolResult, error) {
	var resp struct {
		Incident incidentView              `json:"incident"`
		Timeline []incidents.TimelineEntry `json:"timeline"` // worded for the model by Line
		Alerts   []incidents.Alert         `json:"alerts"`
	}
	if err := t.get(ctx, user, "/api/v1/incidents/"+strconv.FormatInt(id, 10), nil, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	inc := resp.Incident
	notes := incidents.NotesOf(resp.Alerts, inc.Description)
	timeline := incidents.CurrentEpisodeTimeline(resp.Timeline)
	type entry struct {
		At    string `json:"at"`
		Kind  string `json:"kind"`
		Actor string `json:"actor,omitempty"`
		Text  string `json:"text"`
	}
	out := struct {
		ID                int64                 `json:"id"`
		Title             string                `json:"title"`
		Description       string                `json:"description,omitempty"`
		AlertNotes        []incidents.AlertNote `json:"alert_notes,omitempty"` // what the alerts add to the description
		Runbooks          []string              `json:"runbooks,omitempty"`
		Severity          string                `json:"severity"`
		Status            string                `json:"status"`
		Service           string                `json:"service,omitempty"`
		Assignee          string                `json:"assignee,omitempty"`
		GroupKey          string                `json:"group_key"`
		Labels            map[string]string     `json:"labels"`
		EpisodeAlertCount int                   `json:"episode_alert_firings"`
		FiringCount       int                   `json:"firing_count"`
		StartedAt         string                `json:"started_at"`
		LastSeenAt        string                `json:"last_seen_at"`
		ResolvedAt        string                `json:"resolved_at,omitempty"`
		ClosedAt          string                `json:"closed_at,omitempty"`
		TimelineTotal     int                   `json:"timeline_total"`
		TimelineOmitted   int                   `json:"timeline_omitted_earliest,omitempty"`
		Timeline          []entry               `json:"timeline"`
	}{
		ID: inc.ID, Title: inc.Title, Description: clip(inc.Description, maxDescriptionRunes), Severity: inc.Severity, Status: inc.Status,
		AlertNotes: notes.Descriptions, Runbooks: notes.Runbooks,
		Service: inc.Service, Assignee: cmp.Or(inc.AssigneeName, inc.Assignee), GroupKey: inc.GroupKey, Labels: inc.Labels,
		EpisodeAlertCount: incidents.EpisodeAlertCount(inc.AlertCount, resp.Timeline), FiringCount: inc.FiringCount, StartedAt: t.formatTime(inc.StartedAt),
		LastSeenAt: t.formatTime(inc.LastSeenAt), ResolvedAt: t.formatTimePtr(inc.ResolvedAt), ClosedAt: t.formatTimePtr(inc.ClosedAt),
		TimelineTotal: len(timeline), Timeline: []entry{},
	}
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	if len(timeline) > maxTimelineShown {
		// The route lists the newest first, so the head is what is latest.
		out.TimelineOmitted = len(timeline) - maxTimelineShown
		timeline = timeline[:maxTimelineShown]
	}
	for _, e := range timeline {
		out.Timeline = append(out.Timeline, entry{t.formatTime(e.At), e.Kind, e.Actor, clip(singleLine(e.Line()), maxTimelineRunes)})
	}
	summary := fmt.Sprintf("事件 #%d「%s」，%s，%s，本轮时间线 %d 条", inc.ID, inc.Title, inc.Severity, inc.Status, out.TimelineTotal)
	return result(out, summary)
}
