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
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

// Fusion analysis: an investigation is shown every alert that fired around its fault (concurrent
// alerts, prefetched), and must say of each member of the fault group and every incident shown
// outside it whether it is a symptom of the same cause, the cause, unrelated, or cannot be told.
// Those judgments are stored with the report (investigation_related): one outside the group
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

// concurrentBudget is how many bytes of JSON the concurrent alerts may take: the engine cuts a
// result past its limit (16 KiB for investigations) and the model would see part of it.
const concurrentBudget = 12000

// concurrentRun keeps, for one investigation run, every concurrent_alerts result as the model was
// given it, and how often the related judgments were sent back.
type concurrentRun struct {
	mu       sync.Mutex
	calls    int              // concurrent_alerts calls begun; the first is the prefetch
	views    []concurrentView // the successful ones, in call order
	prefetch *concurrentView  // the prefetch's, when it succeeded
	rejected int              // submissions sent back for their related judgments
	injected []int64          // incidents passed to the run by system notes
	fallback json.RawMessage  // the latest submission, if it passed the base check and only omitted related judgments
}

func (r *concurrentRun) fallbackSubmission() json.RawMessage {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fallback
}

// begin counts a call and says whether it is the first (the prefetch).
func (r *concurrentRun) begin() (first bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.calls == 1
}

func (r *concurrentRun) add(v concurrentView, first bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.views = append(r.views, v)
	if first {
		r.prefetch = &v
	}
}

func (r *concurrentRun) inject(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Contains(r.injected, id) {
		r.injected = append(r.injected, id)
	}
}

