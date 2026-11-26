package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/redact"
)

const (
	defaultKubeLimit = 30
	maxKubeLimit     = 100
	defaultKubeTail  = 100
	maxKubeTail      = 500

	// maxKubeContent bounds what one query_kube call hands to the model; maxKubeLogBytes bounds the
	// log text inside it. A result over the bound is cut item by item and says so.
	maxKubeContent  = 24 << 10
	maxKubeLogBytes = 16 << 10
	// kubeListReserve is left free for the fields a list gets after its items are fitted.
	kubeListReserve = 1 << 10

	maxKubeMessageRunes = 300
	// maxKubeNested caps the pods and events inside one detail before the size check shrinks them further.
	maxKubeNested = 30
	// maxKubeOverviewRows caps each of the overview's lists.
	maxKubeOverviewRows = 10
)

const kubeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action"],
  "properties": {
    "action": {"type": "string", "enum": ["clusters", "overview", "list", "get", "logs"], "description": "clusters 列集群和连接状态。overview 汇总节点、Pod、工作负载的数量和健康、异常工作负载、重启最多的 Pod 及最近 Warning 事件。list 列资源。get 查详情和最近事件。logs 读 Pod 日志尾部，事件调查中可用；对话中需 operator 及以上权限，viewer 可用 get pod。"},
    "cluster": {"type": "string", "description": "集群名（忽略大小写）或编号。单集群可省略。不确定时先用 clusters。"},
    "resource": {"type": "string", "enum": ["nodes", "namespaces", "workloads", "pods", "services", "ingresses", "events", "node", "workload", "pod"], "description": "list 必填复数，get 必填单数。"},
    "namespace": {"type": "string", "description": "list 按命名空间筛选（nodes、namespaces 除外）。get workload、get pod 和 logs 必填。"},
    "name": {"type": "string", "description": "get 和 logs 必填。list 按名称筛选用 q。"},
    "kind": {"type": "string", "enum": ["Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"], "description": "get workload 必填，list workloads 可按类型筛选。"},
    "q": {"type": "string", "description": "list 按名称子串筛选（忽略大小写），events 也匹配原因和消息。"},
    "health": {"type": "string", "enum": ["ok", "warn", "error", "done", "unhealthy"], "description": "仅 list pods。error 为失败、容器崩溃或拉镜像失败，warn 为 Pending、未就绪或终止中，done 为已完成，unhealthy 包含 warn 和 error。"},
    "status": {"type": "string", "enum": ["unhealthy"], "description": "仅 list workloads，筛出宕机、降级或失败的工作负载。"},
    "node": {"type": "string", "description": "仅 list pods，按所在节点筛选。"},
    "type": {"type": "string", "enum": ["Warning", "Normal"], "description": "仅 list events，排障优先看 Warning。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "list 返回条数，默认 30。"},
    "container": {"type": "string", "description": "logs 的容器名，单容器 Pod 可省略。"},
    "tail": {"type": "integer", "minimum": 1, "maximum": 500, "description": "logs 末尾行数，默认 100。"},
    "previous": {"type": "boolean", "description": "仅 logs。true 读上次运行（崩溃重启前）的日志，适用于反复重启。"}
  }
}`

type kubeListDigest struct {
	Cluster   string                     `json:"cluster"`
	Resource  string                     `json:"resource"`
	Total     *int                       `json:"total"`
	Returned  int                        `json:"returned"`
	Truncated bool                       `json:"truncated"`
	Missing   map[string]json.RawMessage `json:"missing"`
}

func (t *toolset) queryKube() agent.Tool {
	out := tool("query_kube", "K8s", []string{"Kubernetes", "集群", "容器", "Pod", "kubectl"},
		brief("要查 Kubernetes 集群、节点、工作负载、Pod 的状态或 Pod 日志时用：返回只读的对象列表、详情和事件。"),
		"只读排查 Kubernetes 的 Pod 重启、CrashLoopBackOff、OOMKilled、启动或拉镜像失败、节点异常和副本不足。找异常 Pod 用 list pods health=unhealthy，状态、重启次数、上次终止原因和退出码看 list pods 或 get pod。"+
			"overview 的 truncated 列出的资源已达读取上限，数量是下限，健康汇总和异常列表不完整。列表看 total 和 returned，未列全就加 namespace、q 等过滤。truncated=true 表示结果被截断。"+
			"不含 Secret 内容、环境变量或注解。集群读取失败时可看原因代码。",
		kubeSchema, t.runKube)
	out.Digest = digestOf(t.verdicts, func(v *kubeListDigest) (any, string) {
		label, ok := kubeListResources[v.Resource]
		if !ok || v.Cluster == "" || v.Total == nil || *v.Total != 0 || v.Returned != 0 || v.Truncated || len(v.Missing) != 0 {
			return nil, ""
		}
		subject := fmt.Sprintf("集群「%s」的%s", v.Cluster, label)
		return nil, noDataConclusion("query_kube", subject, "本次列表查询中", "Kubernetes",
			"没有符合本次筛选条件的"+label, "这一结果仅覆盖本次资源查询的范围。")
	})
	return out
}

type kubeArgs struct {
	Action    string `json:"action"`
	Cluster   string `json:"cluster"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Q         string `json:"q"`
	Health    string `json:"health"`
	Status    string `json:"status"`
	Node      string `json:"node"`
	Type      string `json:"type"`
	Limit     *int   `json:"limit"`
	Container string `json:"container"`
	Tail      *int   `json:"tail"`
	Previous  bool   `json:"previous"`
}

