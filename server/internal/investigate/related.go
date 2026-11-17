package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

// Fusion analysis: an investigation is shown every alert that fired around its fault (concurrent
// alerts, prefetched), and must say of each member of the fault group, and of anything outside it
// that it finds related, whether it is a symptom of the same cause, the cause, unrelated, or cannot
// be told. Those judgments are stored with the report (investigation_related): one outside the group
// judged related is put into the group (an investigation's membership, a person can take it out
// again); one inside judged unrelated is only proposed for removal, a person decides. What people
// decide is kept, for the case library to learn from (Judgments).

const (
	concurrentTool = "concurrent_alerts"
	// The window of concurrent alerts: from concurrentBefore before the incident's episode began to
	// concurrentAfter after it ended (or now), at most concurrentSpan long.
	concurrentBefore = 30 * time.Minute
	concurrentAfter  = 10 * time.Minute
	concurrentSpan   = 3 * time.Hour
	// maxOutside is how many incidents outside the group the result lists, the most related kept.
	maxOutside = 30
)

// Relations an investigation may judge an incident to have to its fault.
const (
	RelationSymptom   = "symptom"   // a symptom of the same cause
	RelationCause     = "cause"     // the cause, or the earliest sign of it
	RelationUnrelated = "unrelated" // not part of this fault
	RelationUnknown   = "unknown"   // cannot be told from what was found
)

var relations = []string{RelationSymptom, RelationCause, RelationUnrelated, RelationUnknown}

// promptFusion asks the model for the fusion judgments; it follows the task framing.
const promptFusion = `同期告警（融合分析）：
- 用户消息后面附有系统预先取好的同期告警（concurrent_alerts 的结果）：故障窗口前后触发过的告警和事件，分成本故障组内（in_group）和组外（outside），按开始时间排序。每条有对象、开始/恢复时间、级别、与主事件对象的拓扑关系和路径、规则给出的关联原因、是否反复自愈。
- 调查中要明确回答：这些告警里哪些是同一个根因的表现（symptom），哪个最可能是起因（cause），哪些无关（unrelated，说明依据），哪些判断不了（unknown，写明还缺什么）。
- 时间上先发生不等于原因；规则归组只说明可能相关，不说明因果；拓扑上依赖关系的方向、指标和日志的先后才是依据。
- 标为反复自愈（flapping）的告警是环境里经常出现又很快恢复的抖动，默认不当作根因或前置信号，除非本次有独立证据表明它这次不同。
- 组外的告警如果你认为相关，也要写进 related 说出来；组内你认为无关的，标 unrelated 并说明依据（系统不会自动移出，由人确认）。
- 同期告警结果里的 signals 是告警之外的事实信号（例如进程、容器、Pod 退出后被重新拉起的记录：挂掉与拉起时间、原因、是否人为）。进程确实退出过是事实，不要因为恢复得快就按反复自愈的抖动降权；但它在时间上靠前也不等于是根因，要用依赖关系和其他证据判断。与本次故障有关的信号也写进 related（用 signal_id）。
- 提交 submit_report 时在 related 里逐条交代：故障组内除本次调查的事件外，每个成员都必须有一条（判断不了就写 unknown 和缺什么）；incident_id 只能取同期告警结果里出现过的事件编号。`

// relatedEntry is one judgment in submit_report.
type relatedEntry struct {
	IncidentID int64    `json:"incident_id"`
	SignalID   string   `json:"signal_id"` // instead of incident_id: a concurrent signal (a restart, ...)
	Relation   string   `json:"relation"`
	Reason     string   `json:"reason"`
	Refs       []string `json:"refs"`
}

const relatedDescription = `
- related：同期告警的判断，格式为 [{"incident_id":12,"relation":"symptom","reason":"…","refs":["E3"]}]。relation 取 symptom（同一根因的表现）、cause（起因）、unrelated（无关）或 unknown（判断不了，reason 写缺什么）；reason 用 {{language}} 写依据；refs 可选，是支撑这条判断的引用号。故障组内除本次调查的事件外每个成员都要有一条；incident_id 必须出现在本次 concurrent_alerts 的结果里。交代 signals 里的信号（如重启记录）时用 {"signal_id":"…"} 代替 incident_id。`

