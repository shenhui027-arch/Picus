package investigate

import (
	"cmp"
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
	"picus/internal/textutil"
)

// Fusion analysis: an investigation is shown every alert that fired around its fault (concurrent
// alerts, prefetched), and must say of each member of the fault group and every incident shown
// outside it whether it is a symptom of the same cause, the cause, unrelated, or cannot be told.
// Those judgments are stored with the report (investigation_related): one outside the group
// judged related is put into the group only when the platform can check the relation (fusion's
// evidence between it and a member, or a cited observation naming both objects when known);
// otherwise it is proposed. One inside judged unrelated is proposed for removal. What people decide
// is kept, for the case library to learn from (Judgments).

const (
	concurrentTool = "concurrent_alerts"
	// The window of concurrent alerts: from concurrentBefore before the incident's episode began to
	// concurrentAfter after it ended (or now), at most concurrentSpan long.
	concurrentBefore = 30 * time.Minute
	concurrentAfter  = 10 * time.Minute
	concurrentSpan   = 3 * time.Hour
	// maxOutside bounds the outside details, keeping the most related.
	maxOutside = 30
)

// concurrentBudget is how many bytes of JSON the concurrent alerts may take: the engine cuts a
// result past its limit (16 KiB for investigations) and the model would see part of it.
const concurrentBudget = 12000

// concurrentRun keeps the window views shown in one investigation and how often the related
// judgments were sent back.
type concurrentRun struct {
	mu       sync.Mutex
	calls    int             // concurrent_alerts calls begun; the first is the prefetch
	views    []digestedView  // the successful window views
	prefetch *digestedView   // the prefetch's, when it succeeded
	rejected int             // submissions sent back for their related judgments
	injected []int64         // incidents passed to the run by system notes
	fallback json.RawMessage // the latest submission, if it passed the base check and only omitted related judgments
}

func (r *concurrentRun) fallbackSubmission() json.RawMessage {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fallback
}

// ConcurrentRecord keeps what concurrent_alerts showed a replayed run (an evaluation's), so that its
// related judgments are checked as a live run's are. Give it to Setup.Concurrent.
type ConcurrentRecord = concurrentRun

// Shown records a concurrent_alerts result a replay gave the model.
func (r *concurrentRun) Shown(content string) {
	if v, ok := parseConcurrentView(content); ok {
		r.add(v, r.begin())
	}
}

// begin counts a call and says whether it is the first (the prefetch).
func (r *concurrentRun) begin() (first bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.calls == 1
}