var (
	kubeListResources = map[string]string{
		"nodes": "节点", "namespaces": "命名空间", "workloads": "工作负载", "pods": "Pod",
		"services": "Service", "ingresses": "Ingress", "events": "事件",
	}
	kubeGetResources = map[string]string{"node": "节点", "workload": "工作负载", "pod": "Pod"}
)

func (t *toolset) runKube(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a kubeArgs
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	a.Cluster, a.Namespace, a.Name = strings.TrimSpace(a.Cluster), strings.TrimSpace(a.Namespace), strings.TrimSpace(a.Name)
	if err := a.check(); err != nil {
		return agent.ToolResult{}, err
	}
	isInvestigator := user.ID == 0 && user.Username == "picus-investigator"
	if a.Action == "logs" && !isInvestigator && !user.Can("operator") {
		return agent.ToolResult{}, userError("查看 Pod 日志需要 operator 及以上角色；可以改用 get pod 看容器状态、最近终止原因和事件")
	}
	if a.Action == "clusters" {
		return t.kubeClusters(ctx, user)
	}
	cluster, err := t.resolveKubeCluster(ctx, user, a.Cluster)
	if err != nil {
		return agent.ToolResult{}, err
	}
	base := "/api/v1/kube/clusters/" + strconv.FormatInt(cluster.ID, 10)
	switch a.Action {
	case "overview":
		return t.kubeOverview(ctx, user, cluster, base)
	case "list":
		return t.kubeListOf(ctx, user, cluster, base, a)
	case "get":
		return t.kubeGetOne(ctx, user, cluster, base, a)
	default: // logs
		logUser := user
		if isInvestigator {
			logUser.Role = "operator" // Only the internal GET for Pod logs uses this role.
		}
		return t.kubeLogs(ctx, logUser, cluster, base, a)
	}
}