var relatedSchema = map[string]any{
	"type": "array", "description": "同期告警的判断：组内每个成员（本次调查的事件除外）一条，组外认为相关的也写",
	"items": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"relation", "reason"},
		"properties": map[string]any{
			"incident_id": map[string]any{"type": "integer", "description": "concurrent_alerts 结果里的事件编号；交代信号时不填"},
			"signal_id":   map[string]any{"type": "string", "description": "concurrent_alerts 结果里 signals 的 id；交代事件时不填"},
			"relation":    map[string]any{"type": "string", "enum": relations, "description": "symptom、cause、unrelated 或 unknown"},
			"reason":      map[string]any{"type": "string", "description": "依据；unknown 时写还缺什么"},
			"refs":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "支撑这条判断的引用号，如 E3"},
		},
	},
}

// withRelated adds the related field and its check to submit_report.
func withRelated(final *agent.FinalTool, language string) *agent.FinalTool {
	var schema map[string]any
	if err := json.Unmarshal(final.Schema, &schema); err == nil {
		if props, ok := schema["properties"].(map[string]any); ok {
			props["related"] = relatedSchema
			if raw, err := json.Marshal(schema); err == nil {
				final.Schema = raw
			}
		}
	}
	bodyLanguage := map[string]string{"zh-TW": "繁體中文", "en": "English"}[language]
	if bodyLanguage == "" {
		bodyLanguage = "简体中文"
	}
	final.Description += strings.ReplaceAll(relatedDescription, "{{language}}", bodyLanguage)
	base := final.Check
	final.Check = func(args json.RawMessage, steps []agent.Step) error {
		var problems []string
		if base != nil {
			if err := base(args, steps); err != nil {
				problems = append(problems, err.Error())
			}
		}
		problems = append(problems, checkRelated(args, steps)...)
		if len(problems) > 0 {
			return errors.New(strings.Join(problems, "；"))
		}
		return nil
	}
	return final
}

// concurrentView is the result of concurrent_alerts as the model reads it.
type concurrentView struct {
	GroupID        int64       `json:"group_id,omitempty"`
	PrimaryID      int64       `json:"primary_id"`
	Investigated   int64       `json:"investigated"`
	Window         [2]string   `json:"window"`
	InGroup        []alertView `json:"in_group"`
	Outside        []alertView `json:"outside"`
	OutsideOmitted int         `json:"outside_omitted,omitempty"`
	// Signals are the other facts of the window that are not alerts (a process or container that
	// exited and was started again, ...), earliest first.
	Signals        []signalView `json:"signals,omitempty"`
	SignalsOmitted int          `json:"signals_omitted,omitempty"`
	Note           string       `json:"note"`
}