func (r *concurrentRun) add(v concurrentView, first bool) {
	view := digestView(v)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.views = append(r.views, view)
	if first {
		r.prefetch = &view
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
func (r *concurrentRun) latest() (digestedView, bool) {
	if r == nil {
		return digestedView{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.views) == 0 {
		return digestedView{}, false
	}
	return r.views[len(r.views)-1], true
}

// shown lists every incident any view or system note showed: the ids a judgment may name.
func (r *concurrentRun) shown() map[int64]bool {
	incidents := map[int64]bool{}
	if r == nil {
		return incidents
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
		for _, category := range v.Categories {
			for _, id := range category.members {
				incidents[id] = true
			}
		}
	}
	for _, id := range r.injected {
		incidents[id] = true
	}
	return incidents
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
		for _, category := range v.Categories {
			for _, id := range category.members {
				outside[id] = true
			}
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

// prefetched says whether the prefetch showed the incident in detail. Only these incidents can
// be put into the group automatically.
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
- 用户消息后附有系统预取的同期告警（concurrent_alerts）。明细分组内（in_group）和组外重点告警（outside），按开始时间排序，其余组外告警列在 outside_categories。明细有对象、开始/恢复时间、级别，以及已知的拓扑关系、归组依据和反复自愈情况。
- 调查中要明确回答：这些告警里哪些是同一个根因的表现（symptom），哪个最可能是起因（cause），哪些无关（unrelated，说明依据），哪些判断不了（unknown，写明还缺什么）。
- 时间上先发生不等于原因；规则归组只说明可能相关，不说明因果；拓扑上依赖关系的方向、指标和日志的先后才是依据。
- 标为反复自愈（flapping）的告警是环境里经常出现又很快恢复的抖动，默认不当作根因或前置信号，除非本次有独立证据表明它这次不同。
- 提交 submit_report 时，在 related 里逐条交代组内成员（除本次调查的事件外），包括系统补充的成员。组内无关的写 unrelated 和依据，人工确认是否移出。
- 组外告警也要全部交代。cause、symptom 逐条写；unrelated、unknown 优先用最新 outside_categories 的 category 键整类交代，也可用 incident_ids 归并或逐条写。写明依据或还缺什么，事件编号须来自同期告警结果或系统补充说明。`

// relatedEntry is one judgment in submit_report.
type relatedEntry struct {
	IncidentID  int64    `json:"incident_id"`
	IncidentIDs []int64  `json:"incident_ids"`
	Category    string   `json:"category"` // the key of an outside category of the latest view (categoryView.Key)
	Relation    string   `json:"relation"`
	Reason      string   `json:"reason"`
	ReasonCode  string   `json:"-"` // set by the platform for a missing judgment
	Refs        []string `json:"refs"`
	Item        int      `json:"-"` // the submitted entry's position, starting at one
	Batch       bool     `json:"-"` // expanded from incident_ids or category

	categorySet bool
}

const relatedDescription = `
- related：逐条交代组内成员（本次调查的事件除外），包括系统补充的成员，并交代所有展示过的组外告警。relation 取 symptom（同一根因的表现）、cause（起因）、unrelated（无关）或 unknown（判断不了）。reason 用 {{language}} 写依据或还缺什么，refs 可填支撑判断的引用号。incident_id、incident_ids、category 三选一。组外 unrelated、unknown 优先用 {"category":"C2","relation":"unknown","reason":"还缺什么"} 整类交代，也可用 incident_ids 归并或逐条写。category 取最新 outside_categories 的键，事件编号取同期告警结果或系统补充说明。`

var relatedSchema = map[string]any{
	"type": "array", "description": "组内每个成员（本次调查的事件除外）逐条写；组外全部交代，cause、symptom 逐条写，unrelated、unknown 优先用 category 整类交代，也可用 incident_ids 归并",
	"items": map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"relation", "reason"},
		"properties": map[string]any{
			"incident_id":  map[string]any{"type": "integer", "description": "同期告警结果或系统补充说明里的事件编号；与 incident_ids、category 三选一"},
			"incident_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "同类组外事件编号，只用于 unrelated 或 unknown；与 incident_id、category 三选一"},
			"category":     map[string]any{"type": "string", "description": "同期告警结果 outside_categories 里的类别键，整类判断为 unrelated 或 unknown；与 incident_id、incident_ids 三选一"},
			"relation":     map[string]any{"type": "string", "enum": relations, "description": "symptom、cause、unrelated 或 unknown"},
			"reason":       map[string]any{"type": "string", "description": "依据；unknown 时写还缺什么"},
			"refs":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "支撑这条判断的引用号，如 E3"},
		},
	},
}

func withRelatedSchema(raw json.RawMessage) json.RawMessage {
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err == nil {
		if props, ok := schema["properties"].(map[string]any); ok {
			props["related"] = relatedSchema
			if augmented, err := json.Marshal(schema); err == nil {
				return augmented
			}
		}
	}
	return raw
}

// withRelated adds the related field and its check to submit_report.
func withRelated(final *agent.FinalTool, language string, run *concurrentRun) *agent.FinalTool {
	final.Schema = withRelatedSchema(final.Schema)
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

// concurrentView is the full window result of concurrent_alerts.
type concurrentView struct {
	GroupID        int64       `json:"group_id,omitempty"`
	PrimaryID      int64       `json:"primary_id"`
	Investigated   int64       `json:"investigated"`
	Window         [2]string   `json:"window"`
	InGroup        []alertView `json:"in_group"`
	Outside        []alertView `json:"outside"`
	InGroupOmitted int         `json:"in_group_omitted,omitempty"`

	// OutsideCategories sum up the incidents outside the group not listed in detail.
	OutsideCategories []incidents.ConcurrentCategory `json:"outside_categories,omitempty"`
	Note              string                         `json:"note"`
}

// categoryView is an outside category as the model reads it (digestView): what its incidents share,
// how many, when, and the key a judgment of the whole category names. Its members are not listed.
type categoryView struct {
	Key string `json:"key"` // "C1", "C2", ... in the order of the view
	incidents.Category
	Severity string    `json:"severity"`
	Count    int       `json:"count"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`

	members []int64
}

// maxOutsideShown is how many outside incidents digestView keeps in detail.
const maxOutsideShown = 8

// digestView is what the model reads of a concurrent alerts view, in place of the view itself: the
// group as it is; of the outside incidents the maxOutsideShown most related in detail (with a
// topology relation first, then with grouping reasons, then nearest in time to the primary's start),
// the rest folded into their categories (incidents.Fold) and every category given as a categoryView
// with its key; topology text that says the relation is unknown is left out of every alertView. The
// note says categories are judged with related.category. The run keeps the digest (concurrentRun.add,
// Shown), so the keys and the details checked are those the model read.
func digestView(v concurrentView) digestedView {
	d := digestedView{
		GroupID:        v.GroupID,
		PrimaryID:      v.PrimaryID,
		Investigated:   v.Investigated,
		Window:         v.Window,
		InGroup:        slices.Clone(v.InGroup),
		Outside:        slices.Clone(v.Outside),
		InGroupOmitted: v.InGroupOmitted,
		Note:           v.Note,
	}
	topology := func(text string) string {
		switch text {
		case "拓扑里找不到它与主事件对象的关系", "拓扑关系未知（拓扑里没有它或主事件的对象）":
			return ""
		}
		return text
	}
	cats := slices.Clone(v.OutsideCategories)
	if len(d.Outside) > maxOutsideShown {
		for i := range cats {
			cats[i].IncidentIDs = slices.Clip(cats[i].IncidentIDs)
		}
		started := func(a alertView) time.Time {
			at, _ := time.Parse(time.RFC3339, a.StartedAt)
			return at
		}
		anchor, _ := time.Parse(time.RFC3339, v.Window[0])
		for _, a := range d.InGroup {
			if a.ID == d.PrimaryID {
				anchor = started(a)
				break
			}
		}
		rank := func(a alertView) int {
			priority := 0
			if topology(a.Topology) != "" {
				priority += 2
			}
			if a.Grouping != "" {
				priority++
			}
			return priority
		}
		slices.SortStableFunc(d.Outside, func(a, b alertView) int {
			if ar, br := rank(a), rank(b); ar != br {
				return cmp.Compare(br, ar)
			}
			return cmp.Compare(started(a).Sub(anchor).Abs(), started(b).Sub(anchor).Abs())
		})
		for _, a := range d.Outside[maxOutsideShown:] {
			category := a.item.Category
			if a.Category != nil {
				category = *a.Category
			} else if a.item.ID == 0 {
				// Older recordings only have the display object and title.
				rule, object, ok := strings.Cut(a.Object, "@")
				if !ok || rule == "" {
					rule = a.Title
				}
				if !ok {
					object = a.Object
				}
				category = incidents.Category{Rule: rule, Scope: object}
			}
			cats = incidents.Fold(cats, incidents.ConcurrentItem{
				Incident:     incidents.Incident{ID: a.ID, Severity: a.Severity},
				EpisodeStart: started(a),
				Category:     category,
			})
		}
		clear(d.Outside[maxOutsideShown:])
		d.Outside = d.Outside[:maxOutsideShown]
		slices.SortStableFunc(d.Outside, func(a, b alertView) int {
			return cmp.Or(started(a).Compare(started(b)), cmp.Compare(a.ID, b.ID))
		})
	}
	for _, list := range [][]alertView{d.InGroup, d.Outside} {
		for i := range list {
			list[i].Topology = topology(list[i].Topology)
			list[i].Category = nil
			list[i].item = incidents.ConcurrentItem{}
		}
	}
	for i, c := range cats {
		d.Categories = append(d.Categories, categoryView{
			Key:      "C" + strconv.Itoa(i+1),
			Category: c.Category,
			Severity: c.Severity,
			Count:    c.Count,
			From:     c.From,
			To:       c.To,
			members:  c.IncidentIDs,
		})
	}
	if len(d.Categories) > 0 {
		d.Note += "组外其余告警按类列在 outside_categories，每类有 key。无关或判断不了的可用 related 的 category 整类交代，后端会展开；要看该类明细，用 concurrent_alerts 的 category 参数。"
	}
	return d
}

// digestedView is the concurrent alerts view as the model reads it.
type digestedView struct {
	GroupID        int64          `json:"group_id,omitempty"`
	PrimaryID      int64          `json:"primary_id"`
	Investigated   int64          `json:"investigated"`
	Window         [2]string      `json:"window"`
	InGroup        []alertView    `json:"in_group"`
	Outside        []alertView    `json:"outside"`
	InGroupOmitted int            `json:"in_group_omitted,omitempty"`
	Categories     []categoryView `json:"outside_categories,omitempty"`
	Note           string         `json:"note"`
}

// parseConcurrentView accepts window results, leaving category lookups as they are.
func parseConcurrentView(content string) (concurrentView, bool) {
	var v concurrentView
	err := json.Unmarshal([]byte(content), &v)
	return v, err == nil && v.Investigated != 0
}

// DigestConcurrent is the agent.Tool.Digest of concurrent_alerts: the JSON of digestView of the view
// the content holds. A replay gives it to the tool it answers from a recording.
func DigestConcurrent(content string) (short, conclusion string, ok bool) {
	v, ok := parseConcurrentView(content)
	if !ok {
		return "", "", false
	}
	raw, err := json.Marshal(digestView(v))
	return string(raw), "", err == nil
}

// RelatedIDs lists the incidents final judges with a relation and a reason, a category judged as a
// whole counting for each of its members (decodeRelated), for an evaluation that scores coverage.
func RelatedIDs(final json.RawMessage, run *ConcurrentRecord) []int64 {
	var ids []int64
	for _, e := range decodeRelated(final, run) {
		if e.IncidentID != 0 && e.Relation != "" && strings.TrimSpace(e.Reason) != "" {
			ids = append(ids, e.IncidentID)
		}
	}
	return ids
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

	Category *incidents.Category `json:"category,omitempty"` // outside detail's folding key for replay

	item incidents.ConcurrentItem // folded into its category when the view is cut
}

// decodeRelated expands a batch into one entry per incident. An invalid batch is kept with
// IncidentID 0 and Batch set, so checkRelated can report the original entry. run may be nil.
func decodeRelated(args json.RawMessage, run *concurrentRun) []relatedEntry {
	var in struct {
		Related []struct {
			relatedEntry
			IncidentID *int64  `json:"incident_id"`
			Category   *string `json:"category"`
		} `json:"related"`
	}
	_ = json.Unmarshal(args, &in)
	view, _ := run.latest()
	out := make([]relatedEntry, 0, len(in.Related))
	for i, raw := range in.Related {
		e := raw.relatedEntry
		e.Item = i + 1
		if raw.IncidentID != nil {
			e.IncidentID = *raw.IncidentID
		}
		ids := e.IncidentIDs
		switch {
		case raw.Category != nil:
			e.Category = *raw.Category
			e.categorySet = true
			ids = nil
			if raw.IncidentID == nil && e.IncidentIDs == nil {
				if i := slices.IndexFunc(view.Categories, func(c categoryView) bool { return c.Key == e.Category }); i >= 0 {
					ids = view.Categories[i].members
				}
			}
		case e.IncidentIDs == nil:
			out = append(out, e)
			continue
		case raw.IncidentID != nil:
			ids = nil
		}
		if len(ids) == 0 {
			e.IncidentID, e.Batch = 0, true
			out = append(out, e)
			continue
		}
		for _, id := range ids {
			entry := e
			entry.IncidentID, entry.Batch = id, true
			out = append(out, entry)
		}
	}
	return out
}

// checkRelated lists what is wrong with the related judgments: a member or shown outside incident
// not accounted for, an invalid batch, an incident the concurrent alerts did not show, a relation
// that is not one of the four, an empty reason, a ref that is no successful call of the run.
func checkRelated(args json.RawMessage, steps []agent.Step, run *concurrentRun) (problems []string, omissionsOnly bool) {
	entries := decodeRelated(args, run)
	view, ok := run.latest()
	known := run.shown()
	bad := func(format string, a ...any) {
		problem := fmt.Sprintf(format, a...)
		if !slices.Contains(problems, problem) {
			problems = append(problems, problem)
		}
	}
	byRef, _ := citable(steps)
	required := map[int64]bool{}
	for _, a := range view.InGroup {
		required[a.ID] = true
	}
	if run != nil {
		run.mu.Lock()
		for _, id := range run.injected {
			required[id] = true
		}
		run.mu.Unlock()
	}
	seen := map[int64]bool{}
	for _, e := range entries {
		if e.categorySet && e.IncidentID == 0 {
			bad("第 %d 条 related 的 category %q 不是本次同期告警结果里的类别键（或不能与 incident_id、incident_ids 同填）", e.Item, e.Category)
			continue
		}
		if !ok && len(known) == 0 {
			bad("related 里的事件必须来自本次 concurrent_alerts 的结果或系统补充说明，本次没有成功取得同期告警，也没有系统补充的成员，related 请留空")
			continue
		}
		if e.Batch && e.IncidentID == 0 {
			bad("第 %d 条 related 的 incident_ids 不能为空，也不能和 incident_id 同填", e.Item)
			continue
		}
		if e.Batch && (e.Relation != RelationUnrelated && e.Relation != RelationUnknown || required[e.IncidentID]) {
			field := "incident_ids"
			if e.categorySet {
				field = "category"
			}
			bad("第 %d 条 related 用 %s 归并的只能是组外的 unrelated 或 unknown；组内成员和 cause、symptom 要逐条写", e.Item, field)
		}
		if !known[e.IncidentID] {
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
		bad("组外同期告警 %s 没有在 related 里交代：可以用 category 整类交代，也可用 incident_ids 归并或逐条写。整类判断写 unrelated 或 unknown 并说明依据或还缺什么", listed)
	}
	return problems, !hasInvalidJudgment && len(problems) > 0
}

// concurrentAlertsTool lists the concurrent alerts of the incident under investigation.
func (m *Module) concurrentAlertsTool(inc incidents.Incident, began time.Time, run *concurrentRun, base *followupBase) agent.Tool {
	return agent.Tool{
		Name:        concurrentTool,
		Brief:       "列出这次故障前后的同期告警和事件：故障组内与组外、拓扑关系、关联原因、是否反复自愈。",
		Description: "列出故障窗口内的同期告警，明细分组内（in_group）和组外（outside），按开始时间排序。其余组外告警按类列在 outside_categories。传 category（如 C2）查看最近结果中该类的明细，沿用原窗口；before_minutes / after_minutes 可放宽窗口。",
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
			"before_minutes":{"type":"integer","description":"事件开始前看多少分钟，默认 30"},
			"after_minutes":{"type":"integer","description":"事件结束（或现在）后看多少分钟，默认 10"},
			"category":{"type":"string","description":"最近一次同期告警结果的类别键，如 C2；沿用该次窗口"}}}`),
		MinRole:  "viewer",
		Source:   "builtin",
		Resident: []string{agent.RoleInvestigation},
		ReadOnly: false, // Category keys make these calls order-dependent.
		Digest:   DigestConcurrent,
		Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var in struct {
				Before   int     `json:"before_minutes"`
				After    int     `json:"after_minutes"`
				Category *string `json:"category"`
			}
			_ = json.Unmarshal(args, &in)
			if m.incidents == nil {
				return agent.ToolResult{}, &agent.UserError{Message: "事件模块不可用，取不到同期告警"}
			}
			if in.Category != nil {
				return m.concurrentCategory(ctx, inc.ID, run, *in.Category)
			}
			first := run.begin()
			if base != nil && !first {
				return agent.ToolResult{}, &agent.UserError{Message: "补记请使用已经取得的组内告警"}
			}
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
			c, err := m.incidents.Concurrent(ctx, inc.ID, from, to, maxOutside)
			if err != nil {
				return agent.ToolResult{}, err
			}
			view := concurrentViewOf(c, inc.ID, m.loc)
			if base != nil {
				view.InGroup = slices.DeleteFunc(view.InGroup, func(a alertView) bool {
					return a.ID != inc.ID && slices.Contains(base.Covered, a.ID)
				})
				// This supplement adjudicates the new members of this group. The previous report
				// keeps its review of outside alerts, which otherwise has to be performed again.
				view.Outside, view.OutsideCategories = []alertView{}, nil
				view.Note = "本次补记只列未覆盖的组内告警。归组只说明可能相关，须核对对象、时间和证据。"
			}
			outside := len(view.Outside)
			for _, category := range view.OutsideCategories {
				outside += category.Count
			}
			raw, _ := json.Marshal(view)
			run.add(view, first)
			result := agent.ToolResult{Content: string(raw), Summary: fmt.Sprintf("同期告警：组内 %d 条，组外 %d 条",
				len(view.InGroup)+view.InGroupOmitted, outside)}
			if base == nil && view.InGroupOmitted == 0 && outside == 0 &&
				!slices.ContainsFunc(view.InGroup, func(a alertView) bool { return a.ID != inc.ID }) {
				result.Conclusion = fmt.Sprintf("故障窗口（%s 至 %s）内除本事件外没有其他告警或事件。", view.Window[0], view.Window[1])
			}
			return result, nil
		},
	}
}

func (m *Module) concurrentCategory(ctx context.Context, incidentID int64, run *concurrentRun, key string) (agent.ToolResult, error) {
	view, _ := run.latest()
	i := slices.IndexFunc(view.Categories, func(c categoryView) bool { return c.Key == key })
	if i < 0 {
		return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("%q 不是最近一次同期告警结果里的类别键", key)}
	}
	members := view.Categories[i].members
	from, _ := time.Parse(time.RFC3339, view.Window[0])
	to, _ := time.Parse(time.RFC3339, view.Window[1])
	// Concurrent itself reads at most 2000 outside incidents. Keep them all to filter by ID.
	c, err := m.incidents.Concurrent(ctx, incidentID, from, to, 2000)
	if err != nil {
		return agent.ToolResult{}, err
	}
	items := make([]alertView, 0, len(members))
	for _, list := range [][]incidents.ConcurrentItem{c.InGroup, c.Outside} {
		for _, it := range list {
			if slices.Contains(members, it.ID) {
				items = append(items, alertViewOf(it, m.loc))
			}
		}
	}
	raw, _ := json.Marshal(struct {
		Category string      `json:"category"`
		Items    []alertView `json:"items"`
	}{Category: key, Items: items})
	return agent.ToolResult{Content: string(raw), Summary: fmt.Sprintf("同期告警类别 %s：%d 条", key, len(items))}, nil
}