// check rejects argument combinations that cannot work, saying what is missing or misplaced, so the
// model does not believe a filter was applied that the route never saw.
func (a kubeArgs) check() error {
	switch a.Action {
	case "clusters", "overview", "list", "get", "logs":
	case "":
		return userError("action 必填：clusters、overview、list、get、logs 之一")
	default:
		return userError("action %q 不支持，可用：clusters、overview、list、get、logs", a.Action)
	}
	if a.Limit != nil && (*a.Limit < 1 || *a.Limit > maxKubeLimit) {
		return userError("limit 需要在 1 到 %d 之间", maxKubeLimit)
	}
	if a.Tail != nil && (*a.Tail < 1 || *a.Tail > maxKubeTail) {
		return userError("tail 需要在 1 到 %d 之间", maxKubeTail)
	}
	misplaced := func(arg string, set bool, only string) error {
		if set {
			return userError("%s 只在 %s 时有用，请去掉", arg, only)
		}
		return nil
	}
	isList := a.Action == "list"
	for _, e := range []error{
		misplaced("health", a.Health != "" && !(isList && a.Resource == "pods"), "list pods"),
		misplaced("node", a.Node != "" && !(isList && a.Resource == "pods"), "list pods"),
		misplaced("status", a.Status != "" && !(isList && a.Resource == "workloads"), "list workloads"),
		misplaced("type", a.Type != "" && !(isList && a.Resource == "events"), "list events"),
		misplaced("q", a.Q != "" && !isList, "list"),
		misplaced("limit", a.Limit != nil && !isList, "list"),
		misplaced("container", a.Container != "" && a.Action != "logs", "logs"),
		misplaced("tail", a.Tail != nil && a.Action != "logs", "logs"),
		misplaced("previous", a.Previous && a.Action != "logs", "logs"),
		misplaced("kind", a.Kind != "" && !((isList && a.Resource == "workloads") || (a.Action == "get" && a.Resource == "workload")), "list workloads 和 get workload"),
	} {
		if e != nil {
			return e
		}
	}
	switch a.Action {
	case "list":
		if _, ok := kubeListResources[a.Resource]; !ok {
			return userError("list 需要 resource：nodes、namespaces、workloads、pods、services、ingresses、events 之一")
		}
		if a.Name != "" {
			return userError("list 不用 name；按名称找请用 q，看某一个对象请用 get")
		}
		if a.Namespace != "" && (a.Resource == "nodes" || a.Resource == "namespaces") {
			return userError("%s 不属于任何命名空间，请去掉 namespace", a.Resource)
		}
	case "get":
		if _, ok := kubeGetResources[a.Resource]; !ok {
			return userError("get 需要 resource：node、workload、pod 之一（单数）")
		}
		if a.Name == "" {
			return userError("get %s 需要 name", a.Resource)
		}
		if a.Resource != "node" && a.Namespace == "" {
			return userError("get %s 需要 namespace", a.Resource)
		}
		if a.Resource == "workload" && a.Kind == "" {
			return userError("get workload 需要 kind：Deployment、StatefulSet、DaemonSet、Job、CronJob 之一")
		}
		if a.Resource == "node" && a.Namespace != "" {
			return userError("节点不属于任何命名空间，请去掉 namespace")
		}
	case "logs":
		if a.Name == "" || a.Namespace == "" {
			return userError("logs 需要 namespace 和 name，指明是哪个 Pod")
		}
		if a.Resource != "" && a.Resource != "pod" && a.Resource != "pods" {
			return userError("logs 只能读 Pod 的日志，resource 请省略或用 pod")
		}
	}
	return nil
}

// ---- talking to the kube routes ----

