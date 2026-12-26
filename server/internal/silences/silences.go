// Package silences is the console's way to Alertmanager's silences: it lists them, creates one from
// conditions a person picks (never a matcher expression they type), shows which current alerts a
// silence would hit, and ends one early. Alertmanager keeps and applies them; Picus keeps none of its own.
package silences

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/common/model"

	"picus/internal/alertmanager"
	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Alertmanager is the part of alertmanager.Client this package calls.
type Alertmanager interface {
	Configured() bool
	Silences(ctx context.Context) ([]alertmanager.Silence, error)
	CreateSilence(ctx context.Context, s alertmanager.NewSilence) (string, error)
	ExpireSilence(ctx context.Context, id string) error
	Alerts(ctx context.Context, matchers []alertmanager.Matcher) ([]alertmanager.AlertState, error)
}

const (
	maxMatchers    = 10
	maxValueRunes  = 200
	maxCommentRune = 500
	maxDuration    = 90 * 24 * time.Hour
	previewLimit   = 50
	labelNames     = 50 // labels returns at most this many names
	labelValues    = 30 // and this many values of each
)

type Module struct {
	pool               *pgxpool.Pool // audit rows
	am                 Alertmanager
	log                *slog.Logger
	now                func() time.Time
	refreshSuppression func()
}

// OnChange registers a non-blocking wake-up for the incident reconciler. After expiration,
// another Alertmanager member can still report the silence until the next reconciliation.
func (m *Module) OnChange(refreshSuppression func()) {
	m.refreshSuppression = refreshSuppression
}

func (m *Module) requestRefresh() {
	if m.refreshSuppression != nil {
		m.refreshSuppression()
	}
}

func New(pool *pgxpool.Pool, am Alertmanager, log *slog.Logger) *Module {
	return &Module{pool: pool, am: am, log: log, now: time.Now}
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/silences", "viewer", m.list)
	r.Handle("GET /api/v1/silences/labels", "viewer", m.labels)
	r.Handle("POST /api/v1/silences/preview", "viewer", m.preview)
	r.Handle("POST /api/v1/silences", "operator", m.create)
	r.Handle("DELETE /api/v1/silences/{id}", "operator", m.expire)
}

// Matcher is one condition as the console sends and shows it: label name equals (or, IsEqual false,
// does not equal) value. Regex matchers Alertmanager holds are shown with IsRegex set; the console
// never creates one.
type Matcher struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	IsRegex bool   `json:"is_regex"`
	IsEqual bool   `json:"is_equal"`
}