// latest is the last view; ok is false when there was none (r may be nil).
func (r *concurrentRun) latest() (concurrentView, bool) {
	if r == nil {
		return concurrentView{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.views) == 0 {
		return concurrentView{}, false
	}
	return r.views[len(r.views)-1], true
}

// shown lists every incident and signal any view or system note showed: the ids a judgment may name.
func (r *concurrentRun) shown() (incidents map[int64]bool, signals map[string]bool) {
	incidents, signals = map[int64]bool{}, map[string]bool{}
	if r == nil {
		return incidents, signals
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.views {
		for _, a := range v.InGroup {
			incidents[a.ID] = true
		}
		for _, a := range v.Outside {
			incidents[a.ID] = true
		}
		for _, s := range v.Signals {
			signals[s.ID] = true
		}
	}
	for _, id := range r.injected {
		incidents[id] = true
	}
	return incidents, signals
}

// shownOutside lists incidents shown outside the group, excluding the latest view's members and
// incidents passed in system notes.
func (r *concurrentRun) shownOutside() map[int64]bool {
	outside := map[int64]bool{}
	if r == nil {
		return outside
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.views {
		for _, a := range v.Outside {
			outside[a.ID] = true
		}
	}
	if len(r.views) > 0 {
		for _, a := range r.views[len(r.views)-1].InGroup {
			delete(outside, a.ID)
		}
	}
	for _, id := range r.injected {
		delete(outside, id)
	}
	return outside
}

// prefetched says whether the prefetch showed the incident: what the model widened the window to
// see is never put into the group by itself.
func (r *concurrentRun) prefetched(id int64) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prefetch == nil {
		return false
	}
	return slices.ContainsFunc(r.prefetch.InGroup, func(a alertView) bool { return a.ID == id }) ||
		slices.ContainsFunc(r.prefetch.Outside, func(a alertView) bool { return a.ID == id })
}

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
- 展示过的组外告警也必须全部在 related 里交代：相关的逐条写 cause 或 symptom；无关或判断不了的可以逐条写，也可以按规则和对象归成几类，用 incident_ids 一条写完，关系写 unrelated 或 unknown，并写明依据或还缺什么，不能整块不提。组内你认为无关的，标 unrelated 并说明依据（系统不会自动移出，由人确认）。
- 同期告警结果里的 signals 是告警之外的事实信号（例如进程、容器、Pod 退出后被重新拉起的记录：挂掉与拉起时间、原因、是否人为）。进程确实退出过是事实，不要因为恢复得快就按反复自愈的抖动降权；但它在时间上靠前也不等于是根因，要用依赖关系和其他证据判断。与本次故障有关的信号也写进 related（用 signal_id）。
- 提交 submit_report 时在 related 里交代全部展示过的告警：故障组内除本次调查的事件外，每个成员都必须逐条写（判断不了就写 unknown 和缺什么），运行中系统补充的组内成员也要交代；组外的 cause、symptom 逐条写，unrelated、unknown 可以逐条或按规则和对象用 incident_ids 归并，说明依据或还缺什么。incident_id 和 incident_ids 只能取同期告警结果或系统补充说明里出现过的事件编号。`

// relatedEntry is one judgment in submit_report.
type relatedEntry struct {
	IncidentID  int64    `json:"incident_id"`
	IncidentIDs []int64  `json:"incident_ids"`
	SignalID    string   `json:"signal_id"` // instead of incident_id: a concurrent signal (a restart, ...)
	Relation    string   `json:"relation"`
	Reason      string   `json:"reason"`
	Refs        []string `json:"refs"`
	Item        int      `json:"-"` // the submitted entry's position, starting at one
	Batch       bool     `json:"-"` // expanded from incident_ids
}

const relatedDescription = `
- related：同期告警的判断，格式为 [{"incident_id":12,"relation":"symptom","reason":"…","refs":["E3"]}]。relation 取 symptom（同一根因的表现）、cause（起因）、unrelated（无关）或 unknown（判断不了，reason 写缺什么）；reason 用 {{language}} 写依据；refs 可选，是支撑这条判断的引用号。故障组内除本次调查的事件外每个成员都要逐条写，运行中系统补充的组内成员也要交代。展示过的组外告警也必须全部交代：cause、symptom 逐条写，unrelated、unknown 可以逐条写，也可以按规则和对象用 {"incident_ids":[12,13],"relation":"unknown","reason":"还缺什么"} 归并说明，不能整块省略。incident_id、incident_ids（整数数组）、signal_id 三选一；事件编号必须出现在本次 concurrent_alerts 的结果或系统补充说明里，incident_ids 只用于组外的 unrelated、unknown。交代 signals 里的信号（如重启记录）时用 {"signal_id":"…"}。`

var relatedSchema = map[string]any{
	"type": "array", "description": "同期告警的判断：组内每个成员（本次调查的事件除外）逐条写；展示过的组外告警全部交代，cause、symptom 逐条写，unrelated、unknown 可按规则和对象用 incident_ids 归并，说明依据或还缺什么",
	"items": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"relation", "reason"},
		"properties": map[string]any{
			"incident_id":  map[string]any{"type": "integer", "description": "concurrent_alerts 结果或系统补充说明里的事件编号；与 incident_ids、signal_id 三选一"},
			"incident_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "按规则和对象归为同类的组外事件编号，只用于 unrelated、unknown，说明依据或还缺什么；与 incident_id、signal_id 三选一"},
			"signal_id":    map[string]any{"type": "string", "description": "concurrent_alerts 结果里 signals 的 id；与 incident_id、incident_ids 三选一"},
			"relation":     map[string]any{"type": "string", "enum": relations, "description": "symptom、cause、unrelated 或 unknown"},
			"reason":       map[string]any{"type": "string", "description": "依据；unknown 时写还缺什么"},
			"refs":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "支撑这条判断的引用号，如 E3"},
		},
	},
}

// withRelated adds the related field and its check to submit_report.
func withRelated(final *agent.FinalTool, language string, run *concurrentRun) *agent.FinalTool {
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
		related, omissionsOnly := checkRelated(args, steps, run)
		if run != nil {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.fallback = nil
			if len(problems) == 0 && len(related) > 0 {
				if omissionsOnly {
					run.fallback = slices.Clone(args)
				}
				if run.rejected >= 3 {
					return nil
				}
				run.rejected++
			}
		}
		problems = append(problems, related...)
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
	InGroupOmitted int         `json:"in_group_omitted,omitempty"`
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
	Episode    int    `json:"episode,omitempty"`
	Primary    bool   `json:"primary,omitempty"`
	Topology   string `json:"topology,omitempty"`
	Grouping   string `json:"grouping,omitempty"`
	Flapping   string `json:"flapping,omitempty"`
}

func decodeRelated(args json.RawMessage) []relatedEntry {
	var in struct {
		Related []relatedEntry `json:"related"`
	}
	_ = json.Unmarshal(args, &in)
	out := make([]relatedEntry, 0, len(in.Related))
	for i, e := range in.Related {
		e.Item = i + 1
		if e.IncidentIDs != nil && (len(e.IncidentIDs) == 0 || e.SignalID != "" || e.IncidentID != 0) {
			// Kept whole to be sent back: an empty list, or one mixed with another field.
			e.IncidentID, e.Batch = 0, true
			out = append(out, e)
		} else if e.IncidentIDs != nil {
			for _, id := range e.IncidentIDs {
				entry := e
				entry.IncidentID, entry.Batch = id, true
				out = append(out, entry)
			}
		} else {
			out = append(out, e)
		}
	}
	return out
}

// checkRelated lists what is wrong with the related judgments: a member or shown outside incident
// not accounted for, an invalid batch, an incident the concurrent alerts did not show, a relation
// that is not one of the four, an empty reason, a ref that is no successful call of the run.
func checkRelated(args json.RawMessage, steps []agent.Step, run *concurrentRun) (problems []string, omissionsOnly bool) {
	entries := decodeRelated(args)
	view, ok := run.latest()
	known, knownSignals := run.shown()
	bad := func(format string, a ...any) {
		problem := fmt.Sprintf(format, a...)
		if !slices.Contains(problems, problem) {
			problems = append(problems, problem)
		}
	}
	if !ok && len(known) == 0 {
		if len(entries) > 0 {
			bad("related 里的事件必须来自本次 concurrent_alerts 的结果或系统补充说明，本次没有成功取得同期告警，也没有系统补充的成员，related 请留空")
		}
		return problems, false
	}
	byRef, _ := citable(steps)
	required := map[int64]bool{}
	for _, a := range view.InGroup {
		required[a.ID] = true
	}
	run.mu.Lock()
	for _, id := range run.injected {
		required[id] = true
	}
	run.mu.Unlock()
	seen := map[int64]bool{}
	seenSignals := map[string]bool{}
	for _, e := range entries {
		if e.Batch && e.IncidentID == 0 {
			bad("第 %d 条 related 的 incident_ids 不能为空，也不能和 incident_id、signal_id 同填", e.Item)
			continue
		}
		if e.Batch && (e.Relation != RelationUnrelated && e.Relation != RelationUnknown || required[e.IncidentID]) {
			bad("第 %d 条 related 用 incident_ids 归并的只能是组外的 unrelated 或 unknown；组内成员和 cause、symptom 要逐条写", e.Item)
		}
		switch {
		case e.SignalID != "" && e.IncidentID != 0:
			bad("第 %d 条 related 的 incident_id、incident_ids、signal_id 只能填其中一个", e.Item)
		case e.SignalID != "":
			if !knownSignals[e.SignalID] {
				bad("第 %d 条 related 的信号 %q 不在本次 concurrent_alerts 的结果里", e.Item, e.SignalID)
			}
		case !known[e.IncidentID]:
			bad("第 %d 条 related 的事件 #%d 不在本次 concurrent_alerts 的结果或系统补充说明里", e.Item, e.IncidentID)
		}
		if e.IncidentID != 0 {
			if e.IncidentID == view.Investigated {
				bad("第 %d 条 related 不要判断本次调查的事件自身", e.Item)
			}
			if seen[e.IncidentID] {
				bad("第 %d 条 related 的事件 #%d 重复出现", e.Item, e.IncidentID)
			}
			seen[e.IncidentID] = true
		}
		if e.SignalID != "" {
			if seenSignals[e.SignalID] {
				bad("第 %d 条 related 的信号 %q 重复出现", e.Item, e.SignalID)
			}
			seenSignals[e.SignalID] = true
		}
		if !slices.Contains(relations, e.Relation) {
			bad("第 %d 条 related 的 relation 只能是 symptom、cause、unrelated 或 unknown", e.Item)
		}
		if strings.TrimSpace(e.Reason) == "" {
			bad("第 %d 条 related 的 reason 不能为空（unknown 时写还缺什么）", e.Item)
		}
		for _, ref := range e.Refs {
			if _, ok := byRef[ref]; !ok {
				bad("第 %d 条 related 引用的 %q 不是本次运行里成功工具调用的引用号", e.Item, ref)
			}
		}
	}
	hasInvalidJudgment := len(problems) > 0
	var missing []string
	for id := range required {
		if id != view.Investigated && !seen[id] {
			missing = append(missing, fmt.Sprintf("#%d", id))
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		bad("故障组成员 %s 没有在 related 里交代：每个成员都要写明是 symptom、cause、unrelated 还是 unknown（判断不了就写 unknown 和缺什么）", strings.Join(missing, "、"))
	}
	var outside []int64
	for id := range run.shownOutside() {
		if id != view.Investigated && !seen[id] {
			outside = append(outside, id)
		}
	}
	if len(outside) > 0 {
		slices.Sort(outside)
		missing = nil
		for _, id := range outside[:min(len(outside), 20)] {
			missing = append(missing, fmt.Sprintf("#%d", id))
		}
		listed := strings.Join(missing, "、")
		if len(outside) > 20 {
			listed += fmt.Sprintf(" 等 %d 条", len(outside))
		}
		bad("组外同期告警 %s 没有在 related 里交代：可以逐条写，也可以用 incident_ids 把同一类（规则、对象相近）的归成一条，关系写 unrelated 或 unknown 并说明依据或还缺什么", listed)
	}
	return problems, !hasInvalidJudgment && len(problems) > 0
}

// concurrentAlertsTool lists the concurrent alerts of the incident under investigation.
func (m *Module) concurrentAlertsTool(inc incidents.Incident, began time.Time, run *concurrentRun) agent.Tool {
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
			first := run.begin()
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
			signalsRead := true
			if m.signals != nil {
				signals, err := m.signals.Signals(ctx, from, to, objectsOf(c))
				if err != nil {
					signalsRead = false
					// The alerts stand on their own; say what could not be read.
					view.Note += "同期的其他信号（如进程、容器重启记录）这次没能读取：" + err.Error() + "。"
				} else {
					view.Signals, view.SignalsOmitted = signalViews(signals, m.loc)
				}
			}
			scores := map[int64]int{}
			for _, it := range c.Outside {
				scores[it.ID] = it.Score
			}
			fitView(&view, scores)
			raw, _ := json.Marshal(view)
			run.add(view, first)
			result := agent.ToolResult{Content: string(raw), Summary: fmt.Sprintf("同期告警：组内 %d 条，组外 %d 条，其他信号 %d 条",
				len(view.InGroup)+view.InGroupOmitted, len(view.Outside)+view.OutsideOmitted, len(view.Signals)+view.SignalsOmitted)}
			if signalsRead && view.InGroupOmitted == 0 && len(view.Outside) == 0 && view.OutsideOmitted == 0 && len(view.Signals) == 0 &&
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

// fitView drops what least matters until the view fits concurrentBudget: incidents outside the group
// first, the least related first (lowest score, then furthest in time from the primary), then members
// of the group other than the primary and the investigated incident, furthest in time first; it
// counts what it dropped in OutsideOmitted and InGroupOmitted and says so in Note.
func fitView(v *concurrentView, scores map[int64]int) {
	anchor, _ := time.Parse(time.RFC3339, v.Window[0])
	for _, a := range v.InGroup {
		if a.ID == v.PrimaryID {
			anchor, _ = time.Parse(time.RFC3339, a.StartedAt)
			break
		}
	}
	distance := func(a alertView) time.Duration {
		at, _ := time.Parse(time.RFC3339, a.StartedAt)
		return at.Sub(anchor).Abs()
	}
	note := v.Note
	outside, inGroup := v.OutsideOmitted, v.InGroupOmitted
	for {
		v.Note = note
		if v.OutsideOmitted > outside || v.InGroupOmitted > inGroup {
			v.Note += fmt.Sprintf("为控制结果大小，另省略组外 %d 条、组内 %d 条；未列出的组内成员无需在 related 中交代。",
				v.OutsideOmitted-outside, v.InGroupOmitted-inGroup)
		}
		raw, _ := json.Marshal(v)
		if len(raw) <= concurrentBudget {
			return
		}
		if len(v.Outside) > 0 {
			last := 0
			for i, a := range v.Outside {
				b := v.Outside[last]
				if scores[a.ID] < scores[b.ID] || scores[a.ID] == scores[b.ID] && distance(a) > distance(b) {
					last = i
				}
			}
			v.Outside = slices.Delete(v.Outside, last, last+1)
			v.OutsideOmitted++
			continue
		}
		last := -1
		for i, a := range v.InGroup {
			if a.ID == v.PrimaryID || a.ID == v.Investigated {
				continue
			}
			if last < 0 || distance(a) > distance(v.InGroup[last]) {
				last = i
			}
		}
		if last < 0 {
			return
		}
		v.InGroup = slices.Delete(v.InGroup, last, last+1)
		v.InGroupOmitted++
	}
}

func alertViewOf(it incidents.ConcurrentItem, loc *time.Location) alertView {
	a := alertView{ID: it.ID, Title: clip(it.Title, 80), Severity: it.Severity, Status: it.Status,
		StartedAt: it.EpisodeStart.In(loc).Format(time.RFC3339), Primary: it.Primary}
	if it.Episodes > 1 {
		a.Episode = it.Episodes
	}
	switch {
	case it.Rule != "" || it.Object != "":
		a.Object = it.Rule + "@" + it.Object
	case it.Service != "":
		a.Object = "服务 " + it.Service
	}
	if it.EpisodeEnd != nil {
		a.ResolvedAt = it.EpisodeEnd.In(loc).Format(time.RFC3339)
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
	if l.Kind == incidents.LinkSameNode {
		return "同一节点：" + strings.Join(l.Path, " → ")
	}
	kind := map[string]string{
		incidents.LinkRunsOn: "运行于", incidents.LinkCalls: "调用/依赖",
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

const relatedNotAssessed = "本次调查未完成此项关系评估"

// saveRelated stores the submitted judgments, limiting group changes to suggestions when suggestOnly is set.
// In that case written lists the incidents whose submitted judgments were inserted.
func (m *Module) saveRelated(ctx context.Context, reportID int64, final json.RawMessage, steps []agent.Step, run *concurrentRun, suggestOnly bool) (unaccounted int, written []int64) {
	entries := decodeRelated(final)
	view, ok := run.latest()
	known, knownSignals := run.shown()
	if !ok && len(known) == 0 {
		return 0, nil
	}
	inGroup := map[int64]bool{}
	for _, a := range view.InGroup {
		inGroup[a.ID] = true
	}
	subjects := map[string]string{}
	run.mu.Lock()
	for _, id := range run.injected {
		inGroup[id] = true
	}
	for _, v := range run.views {
		for _, s := range v.Signals {
			subjects[s.ID] = strings.TrimSpace(s.Object + " " + s.Summary)
		}
	}
	run.mu.Unlock()
	byRef, _ := citable(steps)
	seen, seenSignals := map[int64]bool{}, map[string]bool{}
	valid := make([]relatedEntry, 0, len(entries))
	for _, e := range entries {
		if e.Batch && (e.IncidentID == 0 || e.Relation != RelationUnrelated && e.Relation != RelationUnknown || inGroup[e.IncidentID]) {
			continue
		}
		duplicate := e.IncidentID != 0 && seen[e.IncidentID] || e.SignalID != "" && seenSignals[e.SignalID]
		if duplicate || e.SignalID != "" && e.IncidentID != 0 {
			continue
		}
		if e.SignalID != "" {
			if !knownSignals[e.SignalID] {
				continue
			}
		} else {
			if !known[e.IncidentID] || e.IncidentID == view.Investigated {
				continue
			}
		}
		if !slices.Contains(relations, e.Relation) || strings.TrimSpace(e.Reason) == "" ||
			slices.ContainsFunc(e.Refs, func(ref string) bool {
				_, ok := byRef[ref]
				return !ok
			}) {
			continue
		}
		if e.IncidentID != 0 {
			seen[e.IncidentID] = true
		}
		if e.SignalID != "" {
			seenSignals[e.SignalID] = true
		}
		valid = append(valid, e)
	}
	missingMemberReason := "调查没有交代这个成员"
	if suggestOnly {
		missingMemberReason = relatedNotAssessed
	}
	for id := range inGroup {
		if id != view.Investigated && !seen[id] {
			valid = append(valid, relatedEntry{IncidentID: id, Relation: RelationUnknown, Reason: missingMemberReason})
			unaccounted++
		}
	}
	for id := range run.shownOutside() {
		if id != view.Investigated && !seen[id] {
			valid = append(valid, relatedEntry{IncidentID: id, Relation: RelationUnknown, Reason: relatedNotAssessed})
		}
	}
	for _, e := range valid {
		effect := ""
		var sourceGroup int64
		incidentID := e.IncidentID
		if e.SignalID != "" {
			incidentID = 0
		}
		refs, _ := json.Marshal(orEmpty(e.Refs))
		reason := clip(e.Reason, maxText)
		switch {
		case view.GroupID == 0 || e.SignalID != "":
			// A signal is only judged; it has no membership to change.
		case inGroup[e.IncidentID] && e.Relation == RelationUnrelated:
			effect = "suggest_remove"
		case !inGroup[e.IncidentID] && (e.Relation == RelationCause || e.Relation == RelationSymptom):
			effect = "suggest_attach"
			if m.incidents != nil {
				inc, incErr := m.incidents.Incident(ctx, e.IncidentID)
				sourceGroup = inc.GroupID
				if !suggestOnly && run.prefetched(e.IncidentID) {
					group, groupErr := m.incidents.GroupOf(ctx, view.Investigated)
					reports, reportsErr := groupReports(ctx, m.pool, 0, []int64{e.IncidentID})
					if incErr == nil && inc.Status != incidents.StatusClosed && groupErr == nil && group != nil && group.ID == view.GroupID &&
						reportsErr == nil && !slices.ContainsFunc(reports, func(r groupReport) bool { return r.Status == StatusInvestigating }) {
						_, err := m.incidents.AttachByInvestigation(ctx, e.IncidentID, view.GroupID, reportID, e.Relation, func(tx pgx.Tx, attached bool, fromGroup int64) error {
							if attached {
								effect = "attached"
								if err := auth.AuditDetailIn(ctx, tx, investigator.Username, "incident.group_attach_ai",
									fmt.Sprintf("incident:%d group:%d->%d", incidentID, fromGroup, view.GroupID),
									map[string]any{"report": reportID, "relation": e.Relation, "reason": reason}); err != nil {
									return err
								}
							}
							if _, err := tx.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, signal_id, subject, group_id, in_group, relation, reason, refs, effect, source_group)
								VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT (report_id, incident_id, signal_id) DO NOTHING`,
								reportID, incidentID, e.SignalID, clip(subjects[e.SignalID], maxTimelineText), view.GroupID, incidentID != 0 && inGroup[incidentID],
								e.Relation, reason, string(refs), effect, sourceGroup); err != nil {
								return fmt.Errorf("save related judgment: %w", err)
							}
							if attached {
								if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET status = 'skipped', reason_code = 'covered', reason = $2, finished_at = now()
									WHERE incident_id = $1 AND trigger IN ('auto', 'followup') AND status = 'queued'`,
									e.IncidentID, fmt.Sprintf("已并入故障组 #%d，由该组的调查覆盖", view.GroupID)); err != nil {
									return fmt.Errorf("skip covered investigation: %w", err)
								}
							}
							return nil
						})
						if err == nil {
							continue
						}
						m.log.Warn("attach incident judged related", "report", reportID, "incident", e.IncidentID, "error", err)
						effect = "suggest_attach"
					}
				}
			}
		}
		tag, err := m.pool.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, signal_id, subject, group_id, in_group, relation, reason, refs, effect, source_group)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT (report_id, incident_id, signal_id) DO NOTHING`,
			reportID, incidentID, e.SignalID, clip(subjects[e.SignalID], maxTimelineText), view.GroupID, incidentID != 0 && inGroup[incidentID],
			e.Relation, reason, string(refs), effect, sourceGroup)
		if err != nil {
			m.log.Warn("save related judgment", "report", reportID, "incident", e.IncidentID, "signal", e.SignalID, "error", err)
		} else if suggestOnly && tag.RowsAffected() > 0 && seen[incidentID] {
			written = append(written, incidentID)
		}
	}
	return unaccounted, written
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
	ctx := context.WithoutCancel(r.Context())
	allowed := map[string][]string{"accept": {"suggest_remove", "suggest_attach"}, "dismiss": {"suggest_remove", "suggest_attach"}, "revert": {"attached"}}[action]
	decision := map[string]string{"accept": "accepted", "dismiss": "dismissed", "revert": "reverted"}[action]
	errStale := errors.New("这条建议记录不全，已过时，请重新判断")
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var groupID, sourceGroup int64
		var effect string
		if err := tx.QueryRow(ctx, `SELECT group_id, source_group, effect FROM investigation_related
			WHERE report_id = $1 AND incident_id = $2 AND signal_id = '' AND decision = '' AND effect = ANY($3) FOR UPDATE`,
			id, incidentID, allowed).Scan(&groupID, &sourceGroup, &effect); err != nil {
			return err
		}
		if action == "accept" && effect == "suggest_attach" && sourceGroup == 0 {
			return errStale
		}
		if m.incidents != nil && action != "dismiss" {
			var err error
			switch {
			case action == "accept" && effect == "suggest_attach":
				err = m.incidents.MoveToGroupIn(ctx, tx, incidentID, groupID, sourceGroup, user)
			default:
				err = m.incidents.RemoveFromGroupIn(ctx, tx, incidentID, groupID, user)
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE investigation_related SET decision = $3, decided_by = $4, decided_by_name = $5, decided_at = now()
			WHERE report_id = $1 AND incident_id = $2 AND signal_id = ''`,
			id, incidentID, decision, user.Username, firstNonEmpty(user.DisplayName, user.Username)); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "investigation.related_"+action, fmt.Sprintf("investigation:%d incident:%d", id, incidentID))
	})
	if errors.Is(err, errStale) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.judgment_stale", err.Error())
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.judgment_decided", "这条判断已经处理过，或不能这样处理")
		return
	}
	if err != nil {
		if code, isConflict := incidents.ConflictCode(err); isConflict {
			httpapi.WriteErrorCode(w, http.StatusConflict, "incidents."+code, err.Error())
		} else if errors.Is(err, incidents.ErrNotFound) || errors.Is(err, incidents.ErrGroupNotFound) {
			httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.judgment_stale", "事件或故障组已不存在")
		} else {
			httpapi.Fail(m.log, w, r, err)
		}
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