// kubeGetJSON is t.get, except that a kube.unavailable answer tells the model why: the reason code
// the route puts in params, not only the sentence of the console.
func (t *toolset) kubeGetJSON(ctx context.Context, user auth.User, path string, query url.Values, out any) error {
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(httpapi.WithUser(ctx, user), http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	t.api.ServeHTTP(rec, req)
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec.Code/100 != 2 {
		var body struct {
			Error  string         `json:"error"`
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Error == "" {
			return fmt.Errorf("internal route %s answered %d without a reason", path, rec.Code)
		}
		return &agent.UserError{Message: kubeErrorText(body.Error, body.Code, body.Params)}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		return fmt.Errorf("internal route %s answered something unreadable: %w", path, err)
	}
	return nil
}

// kubeErrorText words a failed route for the model. params are the route's own, e.g.
// {"reason": "unreachable", "detail": "dial tcp ...: i/o timeout"}.
func kubeErrorText(message, code string, params map[string]any) string {
	if len(params) == 0 {
		return message
	}
	var parts []string
	if reason, ok := params["reason"].(string); ok && reason != "" {
		parts = append(parts, "原因代码 "+reason)
	}
	for _, key := range []string{"detail", "resource", "status"} {
		if v, ok := params[key]; ok && fmt.Sprint(v) != "" {
			parts = append(parts, fmt.Sprintf("%s=%v", key, clip(singleLine(fmt.Sprint(v)), maxKubeMessageRunes)))
		}
	}
	if len(parts) == 0 {
		return message
	}
	prefix := message
	if code == "kube.unavailable" {
		prefix += "（集群暂时读不到）"
	}
	return prefix + "：" + strings.Join(parts, "，")
}

// kubeCluster is the part of a cluster the tool needs to find the one a call is about.
type kubeCluster struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (t *toolset) kubeClusterList(ctx context.Context, user auth.User) ([]kubeCluster, error) {
	var resp struct {
		Items []kubeCluster `json:"items"`
	}
	if err := t.kubeGetJSON(ctx, user, "/api/v1/kube/clusters", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// resolveKubeCluster finds the cluster a call is about. With no name it takes the only one there is.
func (t *toolset) resolveKubeCluster(ctx context.Context, user auth.User, ref string) (kubeCluster, error) {
	clusters, err := t.kubeClusterList(ctx, user)
	if err != nil {
		return kubeCluster{}, err
	}
	names := make([]string, 0, len(clusters))
	for _, c := range clusters {
		names = append(names, fmt.Sprintf("%s（编号 %d）", c.Name, c.ID))
	}
	switch {
	case len(clusters) == 0:
		return kubeCluster{}, userError("还没有接入任何 Kubernetes 集群，请管理员先在设置里接入")
	case ref == "" && len(clusters) == 1:
		return clusters[0], nil
	case ref == "":
		return kubeCluster{}, userError("接入了多个集群，请用 cluster 指明是哪个：%s", strings.Join(names, "、"))
	}
	for _, c := range clusters {
		if strings.EqualFold(c.Name, ref) || strconv.FormatInt(c.ID, 10) == ref {
			return c, nil
		}
	}
	return kubeCluster{}, userError("没有名为 %q 的集群，已接入的有：%s", ref, strings.Join(names, "、"))
}

// ---- what the model gets of each answer ----
//
// The routes' answers are decoded as generic JSON and cut down to the fields below, so a field the
// routes add later is not handed to the model until it is listed here. A dotted path reaches into
// an object or, through an array, into each of its elements; a name that ends a path keeps the
// whole value there.

func under(prefix string, paths ...string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = prefix + "." + p
	}
	return out
}

func join(lists ...[]string) []string { return slices.Concat(lists...) }

var (
	kubeConditionFields = []string{"type", "status", "reason", "message"}
	kubeEventFields     = []string{"type", "reason", "message", "object", "count", "last_seen"}
	kubeNodeFields      = []string{"name", "status", "unschedulable", "roles", "version", "internal_ip", "cpu", "memory_bytes", "pod_count", "pressures"}
	kubeWorkloadFields  = []string{"kind", "namespace", "name", "status", "desired", "ready", "images", "restarts", "schedule"}
	// kubePodFields are for a pod in a list; a pod's own detail adds what follows.
	kubePodFields = []string{"namespace", "name", "status", "health", "ready", "total", "restarts", "node", "owner",
		"containers.name", "containers.init", "containers.ready", "containers.restarts", "containers.state", "containers.reason",
		"containers.message", "containers.exit_code", "containers.last_termination.reason", "containers.last_termination.exit_code",
		"containers.last_termination.signal", "containers.last_termination.message", "containers.last_termination.finished_at"}
	kubeContainerResourceFields = under("containers.resources", "requests.cpu", "requests.memory", "limits.cpu", "limits.memory")
	kubePodDetailFields         = join(kubePodFields, []string{"qos", "started_at", "containers.image", "containers.started_at"},
		kubeContainerResourceFields, under("conditions", kubeConditionFields...), under("events", kubeEventFields...))
	kubeEventListFields = join([]string{"namespace"}, kubeEventFields)
	kubeNestedPods      = under("pods", kubePodFields...)
	kubeNestedEvents    = under("events", kubeEventFields...)
	kubeNestedConds     = under("conditions", kubeConditionFields...)

	// kubeFields is keyed by what the model asks for: a plural is a list, a singular a detail.
	kubeFields = map[string][]string{
		"clusters":   {"id", "name", "mode", "device_name", "status", "status_params", "version", "checked_at"},
		"nodes":      kubeNodeFields,
		"namespaces": {"name", "phase"},
		"workloads":  kubeWorkloadFields,
		"pods":       kubePodFields,
		"services":   {"namespace", "name", "type", "cluster_ip", "external_ips", "ports", "pods_ready", "pods_total"},
		"ingresses":  {"namespace", "name", "class", "rules", "addresses"},
		"events":     kubeEventListFields,
		"node":       join(kubeNodeFields, kubeNestedConds, under("taints", "key", "value", "effect"), kubeNestedPods, kubeNestedEvents),
		"workload": join(kubeWorkloadFields, []string{"strategy"}, kubeNestedConds, kubeNestedPods,
			under("pods", kubeContainerResourceFields...), kubeNestedEvents),
		"pod": kubePodDetailFields,
		"overview": join([]string{"version", "nodes", "namespaces", "pods", "workloads", "cpu_cores", "memory_bytes", "warning_count", "missing", "truncated"},
			under("unhealthy", kubeWorkloadFields...), under("restarting", kubePodFields...), under("warnings", kubeEventListFields...)),
	}

	// kubeBad says which items of a list the summary counts as abnormal.
	kubeBad = map[string]func(map[string]any) bool{
		"nodes": func(n map[string]any) bool {
			return kubeStr(n, "status") != "ready" || len(kubeList(n, "pressures")) > 0
		},
		"namespaces": func(n map[string]any) bool { return kubeStr(n, "phase") != "Active" },
		"workloads": func(w map[string]any) bool {
			return slices.Contains([]string{"down", "degraded", "failed"}, kubeStr(w, "status"))
		},
		"pods":   func(p map[string]any) bool { return slices.Contains([]string{"warn", "error"}, kubeStr(p, "health")) },
		"events": func(e map[string]any) bool { return kubeStr(e, "type") == "Warning" },
	}
)

func kubeStr(m map[string]any, key string) string { s, _ := m[key].(string); return s }
func kubeNum(m map[string]any, key string) int    { f, _ := m[key].(float64); return int(f) }
func kubeList(m map[string]any, key string) []any { l, _ := m[key].([]any); return l }

func kubeMessage(s string) string {
	return clip(singleLine(redact.EvidenceText(s)), maxKubeMessageRunes)
}

// pick copies the parts of v that paths name; null and empty strings are left out.
func (t *toolset) pick(v any, paths []string) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = t.pick(e, paths)
		}
		return out
	case map[string]any:
		rests := map[string][]string{}
		for _, p := range paths {
			head, rest, _ := strings.Cut(p, ".")
			rests[head] = append(rests[head], rest)
		}
		out := map[string]any{}
		for key, rest := range rests {
			value := x[key]
			switch {
			case value == nil || value == "":
			case slices.Contains(rest, ""):
				out[key] = t.leaf(key, value)
			default:
				out[key] = t.pick(value, rest)
			}
		}
		return out
	}
	return v
}