// Silence is one silence as the console shows it.
type Silence struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"` // active, pending, expired
	Matchers  []Matcher `json:"matchers"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	UpdatedAt time.Time `json:"updated_at"`
	CreatedBy string    `json:"created_by"`
	Comment   string    `json:"comment"`
}

// Alert is a current alert a silence would hit.
type Alert struct {
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	StartsAt    time.Time         `json:"starts_at"`
	State       string            `json:"state"` // active, suppressed, unprocessed
	SilencedBy  []string          `json:"silenced_by"`
}

// list answers {configured, silences}: configured false (and no silences) when no Alertmanager is
// set; the silences active and pending first (ends_at ascending), then expired ones (most recently
// ended first). Unreachable: 502 silences.unreachable.
func (m *Module) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	configured := m.am.Configured()
	var items []alertmanager.Silence
	if configured {
		var err error
		items, err = m.am.Silences(r.Context())
		switch {
		case errors.Is(err, alertmanager.ErrNotConfigured):
			configured = false
			items = nil
		case err != nil:
			m.log.Warn("list silences", "error", err)
			httpapi.WriteErrorCode(w, http.StatusBadGateway, "silences.unreachable", "无法连接 Alertmanager")
			return
		}
	}
	silences := make([]Silence, 0, len(items))
	for _, item := range items {
		matchers := make([]Matcher, 0, len(item.Matchers))
		for _, matcher := range item.Matchers {
			matchers = append(matchers, Matcher(matcher))
		}
		silences = append(silences, Silence{
			ID: item.ID, Status: item.Status, Matchers: matchers, StartsAt: item.StartsAt,
			EndsAt: item.EndsAt, UpdatedAt: item.UpdatedAt, CreatedBy: item.CreatedBy, Comment: item.Comment,
		})
	}
	slices.SortStableFunc(silences, func(a, b Silence) int {
		switch {
		case a.Status == "expired" && b.Status == "expired":
			return b.EndsAt.Compare(a.EndsAt)
		case a.Status == "expired":
			return 1
		case b.Status == "expired":
			return -1
		default:
			return a.EndsAt.Compare(b.EndsAt)
		}
	})
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"configured": configured, "silences": silences})
}

// labels answers {labels: {name: [values]}} from the alerts Alertmanager holds: names sorted, each with
// its distinct values sorted, capped by labelNames and labelValues. Not configured: {labels: {}}.
// Unreachable: 502 silences.unreachable.
func (m *Module) labels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var alerts []alertmanager.AlertState
	if m.am.Configured() {
		var err error
		alerts, err = m.am.Alerts(r.Context(), nil)
		switch {
		case errors.Is(err, alertmanager.ErrNotConfigured):
			alerts = nil
		case err != nil:
			m.log.Warn("list silence labels", "error", err)
			httpapi.WriteErrorCode(w, http.StatusBadGateway, "silences.unreachable", "无法连接 Alertmanager")
			return
		}
	}
	valuesByName := make(map[string]map[string]struct{})
	for _, alert := range alerts {
		for name, value := range alert.Labels {
			if strings.HasPrefix(name, "__") {
				continue
			}
			if valuesByName[name] == nil {
				valuesByName[name] = make(map[string]struct{})
			}
			valuesByName[name][value] = struct{}{}
		}
	}
	labels := make(map[string][]string)
	names := slices.Sorted(maps.Keys(valuesByName))
	for _, name := range names[:min(len(names), labelNames)] {
		values := slices.Sorted(maps.Keys(valuesByName[name]))
		labels[name] = values[:min(len(values), labelValues)]
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"labels": labels})
}

// preview reads {matchers} and answers {alerts, total}: the alerts Alertmanager holds that the
// matchers hit (alertmanager.Client.Alerts), oldest first, at most previewLimit; total counts all.
// The matchers are checked as create checks them. Not configured: 409 silences.not_configured.
func (m *Module) preview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if !m.am.Configured() {
		httpapi.WriteErrorCode(w, http.StatusConflict, "silences.not_configured", "未配置 Alertmanager")
		return
	}
	var in struct {
		Matchers []Matcher `json:"matchers"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	matchers, code, index := checkMatchers(in.Matchers)
	switch code {
	case "silences.matchers_required":
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, "请设置 1 到 10 个匹配条件")
		return
	case "silences.matcher_invalid":
		httpapi.WriteErrorParams(w, http.StatusBadRequest, code, "匹配条件无效", map[string]any{"index": index})
		return
	case "silences.matchers_all_negative":
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, "至少需要一个等于条件")
		return
	}
	alerts, err := m.am.Alerts(r.Context(), matchers)
	switch {
	case errors.Is(err, alertmanager.ErrNotConfigured):
		httpapi.WriteErrorCode(w, http.StatusConflict, "silences.not_configured", "未配置 Alertmanager")
		return
	case err != nil:
		m.log.Warn("preview silence", "error", err)
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "silences.unreachable", "无法连接 Alertmanager")
		return
	}
	slices.SortStableFunc(alerts, func(a, b alertmanager.AlertState) int {
		return a.StartsAt.Compare(b.StartsAt)
	})
	total := len(alerts)
	limit := min(total, previewLimit)
	preview := make([]Alert, 0, limit)
	for _, alert := range alerts[:limit] {
		preview = append(preview, Alert{
			Fingerprint: alert.Fingerprint, Labels: alert.Labels, StartsAt: alert.StartsAt,
			State: alert.State, SilencedBy: append([]string{}, alert.SilencedBy...),
		})
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"alerts": preview, "total": total})
}