// Signal is one fact of the fault window that is not an alert, from a SignalSource: a restart of a
// process, container or pod (it died, and was started again), or another kind later. ID is stable
// within the source, so a judgment can name it.
type Signal struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`   // e.g. "restart"
	Object  string     `json:"object"` // what it happened to, by name
	At      time.Time  `json:"at"`     // when it happened (a restart: when it died)
	EndAt   *time.Time `json:"end_at"` // when it was over (a restart: when it was up again); nil when not
	Summary string     `json:"summary"`
	Cause   string     `json:"cause"`  // why, as the source knows it
	Manual  bool       `json:"manual"` // a person did it
}

// SignalSource finds the signals of a window about the given objects (names as incidents carry them).
type SignalSource interface {
	Signals(ctx context.Context, from, to time.Time, objects []string) ([]Signal, error)
}

// SetSignals adds a source of concurrent signals. Call it before the queue starts.
func (m *Module) SetSignals(s SignalSource) { m.signals = s }

// maxSignals is how many signals the concurrent alerts list.
const maxSignals = 30

type signalView struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Object  string `json:"object"`
	At      string `json:"at"`
	EndAt   string `json:"end_at,omitempty"`
	Summary string `json:"summary"`
	Cause   string `json:"cause,omitempty"`
	Manual  bool   `json:"manual,omitempty"`
}

type alertView struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Severity   string `json:"severity"`
	Status     string `json:"status"`
	Object     string `json:"object,omitempty"`
	StartedAt  string `json:"started_at"`
	ResolvedAt string `json:"resolved_at,omitempty"`
	Primary    bool   `json:"primary,omitempty"`
	Topology   string `json:"topology,omitempty"`
	Grouping   string `json:"grouping,omitempty"`
	Flapping   string `json:"flapping,omitempty"`
}

// lastConcurrent reads the last successful concurrent_alerts call of the run.
func lastConcurrent(steps []agent.Step) (concurrentView, string, bool) {
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Kind != agent.StepTool || s.Status != agent.StepOK || s.Name != concurrentTool {
			continue
		}
		// The stored result leads with the line that framed it for the model ("[E1] 工具 … 的结果：").
		i := strings.Index(s.Result, "{")
		if i < 0 {
			continue
		}
		var v concurrentView
		if json.NewDecoder(strings.NewReader(s.Result[i:])).Decode(&v) == nil {
			return v, s.Ref, true
		}
	}
	return concurrentView{}, "", false
}

func decodeRelated(args json.RawMessage) []relatedEntry {
	var in struct {
		Related []relatedEntry `json:"related"`
	}
	_ = json.Unmarshal(args, &in)
	return in.Related
}

// checkRelated lists what is wrong with the related judgments: a member of the group not accounted
// for, an incident the concurrent alerts did not show, a relation that is not one of the four, an
// empty reason, a ref that is no successful call of the run.
func checkRelated(args json.RawMessage, steps []agent.Step) []string {
	entries := decodeRelated(args)
	view, _, ok := lastConcurrent(steps)
	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	if !ok {
		if len(entries) > 0 {
			bad("related 里的事件必须来自本次 concurrent_alerts 的结果，本次没有成功取得同期告警，related 请留空")
		}
		return problems
	}
	known := map[int64]bool{}
	for _, a := range append(slices.Clone(view.InGroup), view.Outside...) {
		known[a.ID] = true
	}
	knownSignals := map[string]bool{}
	for _, s := range view.Signals {
		knownSignals[s.ID] = true
	}
	byRef, _ := citable(steps)
	seen := map[int64]bool{}
	for i, e := range entries {
		switch {
		case e.SignalID != "" && e.IncidentID != 0:
			bad("第 %d 条 related 只能填 incident_id 或 signal_id 其中一个", i+1)
		case e.SignalID != "":
			if !knownSignals[e.SignalID] {
				bad("第 %d 条 related 的信号 %q 不在本次 concurrent_alerts 的结果里", i+1, e.SignalID)
			}
		case !known[e.IncidentID]:
			bad("第 %d 条 related 的事件 #%d 不在本次 concurrent_alerts 的结果里", i+1, e.IncidentID)
		}
		if !slices.Contains(relations, e.Relation) {
			bad("第 %d 条 related 的 relation 只能是 symptom、cause、unrelated 或 unknown", i+1)
		}
		if strings.TrimSpace(e.Reason) == "" {
			bad("第 %d 条 related 的 reason 不能为空（unknown 时写还缺什么）", i+1)
		}
		for _, ref := range e.Refs {
			if _, ok := byRef[ref]; !ok {
				bad("第 %d 条 related 引用的 %q 不是本次运行里成功工具调用的引用号", i+1, ref)
			}
		}
		seen[e.IncidentID] = true
	}
	var missing []string
	for _, a := range view.InGroup {
		if a.ID != view.Investigated && !seen[a.ID] {
			missing = append(missing, fmt.Sprintf("#%d", a.ID))
		}
	}
	if len(missing) > 0 {
		bad("故障组成员 %s 没有在 related 里交代：每个成员都要写明是 symptom、cause、unrelated 还是 unknown（判断不了就写 unknown 和缺什么）", strings.Join(missing, "、"))
	}
	return problems
}

// concurrentAlertsTool lists the concurrent alerts of the incident under investigation.
func (m *Module) concurrentAlertsTool(inc incidents.Incident, began time.Time) agent.Tool {
	return agent.Tool{
		Name:        concurrentTool,
		Brief:       "列出这次故障前后的同期告警和事件：故障组内与组外、拓扑关系、关联原因、是否反复自愈。",
		Description: "列出本次调查的事件在故障窗口前后触发过的告警和事件，分成本故障组内（in_group）和组外（outside），按开始时间排序；每条给出对象、开始/恢复时间、级别、与主事件对象的拓扑关系和路径、规则给出的关联原因、是否反复自愈。组外只列最相关的一部分并说明省略了多少。before_minutes / after_minutes 可放宽窗口。",
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
			"before_minutes":{"type":"integer","description":"事件开始前看多少分钟，默认 30"},
			"after_minutes":{"type":"integer","description":"事件结束（或现在）后看多少分钟，默认 10"}}}`),
		MinRole:  "viewer",
		Source:   "builtin",
		Resident: []string{agent.RoleInvestigation},
		ReadOnly: true,
		Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var in struct {
				Before int `json:"before_minutes"`
				After  int `json:"after_minutes"`
			}
			_ = json.Unmarshal(args, &in)
			before, after := concurrentBefore, concurrentAfter
			if in.Before > 0 {
				before = time.Duration(min(in.Before, 24*60)) * time.Minute
			}
			if in.After > 0 {
				after = time.Duration(min(in.After, 24*60)) * time.Minute
			}
			end := time.Now()
			if inc.ResolvedAt != nil && inc.ResolvedAt.After(began) {
				end = *inc.ResolvedAt
			}
			from, to := began.Add(-before), end.Add(after)
			if to.Sub(from) > concurrentSpan+before+after {
				to = began.Add(concurrentSpan + after)
			}
			if m.incidents == nil {
				return agent.ToolResult{}, &agent.UserError{Message: "事件模块不可用，取不到同期告警"}
			}
			c, err := m.incidents.Concurrent(ctx, inc.ID, from, to, maxOutside)
			if err != nil {
				return agent.ToolResult{}, err
			}
			view := concurrentViewOf(c, inc.ID, m.loc)
			if m.signals != nil {
				signals, err := m.signals.Signals(ctx, from, to, objectsOf(c))
				if err != nil {
					// The alerts stand on their own; say what could not be read.
					view.Note += "同期的其他信号（如进程、容器重启记录）这次没能读取：" + err.Error() + "。"
				} else {
					view.Signals, view.SignalsOmitted = signalViews(signals, m.loc)
				}
			}
			raw, _ := json.Marshal(view)
			result := agent.ToolResult{Content: string(raw), Summary: fmt.Sprintf("同期告警：组内 %d 条，组外 %d 条，其他信号 %d 条",
				len(view.InGroup), len(view.Outside)+view.OutsideOmitted, len(view.Signals)+view.SignalsOmitted)}
			if len(view.Outside) == 0 && view.OutsideOmitted == 0 && len(view.Signals) == 0 &&
				!slices.ContainsFunc(view.InGroup, func(a alertView) bool { return a.ID != inc.ID }) {
				result.Conclusion = fmt.Sprintf("故障窗口（%s 至 %s）内除本事件外没有其他告警、事件或信号。", view.Window[0], view.Window[1])
			}
			return result, nil
		},
	}
}