// leaf words a kept value for the model: messages are cut short, timestamps are in the caller's zone.
func (t *toolset) leaf(key string, value any) any {
	s, ok := value.(string)
	if !ok {
		return value
	}
	if key == "message" {
		return kubeMessage(s)
	}
	if strings.HasSuffix(key, "_at") || key == "last_seen" || key == "since" {
		if at, err := time.Parse(time.RFC3339, s); err == nil {
			return t.formatTime(at)
		}
	}
	return value
}

// problemContainers keeps, in each pod of pods, only the containers that show a problem: not ready,
// restarted, waiting, or ended badly. A pod's own detail is not passed through here.
func problemContainers(pods any) {
	list, _ := pods.([]any)
	for _, p := range list {
		pod, _ := p.(map[string]any)
		var keep []any
		for _, c := range kubeList(pod, "containers") {
			if c, _ := c.(map[string]any); containerHasProblem(c) {
				keep = append(keep, c)
			}
		}
		if len(keep) == 0 {
			delete(pod, "containers")
		} else {
			pod["containers"] = keep
		}
	}
}

func containerHasProblem(c map[string]any) bool {
	switch {
	case kubeNum(c, "restarts") > 0, c["last_termination"] != nil, kubeStr(c, "state") == "waiting":
		return true
	case kubeStr(c, "state") == "terminated":
		return kubeStr(c, "reason") != "Completed"
	}
	return c["ready"] != true && c["init"] != true
}

