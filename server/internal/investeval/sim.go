package investeval

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/rcaeval"
	"picus/internal/restarts"
	"picus/internal/telemetry"
)

// BuiltinItem is one question of the built-in set.
type BuiltinItem struct {
	Class string
	Seed  int64
	Cover string // what it covers in the set
}

// Builtin is the built-in set: twelve simulated classes, picked to cover a single fault, a cascade,
// resources, a failing dependency, alerts with nothing behind them, missing data and unrelated
// anomalies at the same time; seeds the troubleshooting algorithm was not tuned on (rcaeval.Seeds
// are 1 to 3).
//
// How the seeds were picked: every class was run with seeds 4 to 15 through the rule baseline
// (--model rules: it adopts the algorithm's first candidate), and only whether that first
// candidate is the root cause was looked at; no model was run in picking them. Where a class has
// seeds the algorithm gets wrong, one of them is taken (the first candidate is another object, or
// only an end of the root cause, or there is none), so the set tells what a model adds over the
// algorithm: c06/15, c07/5, c08/9, c22/5 and c17/10, and c29/6, a false alarm the algorithm gives
// a candidate for. The algorithm is right on every seed tried of c01, c03, c04, c11 and c13 (and
// gives no candidate on any of c26): those keep seed 6, as before.
var Builtin = []BuiltinItem{
	{"c04", 6, "单点故障：告警服务自身发布后变慢"},
	{"c03", 6, "单点故障：中间服务发布后报错，告警在上游"},
	{"c01", 6, "级联故障：下游数据库报错，沿调用链传到入口"},
	{"c11", 6, "级联故障：中间服务只变慢，报错的是它的上游"},
	{"c06", 15, "资源类：主机磁盘写满（算法第一候选是告警服务）"},
	{"c07", 5, "资源类：内存泄漏，实例反复重启（算法第一候选是它的调用方）"},
	{"c08", 9, "资源类：主机 CPU 饱和，同机服务一起变慢（算法第一候选是告警服务）"},
	{"c22", 5, "依赖故障：依赖完全不可用，调用方快速失败（算法第一候选是通往它的边）"},
	{"c26", 6, "无故障：告警只是在阈值附近抖动"},
	{"c29", 6, "无故障：周期性的无害尖峰触发告警（算法给出了候选）"},
	{"c17", 10, "数据不全：日志源不可用（算法第一候选是无关服务）"},
	{"c13", 6, "多个无关异常：无调用关系的服务同时出现更大的异常"},
}

// SimEnd is when the built-in simulated scenarios end: a fixed time, so the same question is asked
// every time.
var SimEnd = time.Date(2026, 11, 13, 10, 0, 0, 0, simZone)

var simZone = time.FixedZone("UTC+08:00", 8*3600)

// ParseSimRef reads "c01/1" (class and seed); the seed defaults to 1.
func ParseSimRef(ref string) (class string, seed int64, err error) {
	class, seedText, found := strings.Cut(strings.TrimSpace(ref), "/")
	seed = 1
	if found {
		if seed, err = strconv.ParseInt(seedText, 10, 64); err != nil {
			return "", 0, fmt.Errorf("场景 %q 的种子不是整数", ref)
		}
	}
	if !slices.Contains(rcaeval.Names(), class) {
		return "", 0, fmt.Errorf("没有仿真场景类别 %q（可用：%s）", class, strings.Join(rcaeval.Names(), "、"))
	}
	return class, seed, nil
}

// Simulate generates the simulated scenario of class and seed, ending at end. The simulation is
// returned with it: its stand-ins serve the data the tools read.
func Simulate(class string, seed int64, end time.Time) (s Scenario, sim *rcaeval.Scenario, err error) {
	defer func() {
		if p := recover(); p != nil { // the generator could not draw this seed
			err = fmt.Errorf("仿真场景 %s/%d 生成失败：%v", class, seed, p)
		}
	}()
	sc := rcaeval.Build(class, seed, end)
	sim = &sc
	return fromSim(sc, end), sim, nil
}