// create reads {matchers, starts_at (optional, default now), ends_at, comment} and creates the silence,
// created by the person's display name (else username), then writes audit "silence.create" with
// target "silence:<id>" and detail {matchers, starts_at, ends_at, comment}. Answers 201 {id}.
//
// Refusals (400 unless noted), each with its code:
//   - silences.not_configured (409): no Alertmanager.
//   - silences.matchers_required: no matcher, or more than maxMatchers.
//   - silences.matcher_invalid {index}: a name that is not a Prometheus label name
//     (model.LabelName.IsValid with the legacy check), an empty value or one longer than maxValueRunes,
//     IsRegex set, or the same name twice.
//   - silences.matchers_all_negative: no matcher with IsEqual (Alertmanager refuses a silence that
//     would match every alert).
//   - silences.time_invalid: ends_at not after starts_at, ends_at not in the future, or longer than maxDuration.
//   - silences.comment_required: comment empty after trimming, or longer than maxCommentRune.
//   - silences.rejected {detail}: Alertmanager refused it (alertmanager.ErrRejected).
//   - silences.unreachable (502).
func (m *Module) create(w http.ResponseWriter, r *http.Request, user auth.User) {
	if !m.am.Configured() {
		httpapi.WriteErrorCode(w, http.StatusConflict, "silences.not_configured", "未配置 Alertmanager")
		return
	}
	var in struct {
		Matchers []Matcher `json:"matchers"`
		StartsAt time.Time `json:"starts_at"`
		EndsAt   time.Time `json:"ends_at"`
		Comment  string    `json:"comment"`
	}
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	matchers, code, index := checkMatchers(in.Matchers)
	switch code {
	case "silences.matchers_required":
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, "请设置 1 到 10 个匹配条件")
		return
	case "silences.matcher_invalid":
		httpapi.WriteErrorParams(w, http.StatusBadRequest, code, "匹配条件无效", map[string]any{"index": index})
		return
	case "silences.matchers_all_negative":
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, "至少需要一个等于条件")
		return
	}
	createdBy := user.DisplayName
	if createdBy == "" {
		createdBy = user.Username
	}
	ctx := r.Context()
	ns := alertmanager.NewSilence{
		Matchers: matchers, StartsAt: in.StartsAt, EndsAt: in.EndsAt, CreatedBy: createdBy, Comment: in.Comment,
	}
	if code, err := PrepareCreate(&ns, m.now()); err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, code, err.Error())
		return
	}
	id, err := m.am.CreateSilence(ctx, ns)
	switch {
	case errors.Is(err, alertmanager.ErrNotConfigured):
		httpapi.WriteErrorCode(w, http.StatusConflict, "silences.not_configured", "未配置 Alertmanager")
		return
	case errors.Is(err, alertmanager.ErrRejected):
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "silences.rejected", "Alertmanager 拒绝了静默设置", map[string]any{"detail": rejectedDetail(err)})
		return
	case err != nil:
		m.log.Warn("create silence", "error", err)
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "silences.unreachable", "无法连接 Alertmanager")
		return
	}
	detail := map[string]any{"matchers": in.Matchers, "starts_at": ns.StartsAt, "ends_at": ns.EndsAt, "comment": ns.Comment}
	if err := auth.AuditDetailIn(ctx, m.pool, user.Username, "silence.create", "silence:"+id, detail); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.requestRefresh()
	httpapi.WriteJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// expire ends silence {id} now and writes audit "silence.expire" with target "silence:<id>". Answers 204.