// kubeFit marshals out with every array named in caps cut to at most keep entries, and lets keep
// shrink until the result fits maxKubeContent. A cut array says its full length in <name>_total and
// the result says truncated, preserving any resource names already there. It reports whether anything was cut.
func kubeFit(out map[string]any, caps []string, keep, reserve int) (string, bool, error) {
	full := map[string][]any{}
	for _, key := range caps {
		if l := kubeList(out, key); l != nil {
			full[key] = l
		}
	}
	for {
		cut := false
		for key, l := range full {
			if len(l) > keep {
				out[key], out[key+"_total"], cut = l[:keep], len(l), true
			}
		}
		if cut && len(kubeList(out, "truncated")) == 0 {
			out["truncated"] = true
		}
		content, err := marshal(out)
		if err != nil || len(content) <= maxKubeContent-reserve || keep == 0 {
			return content, cut, err
		}
		keep = keep * 3 / 4
	}
}

// ---- clusters, overview, list, get ----

func (t *toolset) kubeClusters(ctx context.Context, user auth.User) (agent.ToolResult, error) {
	var body map[string]any
	if err := t.kubeGetJSON(ctx, user, "/api/v1/kube/clusters", nil, &body); err != nil {
		return agent.ToolResult{}, err
	}
	rows := t.pick(kubeList(body, "items"), kubeFields["clusters"]).([]any)
	if len(rows) == 0 {
		return result(map[string]any{"total": 0, "clusters": rows, "note": "还没有接入任何集群。"}, "没有接入任何 Kubernetes 集群")
	}
	good := 0
	for _, r := range rows {
		row := r.(map[string]any)
		switch kubeStr(row, "status") {
		case "":
			row["status"] = "untested"
		case "ok":
			good++
		}
	}
	out := map[string]any{
		"total": len(rows), "clusters": rows,
		"note": "status 是最近一次连接测试的结果：ok 正常，untested 还没测过，其余是失败的原因代码。",
	}
	return result(out, fmt.Sprintf("已接入 %d 个集群，%d 个连接正常", len(rows), good))
}

func (t *toolset) kubeOverview(ctx context.Context, user auth.User, c kubeCluster, base string) (agent.ToolResult, error) {
	var body map[string]any
	if err := t.kubeGetJSON(ctx, user, base+"/overview", nil, &body); err != nil {
		return agent.ToolResult{}, err
	}
	problemContainers(body["restarting"])
	out := t.pick(body, kubeFields["overview"]).(map[string]any)
	out["cluster"] = c.Name
	partial := len(kubeList(body, "truncated")) > 0
	var notes []string
	if missing, _ := body["missing"].(map[string]any); len(missing) > 0 {
		notes = append(notes, "missing 列出的资源读不到，对应的数量和列表为 null 或缺席，表示未知，不能据此断定没有异常。")
	}
	if partial {
		notes = append(notes, "truncated 列出的资源超过单次读取上限，相关数量只是下限，健康汇总和异常列表是部分结果，不能据此断定没有异常。")
	}
	if len(notes) > 0 {
		out["note"] = strings.Join(notes, "")
	}
	content, _, err := kubeFit(out, []string{"unhealthy", "restarting", "warnings"}, maxKubeOverviewRows, 0)
	if err != nil {
		return agent.ToolResult{}, err
	}
	summary := "集群 " + c.Name + " 的概览"
	if pods, ok := body["pods"].(map[string]any); ok {
		summary += fmt.Sprintf("（Pod %d 个，%d 个异常）", kubeNum(pods, "total"), kubeNum(pods, "unhealthy"))
	}
	if partial {
		summary += "，部分结果"
	}
	return agent.ToolResult{Content: content, Summary: summary}, nil
}