// fromSim is the question a simulated scenario asks: the incident of the alert that fired, as the
// incidents module would hold it, and the truth the simulation knows.
func fromSim(sc rcaeval.Scenario, end time.Time) Scenario {
	var alert rcaeval.Alert
	for _, a := range sc.Alerts {
		if a.Service == sc.AlertService && !a.At.Before(sc.AlertAt) {
			alert = a
			break
		}
	}
	if alert.Service == "" {
		alert = rcaeval.Alert{Service: sc.AlertService, At: sc.AlertAt, Rule: "error_rate"}
	}
	title, name := fmt.Sprintf("%s 错误率过高", alert.Service), "ServiceErrorRateHigh"
	description := "服务端请求的错误率持续 2 分钟高于 5%"
	if alert.Rule == "p99" {
		title, name = fmt.Sprintf("%s P99 延迟过高", alert.Service), "ServiceLatencyP99High"
		description = fmt.Sprintf("服务端请求的 P99 延迟持续 2 分钟高于 %.3g 秒", alert.SLO)
	}
	inc := incidents.Incident{
		ID: 1, GroupKey: name + "/" + alert.Service, Title: title, Description: description, Severity: "critical",
		Status: incidents.StatusFiring, Service: alert.Service,
		Labels:     map[string]string{"alertname": name, "service": alert.Service, "severity": "critical"},
		AlertCount: 1, FiringCount: 1, StartedAt: sc.AlertAt.In(simZone), LastSeenAt: sc.Now.In(simZone),
	}
	if !sc.ResolvedAt.IsZero() {
		at := sc.ResolvedAt.In(simZone)
		inc.Status, inc.ResolvedAt, inc.FiringCount, inc.LastSeenAt = incidents.StatusResolved, &at, 0, at
	}
	s := Scenario{
		Name: fmt.Sprintf("%s-%d", sc.Name, sc.Seed), Source: SourceSim, Kind: sc.Kind, Incident: inc,
		Timeline: []incidents.TimelineEntry{{ID: 1, At: sc.AlertAt.In(simZone), Kind: "alert", Text: title}},
		Now:      sc.Now.In(simZone), Timezone: simZone.String(), Language: "zh-CN",
		Sim:   &SimSpec{Class: sc.Name, Seed: sc.Seed, End: end},
		Truth: Truth{From: "simulation", Change: sc.Change, Note: sc.Note},
	}
	if sc.RootObject == "" {
		s.Truth.Expect = ExpectNone
		return s
	}
	s.Truth.Expect = ExpectRootCause
	s.Truth.Objects = []string{sc.RootObject}
	// The service the alert fired on is where the symptom shows: naming it is no partial hit.
	var partial []string
	add := func(name string) {
		if name != "" && name != sc.RootObject && name != sc.AlertService && !slices.Contains(partial, name) {
			partial = append(partial, name)
		}
	}
	switch sc.RootKind {
	case "edge": // the two ends of the edge
		from, to, _ := strings.Cut(sc.RootObject, "→")
		add(from)
		add(to)
	case "host": // what runs on the host
		for _, name := range sc.OnHost[sc.RootObject] {
			add(name)
		}
	default: // the direct callers of a service or a datastore
		for _, e := range sc.Edges {
			if e.To == sc.RootObject {
				add(e.From)
			}
		}
	}
	slices.Sort(partial)
	s.Truth.Partial = partial
	return s
}

// environment is what the tools of one question read: the stand-ins of a simulation, or the
// recording of a replay.
type environment struct {
	tools []agent.Tool
	close func()
	// unrecorded lists the calls a replay had no recording of, as "tool args".
	unrecorded func() []string
	// approximate lists the calls answered from the nearest recording, as "tool args".
	approximate func() []string
	// concurrent is what a replay showed of the concurrent alerts; nil for a simulation.
	concurrent *investigate.ConcurrentRecord
}

// simEnvironment serves the simulation through the real telemetry module and the read-only API,
// and gives the real tools, as the product builds them.
func simEnvironment(s Scenario, sim *rcaeval.Scenario, now func() time.Time, verdicts agenttools.Verdicts) environment {
	ps, ts, ls := httptest.NewServer(sim.Prometheus()), httptest.NewServer(sim.Tempo()), httptest.NewServer(sim.Loki())
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	tm := telemetry.New(config.Config{Components: []config.Component{
		{Name: "Prometheus", URL: ps.URL}, {Name: "Tempo", URL: ts.URL}, {Name: "Loki", URL: ls.URL},
	}}, quiet)
	tm.SetLocation(s.Location())
	api := httpapi.ReadOnly(tm, incidentStub{s}, knowledgeStub{sim: sim, now: now()}, knowledgeHistory{s})
	return environment{
		tools: append(agenttools.BuiltinWith(api, simTopology{sim}, now, verdicts), agenttools.Investigation(api)...),
		close: func() { ps.Close(); ts.Close(); ls.Close() },
	}
}

// incidentStub serves the one incident of a question: the incident list and its detail.
type incidentStub struct{ s Scenario }

func (st incidentStub) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/incidents", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": []incidents.Incident{st.s.Incident}, "total": 1})
	})
	r.Handle("GET /api/v1/incidents/{id}", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		if req.PathValue("id") != strconv.FormatInt(st.s.Incident.ID, 10) {
			httpapi.WriteError(w, http.StatusNotFound, "事件不存在")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"incident": st.s.Incident, "timeline": st.s.Timeline})
	})
}

// knowledgeStub serves simulated restart history, an empty knowledge base and a site with no
// managed devices or Kubernetes clusters.
type knowledgeStub struct {
	sim *rcaeval.Scenario
	now time.Time
}

