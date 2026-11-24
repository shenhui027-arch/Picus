package investeval

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/investigate"
	"picus/internal/knowledge"
)

// HistoryCase is a case the knowledge base of a simulated question holds: what a reviewed report of
// an earlier incident left there (investigate.CaseMarkdown).
type HistoryCase struct {
	SavedAt    time.Time `json:"saved_at,omitzero"`
	RootObject string    `json:"root_object,omitempty"`
	Rejected   bool      `json:"rejected"`
	IncidentID int64     `json:"incident_id"`
	ReportID   int64     `json:"report_id"`
	Title      string    `json:"title"`
	Content    string    `json:"content"`
}

// WithHistory gives a simulated question the history of a similar incident three days earlier,
// the same alert on the same service, as people reviewed it: for a question with a root cause, a
// report confirmed with that root cause; for one with nothing to find, a report rejected because it
// named the alerting service while nothing had changed. It is the upper bound of what history can
// do: the history is right.
func WithHistory(s Scenario) (Scenario, error) {
	if s.Source == SourceSim && s.Incident.ID == 0 {
		built, _, err := Simulate(s.Sim.Class, s.Sim.Seed, s.Sim.End)
		if err != nil {
			return s, err
		}
		s.Incident, s.Timeline, s.Now, s.Timezone = built.Incident, built.Timeline, built.Now, built.Timezone
		if s.Truth.Expect == "" {
			s.Truth = built.Truth
		}
	}
	if s.Truth.Expect == ExpectRootCause && len(s.Truth.Objects) == 0 {
		return s, fmt.Errorf("题目 %s 的 truth.objects 为空，不能加历史", s.Name)
	}
	past := s.Incident
	past.ID = s.Incident.ID + 900
	past.StartedAt = s.Incident.StartedAt.Add(-72 * time.Hour)
	reviewed := past.StartedAt.Add(2 * time.Hour)
	r := investigate.Report{ID: past.ID + 9000, IncidentID: past.ID, ReviewedByName: "值班工程师", ReviewedAt: &reviewed}
	switch s.Truth.Expect {
	case ExpectRootCause:
		object := s.Truth.Objects[0]
		r.Status, r.Object = investigate.StatusConfirmed, object
		r.RootCause = fmt.Sprintf("%s 出现故障，经调用链传到 %s 触发告警", object, s.Incident.Service)
		r.Evidence = []investigate.Evidence{{Tool: "get_rca_candidates", Finding: fmt.Sprintf("根因候选里 %s 的异常起点最早", object)}}
	case ExpectNone:
		r.Status, r.Object = investigate.StatusRejected, s.Incident.Service
		r.RootCause = fmt.Sprintf("%s 出现故障", s.Incident.Service)
		r.ReviewNote = "不是故障：这个告警只是平时就有的波动（阈值附近抖动或周期性尖峰），没有任何对象发生状态变化，不需要处理"
	default:
		return s, nil
	}
	title, markdown := investigate.CaseMarkdown(r, past, s.Location())
	s.History = append(s.History, HistoryCase{SavedAt: reviewed, Rejected: r.Status == investigate.StatusRejected, IncidentID: past.ID, ReportID: r.ID, Title: title, Content: markdown})
	return s, nil
}

// knowledgeHistory serves the knowledge search of a question: its history cases, to any search of
// the cases that shares a word with them; nothing otherwise.
type knowledgeHistory struct{ s Scenario }

func (k knowledgeHistory) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/search", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		items := []map[string]any{}
		query := req.URL.Query()
		if t := query.Get("type"); t == "" || t == "case" {
			words := strings.Fields(query.Get("q"))
			for _, c := range k.s.History {
				if !containsAny(c.Content, words) {
					continue
				}
				source, path := knowledge.SourceConfirmed, "cases/investigation-"
				if c.Rejected {
					source, path = knowledge.SourceRejected, "cases/investigation-rejected-"
				}
				items = append(items, map[string]any{
					"document": map[string]any{"id": c.ReportID, "title": c.Title, "type": "case", "source": source,
						"path": path + strconv.FormatInt(c.ReportID, 10) + ".md", "incident_id": c.IncidentID, "report_id": c.ReportID},
					"chunk":        map[string]any{"heading": c.Title},
					"snippet":      firstLine(c.Content, 120),
					"section_body": map[string]any{"content": c.Content, "truncated": false},
				})
			}
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "neighbors": []any{}})
	})
	r.Handle("GET /api/v1/knowledge/documents/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		for _, c := range k.s.History {
			if strconv.FormatInt(c.ReportID, 10) == req.PathValue("id") {
				httpapi.WriteJSON(w, http.StatusOK, map[string]any{"id": c.ReportID, "title": c.Title, "type": "case", "report_id": c.ReportID,
					"incident_id": c.IncidentID, "body": c.Content, "imported_at": c.SavedAt})
				return
			}
		}
		httpapi.WriteError(w, http.StatusNotFound, "文档不存在")
	})
	r.Handle("GET /api/v1/knowledge/repos", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})
}

func containsAny(text string, words []string) bool {
	for _, w := range words {
		if w != "" && strings.Contains(text, w) {
			return true
		}
	}
	return false
}