func (t *toolset) kubeListOf(ctx context.Context, user auth.User, c kubeCluster, base string, a kubeArgs) (agent.ToolResult, error) {
	limit := defaultKubeLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	for key, value := range map[string]string{"namespace": a.Namespace, "q": a.Q, "kind": a.Kind, "status": a.Status, "node": a.Node, "health": a.Health, "type": a.Type} {
		if value != "" {
			q.Set(key, value)
		}
	}
	var body map[string]any
	if err := t.kubeGetJSON(ctx, user, base+"/"+a.Resource, q, &body); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Resource == "pods" {
		problemContainers(body["items"])
	}
	apiTotal, apiCut := kubeNum(body, "total"), body["truncated"] == true
	out := map[string]any{
		"cluster": c.Name, "resource": a.Resource, "total": apiTotal, "truncated": apiCut,
		"items": t.pick(kubeList(body, "items"), kubeFields[a.Resource]),
	}
	if missing := body["missing"]; missing != nil { // kinds the cluster could not list
		out["missing"] = missing
	}
	fetched := len(kubeList(body, "items"))
	_, sizeCut, err := kubeFit(out, []string{"items"}, fetched, kubeListReserve)
	if err != nil {
		return agent.ToolResult{}, err
	}
	items := kubeList(out, "items")
	delete(out, "items_total")
	out["returned"] = len(items)
	var notes []string
	if apiCut {
		notes = append(notes, "集群里的对象多于平台一次读取的上限，total 只是下限")
	}
	if sizeCut {
		notes = append(notes, fmt.Sprintf("结果超过大小上限，只保留了前 %d 条（接口返回 %d 条，共 %d 条），请加 namespace、q 或筛选条件缩小范围", len(items), fetched, apiTotal))
	} else if apiTotal > fetched {
		notes = append(notes, fmt.Sprintf("只返回了前 %d 条，共 %d 条，请加筛选条件缩小范围", fetched, apiTotal))
	}
	if len(notes) > 0 {
		out["note"] = strings.Join(notes, "；")
	}
	label := kubeListResources[a.Resource]
	summary := fmt.Sprintf("集群 %s 的 %s（%d 个）", c.Name, label, apiTotal)
	if bad := kubeBad[a.Resource]; bad != nil {
		abnormal := 0
		for _, item := range items {
			if bad(item.(map[string]any)) {
				abnormal++
			}
		}
		summary = fmt.Sprintf("集群 %s 的 %s（%d 个，%d 个异常）", c.Name, label, apiTotal, abnormal)
		if len(items) < apiTotal {
			summary = fmt.Sprintf("集群 %s 的 %s（共 %d 个，返回 %d 个，其中 %d 个异常）", c.Name, label, apiTotal, len(items), abnormal)
		}
	}
	content, err := marshal(out)
	return agent.ToolResult{Content: content, Summary: summary}, err
}