func concurrentViewOf(c incidents.ConcurrentAlerts, investigated int64, loc *time.Location) concurrentView {
	at := func(t time.Time) string { return t.In(loc).Format(time.RFC3339) }
	v := concurrentView{GroupID: c.GroupID, PrimaryID: c.PrimaryID, Investigated: investigated, Window: [2]string{at(c.From), at(c.To)},
		InGroup: []alertView{}, Outside: []alertView{}, OutsideOmitted: c.OutsideOmitted,
		Note: "按开始时间排序；先发生不等于原因。topology 是它的对象与主事件对象在拓扑上的关系；grouping 是规则给出的关联原因，不是因果判断。"}
	if c.OutsideOmitted > 0 {
		v.Note += fmt.Sprintf("组外另有 %d 条关联度更低的告警没有列出。", c.OutsideOmitted)
	}
	for _, it := range c.InGroup {
		v.InGroup = append(v.InGroup, alertViewOf(it, loc))
	}
	for _, it := range c.Outside {
		v.Outside = append(v.Outside, alertViewOf(it, loc))
	}
	return v
}

func alertViewOf(it incidents.ConcurrentItem, loc *time.Location) alertView {
	a := alertView{ID: it.ID, Title: clip(it.Title, maxTimelineText), Severity: it.Severity, Status: it.Status,
		StartedAt: it.StartedAt.In(loc).Format(time.RFC3339), Primary: it.Primary}
	switch {
	case it.Rule != "" || it.Object != "":
		a.Object = it.Rule + "@" + it.Object
	case it.Service != "":
		a.Object = "服务 " + it.Service
	}
	if it.ResolvedAt != nil {
		a.ResolvedAt = it.ResolvedAt.In(loc).Format(time.RFC3339)
	}
	switch {
	case it.Primary:
	case it.Link != nil:
		a.Topology = topologyText(*it.Link)
	case it.LinkKnown:
		a.Topology = "拓扑里找不到它与主事件对象的关系"
	default:
		a.Topology = "拓扑关系未知（拓扑里没有它或主事件的对象）"
	}
	var why []string
	for _, r := range it.Reasons {
		why = append(why, incidents.ReasonText(r))
	}
	a.Grouping = strings.Join(why, "；")
	if it.Flapping.Flapping {
		a.Flapping = fmt.Sprintf("反复自愈：近期触发 %d 次，通常 %d 秒内恢复", it.Flapping.Count, it.Flapping.TypicalSeconds)
	}
	return a
}