func concurrentViewOf(c incidents.ConcurrentAlerts, investigated int64, loc *time.Location) concurrentView {
	at := func(t time.Time) string { return t.In(loc).Format(time.RFC3339) }
	v := concurrentView{GroupID: c.GroupID, PrimaryID: c.PrimaryID, Investigated: investigated, Window: [2]string{at(c.From), at(c.To)},
		InGroup: []alertView{}, Outside: []alertView{},
		Note: "按开始时间排序；先发生不等于原因。topology 是它的对象与主事件对象在拓扑上的关系；grouping 是规则给出的关联原因，不是因果判断。"}
	for _, it := range c.InGroup {
		v.InGroup = append(v.InGroup, alertViewOf(it, loc))
	}
	scores := make(map[int64]int, len(c.Outside))
	for _, it := range c.Outside {
		a := alertViewOf(it, loc)
		a.Category = &it.Category
		v.Outside = append(v.Outside, a)
		scores[it.ID] = it.Score
	}
	for _, category := range c.OutsideCategories {
		category.From, category.To = category.From.In(loc), category.To.In(loc)
		v.OutsideCategories = append(v.OutsideCategories, category)
	}
	fitView(&v, scores)
	return v
}

// fitView folds the least related outside details into categories, then drops the furthest group
// members other than the primary and the investigated incident. It keeps every category.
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
	categorized := 0
	for _, category := range v.OutsideCategories {
		categorized += category.Count
	}
	for {
		v.Note = note
		if categorized > 0 {
			v.Note += fmt.Sprintf("组外另有 %d 条告警已按类归并列出。", categorized)
		}
		if v.InGroupOmitted > 0 {
			v.Note += fmt.Sprintf("为控制结果大小，另省略组内 %d 条；未列出的组内成员无需在 related 中交代。", v.InGroupOmitted)
		}
		raw, _ := json.Marshal(v)
		if len(raw) <= concurrentBudget {
			break
		}
		if len(v.Outside) > 0 {
			last := 0
			for i, a := range v.Outside {
				b := v.Outside[last]
				if scores[a.ID] < scores[b.ID] || scores[a.ID] == scores[b.ID] && distance(a) > distance(b) {
					last = i
				}
			}
			v.OutsideCategories = incidents.Fold(v.OutsideCategories, v.Outside[last].item)
			v.Outside = slices.Delete(v.Outside, last, last+1)
			categorized++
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
			break
		}
		v.InGroup = slices.Delete(v.InGroup, last, last+1)
		v.InGroupOmitted++
	}
}