func (t *toolset) kubeGetOne(ctx context.Context, user auth.User, c kubeCluster, base string, a kubeArgs) (agent.ToolResult, error) {
	esc := url.PathEscape
	path := base + "/pods/" + esc(a.Namespace) + "/" + esc(a.Name)
	switch a.Resource {
	case "node":
		path = base + "/nodes/" + esc(a.Name)
	case "workload":
		path = base + "/workloads/" + esc(a.Kind) + "/" + esc(a.Namespace) + "/" + esc(a.Name)
	}
	var body map[string]any
	if err := t.kubeGetJSON(ctx, user, path, nil, &body); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Resource == "node" {
		problemContainers(body["pods"])
	}
	out := t.pick(body, kubeFields[a.Resource]).(map[string]any)
	out["cluster"] = c.Name
	content, _, err := kubeFit(out, []string{"pods", "events"}, maxKubeNested, 0)
	if err != nil {
		return agent.ToolResult{}, err
	}
	name := kubeStr(body, "name")
	var summary string
	switch a.Resource {
	case "node":
		summary = fmt.Sprintf("集群 %s 的节点 %s：%s，上面 %d 个 Pod", c.Name, name, kubeStr(body, "status"), len(kubeList(body, "pods")))
	case "workload":
		summary = fmt.Sprintf("集群 %s 的 %s %s/%s：%s，就绪 %d/%d", c.Name, a.Kind, a.Namespace, name, kubeStr(body, "status"), kubeNum(body, "ready"), kubeNum(body, "desired"))
	default:
		summary = fmt.Sprintf("集群 %s 的 Pod %s/%s：%s，重启 %d 次", c.Name, a.Namespace, name, kubeStr(body, "status"), kubeNum(body, "restarts"))
	}
	return agent.ToolResult{Content: content, Summary: summary}, nil
}

// ---- logs ----

func (t *toolset) kubeLogs(ctx context.Context, user auth.User, c kubeCluster, base string, a kubeArgs) (agent.ToolResult, error) {
	tail := defaultKubeTail
	if a.Tail != nil {
		tail = *a.Tail
	}
	q := url.Values{"tail": {strconv.Itoa(tail)}}
	if a.Container != "" {
		q.Set("container", a.Container)
	}
	if a.Previous {
		q.Set("previous", "true")
	}
	var logs struct {
		Container string `json:"container"`
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	path := base + "/pods/" + url.PathEscape(a.Namespace) + "/" + url.PathEscape(a.Name) + "/logs"
	if err := t.kubeGetJSON(ctx, user, path, q, &logs); err != nil {
		return agent.ToolResult{}, err
	}
	text, cut := tailKubeLog(redact.EvidenceText(logs.Text), maxKubeLogBytes)
	lines := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		lines++
	}
	var notes []string
	if cut {
		notes = append(notes, fmt.Sprintf("日志超过 %d KB，只保留了最后的 %d 行，更早的部分被截掉了", maxKubeLogBytes>>10, lines))
	}
	if logs.Truncated {
		notes = append(notes, "平台读取日志已到上限，返回的行数可能少于 tail")
	}
	if text == "" {
		notes = append(notes, "这个容器没有日志输出")
	}
	out := struct {
		Cluster       string `json:"cluster"`
		Pod           string `json:"pod"`
		Container     string `json:"container"`
		Previous      bool   `json:"previous"`
		RequestedTail int    `json:"requested_tail"`
		Lines         int    `json:"lines"`
		Truncated     bool   `json:"truncated"`
		Note          string `json:"note,omitempty"`
		Text          string `json:"text"`
	}{c.Name, a.Namespace + "/" + a.Name, logs.Container, a.Previous, tail, lines, cut || logs.Truncated, strings.Join(notes, "；"), text}
	which := "日志"
	if a.Previous {
		which = "上一次运行的日志"
	}
	return result(out, fmt.Sprintf("集群 %s 的 Pod %s/%s %s（%d 行）", c.Name, a.Namespace, a.Name, which, lines))
}

// tailKubeLog keeps the last max bytes of text, starting at a line start and a whole character.
func tailKubeLog(text string, max int) (string, bool) {
	if len(text) <= max {
		return text, false
	}
	text = text[len(text)-max:]
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	if i := strings.IndexByte(text, '\n'); i >= 0 && i < len(text)-1 {
		text = text[i+1:]
	}
	return text, true
}