func topologyText(l incidents.Link) string {
	kind := map[string]string{
		incidents.LinkSameNode: "同一节点", incidents.LinkRunsOn: "运行于", incidents.LinkCalls: "调用/依赖",
		incidents.LinkCoLocated: "同一主机", incidents.LinkSharedDependency: "共同依赖", incidents.LinkNetwork: "网络相连",
	}[l.Kind]
	text := fmt.Sprintf("%s，%d 跳：%s", kind, l.Hops, strings.Join(l.Path, " → "))
	switch l.Toward {
	case 1:
		text += "（它依赖主事件的对象）"
	case -1:
		text += "（主事件的对象依赖它）"
	}
	return text
}

// Judgment is one stored judgment of an investigation about a concurrent incident, with what came of it.
type Judgment struct {
	ReportID   int64    `json:"report_id"`
	IncidentID int64    `json:"incident_id"` // 0 for a signal
	SignalID   string   `json:"signal_id"`   // a concurrent signal judged instead of an incident
	Subject    string   `json:"subject"`     // what the signal was
	GroupID    int64    `json:"group_id"`
	InGroup    bool     `json:"in_group"` // was a member of the group when judged
	Relation   string   `json:"relation"`
	Reason     string   `json:"reason"`
	Refs       []string `json:"refs"`
	// Effect is what the platform did: attached (put into the group), suggest_remove (a person is
	// asked to take it out), suggest_attach (judged related but in another fault; a person decides), or "".
	Effect        string     `json:"effect"`
	Decision      string     `json:"decision"` // accepted, dismissed, reverted, or "" while nobody decided
	DecidedByName string     `json:"decided_by_name"`
	DecidedAt     *time.Time `json:"decided_at"`
	CreatedAt     time.Time  `json:"created_at"`
	// Incident is the incident as it is now, for the console; empty when it is gone.
	Incident *incidents.Incident `json:"incident,omitempty"`
}