func alertViewOf(it incidents.ConcurrentItem, loc *time.Location) alertView {
	a := alertView{ID: it.ID, Title: textutil.ClipRunes(it.Title, 80), Severity: it.Severity, Status: it.Status,
		StartedAt: it.EpisodeStart.In(loc).Format(time.RFC3339), Primary: it.Primary,
		item: it}
	a.item.EpisodeStart = it.EpisodeStart.In(loc)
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
	IncidentID int64    `json:"incident_id"`
	GroupID    int64    `json:"group_id"`
	InGroup    bool     `json:"in_group"` // was a member of the group when judged
	Relation   string   `json:"relation"`
	Reason     string   `json:"reason"`
	ReasonCode string   `json:"reason_code,omitempty"`
	Refs       []string `json:"refs"`
	// Effect is what the platform did: attached (put into the group), suggest_remove (a person is
	// asked to take it out), suggest_attach (judged related but in another fault; a person decides), or "".
	// suggest_attach also covers judgments of a relation without checkable evidence.
	Effect        string     `json:"effect"`
	Decision      string     `json:"decision"` // accepted, dismissed, reverted, or "" while nobody decided
	DecidedByName string     `json:"decided_by_name"`
	DecidedAt     *time.Time `json:"decided_at"`
	CreatedAt     time.Time  `json:"created_at"`
	// Incident is the incident as it is now, for the console; empty when it is gone.
	Incident *incidents.Incident `json:"incident,omitempty"`
}