// Unknown id: 404 silences.not_found; not configured: 409 silences.not_configured; unreachable: 502.
func (m *Module) expire(w http.ResponseWriter, r *http.Request, user auth.User) {
	if !m.am.Configured() {
		httpapi.WriteErrorCode(w, http.StatusConflict, "silences.not_configured", "未配置 Alertmanager")
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	err := m.am.ExpireSilence(ctx, id)
	switch {
	case errors.Is(err, alertmanager.ErrSilenceNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "silences.not_found", "找不到这条静默")
		return
	case errors.Is(err, alertmanager.ErrNotConfigured):
		httpapi.WriteErrorCode(w, http.StatusConflict, "silences.not_configured", "未配置 Alertmanager")
		return
	case err != nil:
		m.log.Warn("expire silence", "error", err)
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "silences.unreachable", "无法连接 Alertmanager")
		return
	}
	if err := auth.AuditIn(ctx, m.pool, user.Username, "silence.expire", "silence:"+id); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.requestRefresh()
	w.WriteHeader(http.StatusNoContent)
}

// MatcherSpec accepts both policy drafts and Picus silence matchers. An
// omitted is_equal means equality in drafts, unlike the console's explicit bool.
type MatcherSpec struct {
	Name    string `json:"name,omitempty"`
	Label   string `json:"label,omitempty"`
	Op      string `json:"op,omitempty"`
	Value   string `json:"value"`
	IsRegex *bool  `json:"is_regex,omitempty"`
	IsEqual *bool  `json:"is_equal,omitempty"`
	// Alertmanager serializes the same flags in camel case.
	AMRegex *bool `json:"isRegex,omitempty"`
	AMEqual *bool `json:"isEqual,omitempty"`
}

// ParseMatchers gives replay and actual execution exactly the same predicates.
func ParseMatchers(specs []MatcherSpec) ([]alertmanager.Matcher, error) {
	if len(specs) == 0 || len(specs) > maxMatchers {
		return nil, fmt.Errorf("匹配条件数量必须在 1 到 %d 之间", maxMatchers)
	}
	in := make([]Matcher, len(specs))
	for i, spec := range specs {
		name, label := strings.TrimSpace(spec.Name), strings.TrimSpace(spec.Label)
		if name == "" {
			name = label
		} else if label != "" && name != label {
			return nil, fmt.Errorf("matchers[%d]：name 与 label 不一致", i)
		}
		op := strings.TrimSpace(spec.Op)
		if (spec.IsRegex != nil && *spec.IsRegex) || (spec.AMRegex != nil && *spec.AMRegex) ||
			(op != "" && op != "=" && op != "!=") {
			return nil, fmt.Errorf("matchers[%d]：静默仅支持精确匹配（= 或 !=）", i)
		}
		if spec.AMEqual != nil {
			if spec.IsEqual != nil && *spec.IsEqual != *spec.AMEqual {
				return nil, fmt.Errorf("matchers[%d]：is_equal 与 isEqual 不一致", i)
			}
			spec.IsEqual = spec.AMEqual
		}
		equal := op != "!="
		if spec.IsEqual != nil {
			if op != "" && *spec.IsEqual != equal {
				return nil, fmt.Errorf("matchers[%d]：op 与 is_equal 不一致", i)
			}
			equal = *spec.IsEqual
		}
		if strings.TrimSpace(spec.Value) == "" {
			return nil, fmt.Errorf("matchers[%d]：标签值不能为空", i)
		}
		in[i] = Matcher{Name: name, Value: spec.Value, IsEqual: equal}
	}
	matchers, code, index := checkMatchers(in)
	switch code {
	case "":
		return matchers, nil
	case "silences.matchers_all_negative":
		return nil, errors.New("静默规则至少需要一个正向匹配条件")
	default:
		return nil, fmt.Errorf("matchers[%d]：标签名无效或重复，或标签值超过 %d 个字符", index, maxValueRunes)
	}
}