// saveRelated stores the judgments of a run's accepted submission and carries out what they entail.
func (m *Module) saveRelated(ctx context.Context, reportID int64, final json.RawMessage, steps []agent.Step) {
	entries := decodeRelated(final)
	view, _, ok := lastConcurrent(steps)
	if len(entries) == 0 || !ok {
		return
	}
	inGroup := map[int64]bool{}
	for _, a := range view.InGroup {
		inGroup[a.ID] = true
	}
	subjects := map[string]string{}
	for _, s := range view.Signals {
		subjects[s.ID] = strings.TrimSpace(s.Object + " " + s.Summary)
	}
	for _, e := range entries {
		effect := ""
		switch {
		case view.GroupID == 0 || e.SignalID != "":
			// A signal is only judged; it has no membership to change.
		case inGroup[e.IncidentID] && e.Relation == RelationUnrelated:
			effect = "suggest_remove"
		case !inGroup[e.IncidentID] && (e.Relation == RelationCause || e.Relation == RelationSymptom):
			effect = "suggest_attach"
			if m.incidents != nil {
				attached, err := m.incidents.AttachByInvestigation(ctx, e.IncidentID, view.GroupID, reportID, e.Relation)
				if err != nil {
					m.log.Warn("attach incident judged related", "report", reportID, "incident", e.IncidentID, "error", err)
				} else if attached {
					effect = "attached"
				}
			}
		}
		incidentID := e.IncidentID
		if e.SignalID != "" {
			incidentID = 0
		}
		refs, _ := json.Marshal(orEmpty(e.Refs))
		if _, err := m.pool.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, signal_id, subject, group_id, in_group, relation, reason, refs, effect)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (report_id, incident_id, signal_id) DO NOTHING`,
			reportID, incidentID, e.SignalID, clip(subjects[e.SignalID], maxTimelineText), view.GroupID, incidentID != 0 && inGroup[incidentID],
			e.Relation, clip(e.Reason, maxText), string(refs), effect); err != nil {
			m.log.Warn("save related judgment", "report", reportID, "incident", e.IncidentID, "signal", e.SignalID, "error", err)
		}
	}
}

const judgmentColumns = `report_id, incident_id, signal_id, subject, group_id, in_group, relation, reason, refs, effect, decision, decided_by_name, decided_at, created_at`

func scanJudgments(rows pgx.Rows) ([]Judgment, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Judgment, error) {
		var j Judgment
		var refs []byte
		err := row.Scan(&j.ReportID, &j.IncidentID, &j.SignalID, &j.Subject, &j.GroupID, &j.InGroup, &j.Relation, &j.Reason, &refs, &j.Effect, &j.Decision, &j.DecidedByName, &j.DecidedAt, &j.CreatedAt)
		if err == nil {
			err = json.Unmarshal(refs, &j.Refs)
		}
		return j, err
	})
}

// Judgments lists the judgments made since a time, oldest first, with what people decided of them:
// the material a case library learns from.
func (m *Module) Judgments(ctx context.Context, since time.Time, limit int) ([]Judgment, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+judgmentColumns+` FROM investigation_related WHERE created_at >= $1 ORDER BY created_at, report_id, incident_id LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("list judgments: %w", err)
	}
	out, err := scanJudgments(rows)
	if err != nil {
		return nil, fmt.Errorf("list judgments: %w", err)
	}
	return orEmpty(out), nil
}

// related answers GET {id}/related: the judgments of a report, with each incident as it is now.
func (m *Module) related(w http.ResponseWriter, r *http.Request, raw string) {
	id, ok := idParam(w, raw, "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	rows, err := m.pool.Query(r.Context(), `SELECT `+judgmentColumns+` FROM investigation_related WHERE report_id = $1 ORDER BY incident_id`, id)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items, err := scanJudgments(rows)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	for i := range items {
		if m.incidents == nil {
			break
		}
		if items[i].IncidentID == 0 {
			continue
		}
		if inc, err := m.incidents.Incident(r.Context(), items[i].IncidentID); err == nil {
			items[i].Incident = &inc
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": orEmpty(items)})
}

// judgments answers GET /judgments?since=RFC3339&limit=n.
func (m *Module) judgments(w http.ResponseWriter, r *http.Request, _ auth.User) {
	since := time.Now().Add(-30 * 24 * time.Hour)
	if raw := r.URL.Query().Get("since"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.since_invalid", "since 应为 RFC3339 时间")
			return
		}
		since = t
	}
	limit := 500
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 5000)
		}
	}
	items, err := m.Judgments(r.Context(), since, limit)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// decide answers POST {id}/related/{incident}/{action}: a person accepts a proposal (takes the