// observedEvidence is the evidence an investigation observed for judging other related to the incident
// it investigates (investigated): the first of refs that cites a successful call of the run which, traced
// to the call that produced it (origin), observed the system (observes) and recorded targets for both
// incidents' objects (only other's, when investigated names none). A target with a conflicting known
// scope cannot corroborate that incident. With no corroboration the judgment stays a suggestion.
func observedEvidence(refs []string, byRef map[string]agent.Step, other, investigated incidents.Incident) *incidents.Reason {
	otherNames := incidents.ExactObjectNames(other.Labels, other.Object)
	if len(otherNames) == 0 {
		return nil
	}
	investigatedNames := incidents.ExactObjectNames(investigated.Labels, investigated.Object)
	for _, ref := range refs {
		step, ok := byRef[ref]
		if !ok {
			continue
		}
		source, ok := origin(step, byRef)
		if !ok || !observes(source) {
			continue
		}
		if observedInScope(source, other.Labels, otherNames) &&
			(len(investigatedNames) == 0 || observedInScope(source, investigated.Labels, investigatedNames)) {
			return &incidents.Reason{Code: incidents.EvidenceObserved, Params: map[string]any{"ref": ref, "tool": source.Name}}
		}
	}
	return nil
}

func observedInScope(source agent.Step, labels map[string]string, names []string) bool {
	source.Targets = slices.DeleteFunc(slices.Clone(source.Targets), func(target agent.Target) bool {
		for label, value := range target.Labels {
			if !incidents.IsScopeLabel(label) {
				continue
			}
			observed, expected := strings.TrimSpace(value), strings.TrimSpace(labels[label])
			if observed != "" && expected != "" && observed != expected {
				return true
			}
		}
		return false
	})
	return slices.ContainsFunc(observedNames(source), func(name string) bool { return slices.Contains(names, name) })
}