func (st knowledgeStub) Register(r *httpapi.Router) {
	start := st.sim.Start
	through := st.sim.Now
	if st.now.Before(through) {
		through = st.now
	}
	var records []restarts.Record
	for _, line := range st.sim.Lines {
		if line.NS > through.UnixNano() {
			break
		}
		if line.Truth != line.Service+"/start" {
			continue
		}
		// The start log names the new instance. The simulator keeps the exit time private.
		var instance string
		if strings.HasPrefix(line.Text, "{") {
			var entry struct {
				Instance string `json:"instance"`
			}
			if err := json.Unmarshal([]byte(line.Text), &entry); err != nil {
				continue
			}
			instance = entry.Instance
		} else {
			_, instance, _ = strings.Cut(line.Text, " instance=")
		}
		slot, ok := st.sim.OOMRestartSlots[instance]
		if !ok {
			continue
		}
		up := time.Unix(0, line.NS).UTC()
		records = append(records, restarts.Record{
			ID: int64(len(records) + 1), ObjectKey: restarts.FormProcess + "/sim/" + slot,
			Form: restarts.FormProcess, Name: instance, Attrs: map[string]any{"service": line.Service, "instance": instance},
			UpAt: &up, Reason: edgeproto.ReasonOOMKill, Trigger: edgeproto.TriggerAuto, Abnormal: true,
			Source: edgeproto.RestartBackfill, Precision: edgeproto.PrecisionCountOnly, CreatedAt: up,
		})
	}
	slices.Reverse(records)

	r.Handle("GET /api/v1/restarts", "viewer", func(w http.ResponseWriter, req *http.Request, _ auth.User) {
		q := req.URL.Query()
		bad := func(message string) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "restarts.bad_query", message)
		}
		to := st.now.UTC()
		window := 7 * 24 * time.Hour
		if q.Has("hours") {
			if q.Has("from") || q.Has("to") {
				bad("hours 与 from/to 只能使用一种")
				return
			}
			n, err := strconv.Atoi(q.Get("hours"))
			if err != nil || n < 1 || n > 2160 {
				bad("hours 必须是 1 到 2160 的整数")
				return
			}
			window = time.Duration(n) * time.Hour
		}
		var err error
		if q.Has("to") {
			to, err = time.Parse(time.RFC3339, q.Get("to"))
			if err != nil {
				bad("to 必须是 RFC3339 时间")
				return
			}
		}
		from := to.Add(-window)
		if q.Has("from") {
			from, err = time.Parse(time.RFC3339, q.Get("from"))
			if err != nil {
				bad("from 必须是 RFC3339 时间")
				return
			}
			if !from.Before(to) || to.Sub(from) > 90*24*time.Hour {
				bad("时间窗口必须为正，且不能超过 90 天")
				return
			}
		}
		objects := q["object"]
		if slices.Contains(objects, "") {
			bad("object 不能为空")
			return
		}
		idScope := false
		for _, param := range []string{"node_id", "device_id", "cluster_id"} {
			for _, value := range q[param] {
				id, err := strconv.ParseInt(value, 10, 64)
				if err != nil || id <= 0 {
					bad(param + " 必须是正整数")
					return
				}
				idScope = true
			}
		}
		limit := 200
		if q.Has("limit") {
			limit, err = strconv.Atoi(q.Get("limit"))
			if err != nil || limit < 1 || limit > 1000 {
				bad("limit 必须是 1 到 1000 的整数")
				return
			}
		}
		abnormal := false
		if q.Has("abnormal") {
			abnormal, err = strconv.ParseBool(q.Get("abnormal"))
			if err != nil {
				bad("abnormal 必须是布尔值")
				return
			}
		}
		coverage := restarts.Coverage{State: restarts.CoverageObserved, Missing: []restarts.CoverageGap{}, Through: &through}
		if idScope && len(objects) == 0 {
			coverage.State, coverage.Through = restarts.CoverageUnknown, nil
		} else {
			if from.Before(start) {
				gapEnd := start
				if to.Before(gapEnd) {
					gapEnd = to
				}
				coverage.Missing = append(coverage.Missing, restarts.CoverageGap{
					Host: "sim", Form: restarts.FormProcess, Reason: "not_observed_yet", From: &from, To: &gapEnd,
				})
			}
			if to.After(through) {
				gapStart := through
				if from.After(gapStart) {
					gapStart = from
				}
				coverage.Missing = append(coverage.Missing, restarts.CoverageGap{
					Host: "sim", Form: restarts.FormProcess, Reason: "not_pulled", From: &gapStart, To: &to,
				})
			}
			switch {
			case !to.After(start) || !from.Before(through):
				coverage.State = restarts.CoverageUnobservable
			case len(coverage.Missing) > 0:
				coverage.State = restarts.CoveragePartial
			}
		}
		name := strings.ToLower(q.Get("name"))
		items := []restarts.Record{}
		for _, record := range records {
			if (idScope || len(objects) > 0) && !slices.Contains(objects, record.ObjectKey) {
				continue
			}
			at := record.At()
			if at.Before(from) || !at.Before(to) || abnormal && !record.Abnormal || !strings.Contains(strings.ToLower(record.Name), name) {
				continue
			}
			items = append(items, record)
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{
			"items": items[:min(len(items), limit)], "total": len(items), "from": from, "to": to, "coverage": coverage,
		})
	})
	r.Handle("GET /api/v1/devices", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}, "total": 0})
	})
	r.Handle("GET /api/v1/devices/{id}", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteError(w, http.StatusNotFound, "设备不存在")
	})
	r.Handle("GET /api/v1/kube/clusters", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})
}