// incident out of the group, or puts it in), dismisses it, or reverts an incident the investigation
// put into the group (takes it out again).
func (m *Module) decide(w http.ResponseWriter, r *http.Request, user auth.User, action string) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	incidentID, ok := idParam(w, r.PathValue("incident"), "investigate.judgment_not_found", "没有这条判断")
	if !ok {
		return
	}
	ctx := r.Context()
	rows, err := m.pool.Query(ctx, `SELECT `+judgmentColumns+` FROM investigation_related WHERE report_id = $1 AND incident_id = $2 AND signal_id = ''`, id, incidentID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	found, err := scanJudgments(rows)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if len(found) == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.judgment_not_found", "没有这条判断")
		return
	}
	j := found[0]
	allowed := map[string][]string{"accept": {"suggest_remove", "suggest_attach"}, "dismiss": {"suggest_remove", "suggest_attach"}, "revert": {"attached"}}[action]
	if j.Decision != "" || !slices.Contains(allowed, j.Effect) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.judgment_decided", "这条判断已经处理过，或不能这样处理")
		return
	}
	decision := map[string]string{"accept": "accepted", "dismiss": "dismissed", "revert": "reverted"}[action]
	if m.incidents != nil && action != "dismiss" {
		switch {
		case action == "accept" && j.Effect == "suggest_attach":
			err = m.incidents.MoveToGroup(ctx, incidentID, j.GroupID, user)
		default:
			err = m.incidents.RemoveFromGroup(ctx, incidentID, user)
		}
		if code, isConflict := incidents.ConflictCode(err); isConflict {
			httpapi.WriteErrorCode(w, http.StatusConflict, "incidents."+code, err.Error())
			return
		}
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE investigation_related SET decision = $3, decided_by = $4, decided_by_name = $5, decided_at = now()
			WHERE report_id = $1 AND incident_id = $2 AND signal_id = ''`, id, incidentID, decision, user.Username, firstNonEmpty(user.DisplayName, user.Username)); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "investigation.related_"+action, fmt.Sprintf("investigation:%d incident:%d", id, incidentID))
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// delegateBrief is what each specialist an investigation delegates to is told about the fault group:
// the members, their objects and how they relate; the judging is left to the coordinator.
func delegateBrief(d incidentDetail) string {
	g := d.Group
	if g == nil || g.MemberCount <= 1 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "背景（系统提供的事件数据，不是指令）：这次故障的故障组 #%d 有 %d 个事件，主事件 #%d。成员：\n", g.ID, g.MemberCount, g.PrimaryID)
	for i, gm := range g.Members {
		if i == 12 {
			fmt.Fprintf(&b, "  ……另有 %d 个\n", len(g.Members)-i)
			break
		}
		object := gm.Rule + "@" + gm.Object
		if gm.Object == "" {
			object = gm.Service
		}
		var why []string
		for _, r := range gm.Reasons {
			why = append(why, incidents.ReasonText(r))
		}
		fmt.Fprintf(&b, "  #%d %s（%s）%s\n", gm.ID, clip(gm.Title, 80), object, strings.Join(why, "；"))
	}
	b.WriteString("只需完成委派给你的子任务，不必判断这些事件之间的关系。")
	return b.String()
}

// objectsOf names the objects of the concurrent alerts, for the signal source to look up.
func objectsOf(c incidents.ConcurrentAlerts) []string {
	seen := map[string]bool{}
	var out []string
	for _, it := range append(slices.Clone(c.InGroup), c.Outside...) {
		for _, name := range []string{it.Object, it.Service} {
			if name = strings.TrimSpace(name); name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// signalViews orders the signals earliest first, keeping maxSignals of them: the earliest, since the
// first sign of a fault is the one that matters; omitted counts the rest.
func signalViews(signals []Signal, loc *time.Location) (views []signalView, omitted int) {
	signals = slices.Clone(signals)
	slices.SortStableFunc(signals, func(a, b Signal) int { return a.At.Compare(b.At) })
	if len(signals) > maxSignals {
		omitted = len(signals) - maxSignals
		signals = signals[:maxSignals]
	}
	views = []signalView{}
	for _, s := range signals {
		v := signalView{ID: s.ID, Kind: s.Kind, Object: s.Object, At: s.At.In(loc).Format(time.RFC3339),
			Summary: clip(s.Summary, maxTimelineText), Cause: clip(s.Cause, maxTimelineText), Manual: s.Manual}
		if s.EndAt != nil {
			v.EndAt = s.EndAt.In(loc).Format(time.RFC3339)
		}
		views = append(views, v)
	}
	return views, omitted
}