// ParseWindow resolves absolute anchors without consulting the clock. Replay
// anchors a relative duration at each firing, execution at its durable claim.
func ParseWindow(startsAt, endsAt, duration string) (time.Time, time.Time, time.Duration, error) {
	var start, end time.Time
	var span time.Duration
	if startsAt != "" {
		t, err := time.Parse(time.RFC3339, startsAt)
		if err != nil || t.IsZero() {
			return start, end, 0, errors.New("starts_at 必须为 RFC3339 格式")
		}
		start = t.UTC()
	}
	if endsAt != "" {
		t, err := time.Parse(time.RFC3339, endsAt)
		if err != nil || t.IsZero() {
			return start, end, 0, errors.New("ends_at 必须为 RFC3339 格式")
		}
		end = t.UTC()
	}
	if duration = strings.TrimSpace(duration); duration != "" {
		d, err := model.ParseDuration(duration)
		if err != nil || d <= 0 || time.Duration(d) > maxDuration {
			return start, end, 0, errors.New("静默 duration 无效（例如 2h、24h，最长 90 天）")
		}
		span = time.Duration(d)
		switch {
		case !start.IsZero() && end.IsZero():
			end = start.Add(span)
		case start.IsZero() && !end.IsZero():
			start = end.Add(-span)
		case !start.IsZero() && !end.Equal(start.Add(span)):
			return start, end, 0, errors.New("静默 duration 与起止时间不一致")
		}
	}
	if !start.IsZero() && !end.IsZero() && (!end.After(start) || end.Sub(start) > maxDuration) {
		return start, end, 0, errors.New("静默结束时间必须晚于开始时间且不超过 90 天")
	}
	return start, end, span, nil
}

// PrepareCreate applies the live constraints shared by direct creation and
// approved drafts. A delayed approval must not extend a fixed end time.
func PrepareCreate(ns *alertmanager.NewSilence, now time.Time) (string, error) {
	if ns.StartsAt.IsZero() || ns.StartsAt.Before(now) {
		ns.StartsAt = now
	}
	if !ns.EndsAt.After(ns.StartsAt) || ns.EndsAt.Sub(ns.StartsAt) > maxDuration {
		return "silences.time_invalid", errors.New("结束时间必须晚于开始时间，静默时长不能超过 90 天")
	}
	ns.Comment = strings.TrimSpace(ns.Comment)
	if ns.Comment == "" || utf8.RuneCountInString(ns.Comment) > maxCommentRune {
		return "silences.comment_required", errors.New("请填写静默说明，最多 500 个字符")
	}
	return "", nil
}

// checkMatchers validates the console's matchers (see create) and converts them; code is the
// refusal's code ("" when they pass) and index the bad matcher's position for silences.matcher_invalid.
func checkMatchers(in []Matcher) (out []alertmanager.Matcher, code string, index int) {
	if len(in) == 0 || len(in) > maxMatchers {
		return nil, "silences.matchers_required", 0
	}
	out = make([]alertmanager.Matcher, 0, len(in))
	names := make(map[string]struct{}, len(in))
	hasEqual := false
	for i, matcher := range in {
		_, duplicate := names[matcher.Name]
		if duplicate || !model.LabelName(matcher.Name).IsValidLegacy() || matcher.Value == "" ||
			utf8.RuneCountInString(matcher.Value) > maxValueRunes || matcher.IsRegex {
			return nil, "silences.matcher_invalid", i
		}
		names[matcher.Name] = struct{}{}
		hasEqual = hasEqual || matcher.IsEqual
		out = append(out, alertmanager.Matcher(matcher))
	}
	if !hasEqual {
		return nil, "silences.matchers_all_negative", 0
	}
	return out, "", 0
}

func rejectedDetail(err error) string {
	var detailed interface{ Detail() string }
	if errors.As(err, &detailed) {
		return detailed.Detail()
	}
	return unwrapRejectedDetail(err)
}

func unwrapRejectedDetail(err error) string {
	if err == nil || err == alertmanager.ErrRejected {
		return ""
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, sub := range multi.Unwrap() {
			if detail := unwrapRejectedDetail(sub); detail != "" {
				return detail
			}
		}
		return ""
	}
	inner := errors.Unwrap(err)
	if inner == alertmanager.ErrRejected {
		base := alertmanager.ErrRejected.Error()
		msg := err.Error()
		if len(msg) > len(base)+2 && msg[:len(base)] == base && msg[len(base):len(base)+2] == ": " {
			return msg[len(base)+2:]
		}
		return ""
	}
	return unwrapRejectedDetail(inner)
}