// saveRelated stores the submitted judgments. An outside incident judged related is attached only
// with fusion evidence to a member or a cited observation naming both objects when known. It is
// proposed otherwise, and suggestOnly limits all group changes to suggestions.
// In that case written lists the incidents whose submitted judgments were inserted.
func (m *Module) saveRelated(ctx context.Context, reportID int64, final json.RawMessage, steps []agent.Step, run *concurrentRun, suggestOnly bool) (unaccounted, unaccountedOutside int, written []int64) {
	entries := decodeRelated(final, run)
	view, ok := run.latest()
	known := run.shown()
	if !ok && len(known) == 0 {
		return 0, 0, nil
	}
	inGroup := map[int64]bool{}
	for _, a := range view.InGroup {
		inGroup[a.ID] = true
	}
	run.mu.Lock()
	for _, id := range run.injected {
		inGroup[id] = true
	}
	run.mu.Unlock()
	byRef, _ := citable(steps)
	seen := map[int64]bool{}
	valid := make([]relatedEntry, 0, len(entries))
	for _, e := range entries {
		if e.Batch && (e.IncidentID == 0 || e.Relation != RelationUnrelated && e.Relation != RelationUnknown || inGroup[e.IncidentID]) {
			continue
		}
		if seen[e.IncidentID] || !known[e.IncidentID] || e.IncidentID == view.Investigated {
			continue
		}
		if !slices.Contains(relations, e.Relation) || strings.TrimSpace(e.Reason) == "" ||
			slices.ContainsFunc(e.Refs, func(ref string) bool {
				_, ok := byRef[ref]
				return !ok
			}) {
			continue
		}
		seen[e.IncidentID] = true
		valid = append(valid, e)
	}
	missingMemberReasonCode := "not_accounted"
	if suggestOnly {
		missingMemberReasonCode = "not_assessed"
	}
	for id := range inGroup {
		if id != view.Investigated && !seen[id] {
			valid = append(valid, relatedEntry{IncidentID: id, Relation: RelationUnknown, ReasonCode: missingMemberReasonCode})
			unaccounted++
		}
	}
	for id := range run.shownOutside() {
		if id != view.Investigated && !seen[id] {
			valid = append(valid, relatedEntry{IncidentID: id, Relation: RelationUnknown, ReasonCode: "not_assessed"})
			unaccountedOutside++
		}
	}
	// The incident investigated, for an observation to name; when it cannot be read no observation counts.
	var investigatedInc incidents.Incident
	investigatedRead := false
	if m.incidents != nil && slices.ContainsFunc(valid, func(e relatedEntry) bool {
		return !inGroup[e.IncidentID] && (e.Relation == RelationCause || e.Relation == RelationSymptom)
	}) {
		if inc, err := m.incidents.Incident(ctx, view.Investigated); err == nil {
			investigatedInc, investigatedRead = inc, true
		}
	}
	for _, e := range valid {
		effect := ""
		var sourceGroup int64
		incidentID := e.IncidentID
		refs, _ := json.Marshal(orEmpty(e.Refs))
		reason := textutil.ClipRunes(e.Reason, maxText)
		switch {
		case view.GroupID == 0:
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
						var observed *incidents.Reason
						if investigatedRead {
							observed = observedEvidence(e.Refs, byRef, inc, investigatedInc)
						}
						_, err := m.incidents.AttachByInvestigation(ctx, e.IncidentID, view.GroupID, reportID, e.Relation, observed, func(tx pgx.Tx, attached bool, fromGroup int64, evidence incidents.Reason) error {
							if attached {
								effect = "attached"
								if err := auth.AuditDetailIn(ctx, tx, investigator.Username, "incident.group_attach_ai",
									fmt.Sprintf("incident:%d group:%d->%d", incidentID, fromGroup, view.GroupID),
									map[string]any{"report": reportID, "relation": e.Relation, "reason": reason, "evidence": evidence}); err != nil {
									return err
								}
							}
							if _, err := tx.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, group_id, in_group, relation, reason, reason_code, refs, effect, source_group)
								VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (report_id, incident_id) DO NOTHING`,
								reportID, incidentID, view.GroupID, inGroup[incidentID],
								e.Relation, reason, e.ReasonCode, string(refs), effect, sourceGroup); err != nil {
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
		tag, err := m.pool.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, group_id, in_group, relation, reason, reason_code, refs, effect, source_group)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (report_id, incident_id) DO NOTHING`,
			reportID, incidentID, view.GroupID, inGroup[incidentID],
			e.Relation, reason, e.ReasonCode, string(refs), effect, sourceGroup)
		if err != nil {
			m.log.Warn("save related judgment", "report", reportID, "incident", e.IncidentID, "error", err)
		} else if suggestOnly && tag.RowsAffected() > 0 && seen[incidentID] {
			written = append(written, incidentID)
		}
	}
	return unaccounted, unaccountedOutside, written
}

const judgmentColumns = `report_id, incident_id, group_id, in_group, relation, reason, reason_code, refs, effect, decision, decided_by_name, decided_at, created_at`

func scanJudgments(rows pgx.Rows) ([]Judgment, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Judgment, error) {
		var j Judgment
		var refs []byte
		err := row.Scan(&j.ReportID, &j.IncidentID, &j.GroupID, &j.InGroup, &j.Relation, &j.Reason, &j.ReasonCode, &refs, &j.Effect, &j.Decision, &j.DecidedByName, &j.DecidedAt, &j.CreatedAt)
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
			WHERE report_id = $1 AND incident_id = $2 AND decision = '' AND effect = ANY($3) FOR UPDATE`,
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
		if _, err := tx.Exec(ctx, `UPDATE investigation_related SET decision = $3, decided_by_name = $4, decided_at = now()
			WHERE report_id = $1 AND incident_id = $2`,
			id, incidentID, decision, cmp.Or(user.DisplayName, user.Username)); err != nil {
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
		fmt.Fprintf(&b, "  #%d %s（%s）%s\n", gm.ID, textutil.ClipRunes(gm.Title, 80), object, strings.Join(why, "；"))
	}
	b.WriteString("只需完成委派给你的子任务，不必判断这些事件之间的关系。")
	return b.String()
}
