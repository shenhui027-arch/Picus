package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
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
	// kubeListOverhead is reserved for the fields around the items of a list.
	kubeListOverhead = 1 << 10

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
    "action": {"type": "string", "enum": ["clusters", "overview", "list", "get", "logs"], "description": "做什么。clusters：列出已接入的 Kubernetes 集群及连接状态；overview：集群概览（节点、Pod、工作负载的数量与健康、异常工作负载、重启最多的 Pod、最近的 Warning 事件）；list：列出一种资源，要给 resource；get：看一个对象的详情和最近事件，要给 resource 和 name；logs：读一个 Pod 的日志尾部，要给 namespace 和 name。"},
    "cluster": {"type": "string", "description": "集群名称（不区分大小写）或编号。只接入了一个集群时可以不填；不确定有哪些集群时先用 action=clusters。"},
    "resource": {"type": "string", "enum": ["nodes", "namespaces", "workloads", "pods", "services", "ingresses", "events", "node", "workload", "pod"], "description": "action=list 时用复数形式：nodes、namespaces、workloads、pods、services、ingresses、events；action=get 时用单数形式：node、workload、pod。"},
    "namespace": {"type": "string", "description": "命名空间。list 时只看这个命名空间（nodes、namespaces 不支持）；get workload / get pod 与 logs 时必填。"},
    "name": {"type": "string", "description": "对象名称。get 与 logs 时必填；list 时不要用，按名称找请用 q。"},
    "kind": {"type": "string", "enum": ["Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"], "description": "工作负载的类型。get workload 时必填；list workloads 时可用来只看一种。"},
    "q": {"type": "string", "description": "list 时按名称做不区分大小写的子串过滤（events 还会匹配原因和消息）。"},
    "health": {"type": "string", "enum": ["ok", "warn", "error", "done", "unhealthy"], "description": "只在 list pods 时用：按健康度筛选。error 是失败或容器在崩溃、拉不到镜像，warn 是 Pending、未就绪、终止中，done 是已完成，unhealthy 是 warn 加 error。找有问题的 Pod 用 unhealthy。"},
    "status": {"type": "string", "enum": ["unhealthy"], "description": "只在 list workloads 时用：unhealthy 只留宕机、降级或失败的工作负载。"},
    "node": {"type": "string", "description": "只在 list pods 时用：只看跑在这个节点上的 Pod。"},
    "type": {"type": "string", "enum": ["Warning", "Normal"], "description": "只在 list events 时用：按事件类型筛选。排查问题通常只看 Warning。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "list 最多返回多少条，默认 30，上限 100。结果带 total 和 truncated，超出时请加筛选条件而不是翻页。"},
    "container": {"type": "string", "description": "只在 logs 时用：容器名。Pod 只有一个容器时可以不填。"},
    "tail": {"type": "integer", "minimum": 1, "maximum": 500, "description": "只在 logs 时用：读最后多少行，默认 100，上限 500。"},
    "previous": {"type": "boolean", "description": "只在 logs 时用：true 读容器上一次运行（崩溃重启前）的日志。排查反复重启、CrashLoopBackOff 时用，当前这次日志往往还是空的或只有启动几行。"}
  }
}`

func (t *toolset) queryKube() agent.Tool {
	return tool("query_kube",
		"查询已接入的 Kubernetes 集群（只读，不会改动集群）。"+
			"action=clusters 列出集群和连接状态；overview 看集群概览；list 列出节点、命名空间、工作负载、Pod、Service、Ingress 或事件；"+
			"get 看一个节点、工作负载或 Pod 的详情和最近事件；logs 读 Pod 日志的尾部（previous=true 读上一次运行的）。"+
			"何时用：Pod 反复重启、CrashLoopBackOff、OOMKilled、起不来、镜像拉取失败、节点异常、工作负载副本不足等 Kubernetes 层面的问题。"+
			"Pod 的状态、重启次数、容器上次终止的原因与退出码都在 list pods 或 get pod 里；找有问题的 Pod 用 list pods health=unhealthy。"+
			"注意：不返回 Secret 的内容，也不返回环境变量和注解；列表和日志有大小上限，超出时结果里 truncated 为 true，请用 namespace、q、筛选条件缩小范围。"+
			"集群读不到时会如实给出原因代码，查不到的内容如实告诉用户，不要凭印象推测。",
		kubeSchema, t.runKube)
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
		return t.kubeList(ctx, user, cluster, base, a)
	case "get":
		return t.kubeGetOne(ctx, user, cluster, base, a)
	default:
		return t.kubeLogs(ctx, user, cluster, base, a)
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

type kubeCluster struct {
	ID           int64          `json:"id"`
	Name         string         `json:"name"`
	Mode         string         `json:"mode"`
	DeviceName   string         `json:"device_name"`
	Status       string         `json:"status"`
	StatusParams map[string]any `json:"status_params"`
	Version      string         `json:"version"`
	CheckedAt    *time.Time     `json:"checked_at"`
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

func (t *toolset) kubeClusters(ctx context.Context, user auth.User) (agent.ToolResult, error) {
	clusters, err := t.kubeClusterList(ctx, user)
	if err != nil {
		return agent.ToolResult{}, err
	}
	type row struct {
		ID           int64          `json:"id"`
		Name         string         `json:"name"`
		Mode         string         `json:"mode"`
		Device       string         `json:"device,omitempty"`
		Status       string         `json:"status"`
		StatusParams map[string]any `json:"status_params,omitempty"`
		Version      string         `json:"version,omitempty"`
		CheckedAt    string         `json:"checked_at,omitempty"`
	}
	out := struct {
		Total    int    `json:"total"`
		Clusters []row  `json:"clusters"`
		Note     string `json:"note,omitempty"`
	}{Total: len(clusters), Clusters: []row{}}
	good := 0
	for _, c := range clusters {
		status := c.Status
		switch status {
		case "":
			status = "untested"
		case "ok":
			good++
		}
		out.Clusters = append(out.Clusters, row{c.ID, c.Name, c.Mode, c.DeviceName, status, c.StatusParams, c.Version, t.formatTimePtr(c.CheckedAt)})
	}
	if len(clusters) == 0 {
		out.Note = "还没有接入任何集群。"
		return result(out, "没有接入任何 Kubernetes 集群")
	}
	out.Note = "status 是最近一次连接测试的结果：ok 正常，untested 还没测过，其余是失败的原因代码。"
	return result(out, fmt.Sprintf("已接入 %d 个集群，%d 个连接正常", len(clusters), good))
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

// ---- views as the routes answer them (only the fields the tool reads) ----

type kubePage[T any] struct {
	Items     []T  `json:"items"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

type kubeCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type kubeTermination struct {
	Reason     string     `json:"reason"`
	ExitCode   int32      `json:"exit_code"`
	Signal     int32      `json:"signal"`
	Message    string     `json:"message"`
	FinishedAt *time.Time `json:"finished_at"`
}

type kubeContainer struct {
	Name            string           `json:"name"`
	Image           string           `json:"image"`
	Init            bool             `json:"init"`
	Ready           bool             `json:"ready"`
	Restarts        int32            `json:"restarts"`
	State           string           `json:"state"`
	Reason          string           `json:"reason"`
	Message         string           `json:"message"`
	ExitCode        *int32           `json:"exit_code"`
	StartedAt       *time.Time       `json:"started_at"`
	LastTermination *kubeTermination `json:"last_termination"`
}

type kubePod struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Health    string `json:"health"`
	Ready     int    `json:"ready"`
	Total     int    `json:"total"`
	Restarts  int32  `json:"restarts"`
	Node      string `json:"node"`
	Owner     *struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"owner"`
	Containers []kubeContainer `json:"containers"`
	QoS        string          `json:"qos"`
	StartedAt  *time.Time      `json:"started_at"`
}

type kubeEvent struct {
	Namespace string `json:"namespace"`
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Object    struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"object"`
	Count    int32      `json:"count"`
	LastSeen *time.Time `json:"last_seen"`
}

type kubeNode struct {
	Name          string   `json:"name"`
	Status        string   `json:"status"`
	Unschedulable bool     `json:"unschedulable"`
	Roles         []string `json:"roles"`
	Version       string   `json:"version"`
	InternalIP    string   `json:"internal_ip"`
	CPU           string   `json:"cpu"`
	MemoryBytes   int64    `json:"memory_bytes"`
	PodCount      *int     `json:"pod_count"`
	Pressures     []string `json:"pressures"`
}

type kubeWorkload struct {
	Kind      string   `json:"kind"`
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	Status    string   `json:"status"`
	Desired   int32    `json:"desired"`
	Ready     int32    `json:"ready"`
	Images    []string `json:"images"`
	Restarts  *int32   `json:"restarts"`
	Schedule  string   `json:"schedule"`
}

// ---- compact shapes handed to the model ----

type kubeTerminationRow struct {
	Reason     string `json:"reason"`
	ExitCode   int32  `json:"exit_code"`
	Signal     int32  `json:"signal,omitempty"`
	Message    string `json:"message,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type kubeContainerRow struct {
	Name            string              `json:"name"`
	Image           string              `json:"image,omitempty"`
	Init            bool                `json:"init,omitempty"`
	Ready           bool                `json:"ready"`
	Restarts        int32               `json:"restarts"`
	State           string              `json:"state,omitempty"`
	Reason          string              `json:"reason,omitempty"`
	Message         string              `json:"message,omitempty"`
	ExitCode        *int32              `json:"exit_code,omitempty"`
	StartedAt       string              `json:"started_at,omitempty"`
	LastTermination *kubeTerminationRow `json:"last_termination,omitempty"`
}

type kubePodRow struct {
	Namespace  string             `json:"namespace"`
	Name       string             `json:"name"`
	Status     string             `json:"status"`
	Health     string             `json:"health"`
	Ready      int                `json:"ready"`
	Total      int                `json:"total"`
	Restarts   int32              `json:"restarts"`
	Node       string             `json:"node,omitempty"`
	Owner      string             `json:"owner,omitempty"`
	QoS        string             `json:"qos,omitempty"`
	Containers []kubeContainerRow `json:"containers,omitempty"`
}

type kubeEventRow struct {
	Type     string `json:"type"`
	Reason   string `json:"reason"`
	Message  string `json:"message"`
	Object   string `json:"object"`
	Count    int32  `json:"count"`
	LastSeen string `json:"last_seen,omitempty"`
}

type kubeConditionRow struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

func kubeMessage(s string) string { return clip(singleLine(s), maxKubeMessageRunes) }

// podRow boils a pod down. In a list only the containers that show a problem are kept (not ready,
// restarted, waiting, ended badly); in a detail every container is, with its image and start time.
func (t *toolset) podRow(p kubePod, detail bool) kubePodRow {
	row := kubePodRow{
		Namespace: p.Namespace, Name: p.Name, Status: p.Status, Health: p.Health,
		Ready: p.Ready, Total: p.Total, Restarts: p.Restarts, Node: p.Node,
	}
	if p.Owner != nil {
		row.Owner = p.Owner.Kind + "/" + p.Owner.Name
	}
	if detail {
		row.QoS = p.QoS
	}
	for _, c := range p.Containers {
		if !detail && !containerHasProblem(c) {
			continue
		}
		cr := kubeContainerRow{
			Name: c.Name, Init: c.Init, Ready: c.Ready, Restarts: c.Restarts, State: c.State,
			Reason: c.Reason, Message: kubeMessage(c.Message), ExitCode: c.ExitCode,
		}
		if detail {
			cr.Image = c.Image
			cr.StartedAt = t.formatTimePtr(c.StartedAt)
		}
		if lt := c.LastTermination; lt != nil {
			cr.LastTermination = &kubeTerminationRow{lt.Reason, lt.ExitCode, lt.Signal, kubeMessage(lt.Message), t.formatTimePtr(lt.FinishedAt)}
		}
		row.Containers = append(row.Containers, cr)
	}
	return row
}

func containerHasProblem(c kubeContainer) bool {
	switch {
	case c.Restarts > 0, c.LastTermination != nil, c.State == "waiting":
		return true
	case c.State == "terminated":
		return c.Reason != "Completed"
	}
	return !c.Ready && !c.Init
}

func (t *toolset) eventRow(e kubeEvent) kubeEventRow {
	return kubeEventRow{
		Type: e.Type, Reason: e.Reason, Message: kubeMessage(e.Message), Object: e.Object.Kind + "/" + e.Object.Name,
		Count: e.Count, LastSeen: t.formatTimePtr(e.LastSeen),
	}
}

func (t *toolset) eventRows(events []kubeEvent) []kubeEventRow {
	rows := make([]kubeEventRow, 0, len(events))
	for _, e := range events {
		rows = append(rows, t.eventRow(e))
	}
	return rows
}

func conditionRows(conditions []kubeCondition) []kubeConditionRow {
	rows := make([]kubeConditionRow, 0, len(conditions))
	for _, c := range conditions {
		rows = append(rows, kubeConditionRow{c.Type, c.Status, c.Reason, kubeMessage(c.Message)})
	}
	return rows
}

func (t *toolset) podRows(pods []kubePod, keep int) []kubePodRow {
	rows := make([]kubePodRow, 0, min(len(pods), keep))
	for i, p := range pods {
		if i >= keep {
			break
		}
		rows = append(rows, t.podRow(p, false))
	}
	return rows
}

func (w kubeWorkload) row() map[string]any {
	row := map[string]any{
		"kind": w.Kind, "namespace": w.Namespace, "name": w.Name, "status": w.Status,
		"desired": w.Desired, "ready": w.Ready, "images": w.Images,
	}
	if w.Restarts != nil {
		row["restarts"] = *w.Restarts
	}
	if w.Schedule != "" {
		row["schedule"] = w.Schedule
	}
	return row
}

func (n kubeNode) row() map[string]any {
	row := map[string]any{
		"name": n.Name, "status": n.Status, "roles": n.Roles, "version": n.Version, "internal_ip": n.InternalIP,
		"cpu": n.CPU, "memory_bytes": n.MemoryBytes, "pressures": n.Pressures,
	}
	if n.Unschedulable {
		row["unschedulable"] = true
	}
	if n.PodCount != nil {
		row["pod_count"] = *n.PodCount
	}
	return row
}

// ---- overview ----

func (t *toolset) kubeOverview(ctx context.Context, user auth.User, c kubeCluster, base string) (agent.ToolResult, error) {
	var ov struct {
		Version    string `json:"version"`
		Nodes      *struct{ Total, Healthy int }
		Namespaces *int `json:"namespaces"`
		Pods       *struct {
			Total, Running, Pending, Failed, Succeeded, Unhealthy int
		}
		Workloads map[string]*struct{ Total, Healthy int } `json:"workloads"`
		CPUCores  *float64                                 `json:"cpu_cores"`
		MemoryB   *int64                                   `json:"memory_bytes"`
		Unhealthy []kubeWorkload                           `json:"unhealthy"`
		// Restarting are the pods with the most restarts or in an error state.
		Restarting   []kubePod   `json:"restarting"`
		Warnings     []kubeEvent `json:"warnings"`
		WarningCount *int        `json:"warning_count"`
		Missing      map[string]struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		} `json:"missing"`
	}
	if err := t.kubeGetJSON(ctx, user, base+"/overview", nil, &ov); err != nil {
		return agent.ToolResult{}, err
	}
	type tally struct {
		Total   int `json:"total"`
		Healthy int `json:"healthy"`
	}
	type podTally struct {
		Total     int `json:"total"`
		Running   int `json:"running"`
		Pending   int `json:"pending"`
		Failed    int `json:"failed"`
		Succeeded int `json:"succeeded"`
		Unhealthy int `json:"unhealthy"`
	}
	build := func(keep int) any {
		out := struct {
			Cluster      string                    `json:"cluster"`
			Version      string                    `json:"version,omitempty"`
			Nodes        *tally                    `json:"nodes,omitempty"`
			Namespaces   *int                      `json:"namespaces,omitempty"`
			Pods         *podTally                 `json:"pods,omitempty"`
			Workloads    map[string]tally          `json:"workloads,omitempty"`
			CPUCores     any                       `json:"cpu_cores,omitempty"`
			MemoryBytes  *int64                    `json:"memory_bytes,omitempty"`
			Unhealthy    []map[string]any          `json:"unhealthy_workloads"`
			Restarting   []kubePodRow              `json:"restarting_pods"`
			Warnings     []kubeEventRow            `json:"recent_warnings"`
			WarningCount *int                      `json:"warning_count_last_hour,omitempty"`
			Missing      map[string]map[string]any `json:"missing,omitempty"`
			Truncated    bool                      `json:"truncated,omitempty"`
		}{
			Cluster: c.Name, Version: ov.Version, Namespaces: ov.Namespaces, MemoryBytes: ov.MemoryB,
			WarningCount: ov.WarningCount, Unhealthy: []map[string]any{}, Warnings: []kubeEventRow{},
		}
		if ov.Nodes != nil {
			out.Nodes = &tally{ov.Nodes.Total, ov.Nodes.Healthy}
		}
		if p := ov.Pods; p != nil {
			out.Pods = &podTally{p.Total, p.Running, p.Pending, p.Failed, p.Succeeded, p.Unhealthy}
		}
		if len(ov.Workloads) > 0 {
			out.Workloads = map[string]tally{}
			for kind, w := range ov.Workloads {
				if w != nil {
					out.Workloads[kind] = tally{w.Total, w.Healthy}
				}
			}
		}
		if ov.CPUCores != nil {
			out.CPUCores = numberPtr(ov.CPUCores)
		}
		for i, w := range ov.Unhealthy {
			if i < keep {
				out.Unhealthy = append(out.Unhealthy, w.row())
			}
		}
		out.Restarting = t.podRows(ov.Restarting, keep)
		events := ov.Warnings
		if len(events) > keep {
			events = events[:keep]
		}
		out.Warnings = t.eventRows(events)
		out.Truncated = len(ov.Unhealthy) > keep || len(ov.Restarting) > keep || len(ov.Warnings) > keep
		if len(ov.Missing) > 0 {
			out.Missing = map[string]map[string]any{}
			for resource, r := range ov.Missing {
				m := map[string]any{"reason": r.Code}
				if len(r.Params) > 0 {
					m["params"] = r.Params
				}
				out.Missing[resource] = m
			}
		}
		return out
	}
	content, err := fitKube(maxKubeOverviewRows, build)
	if err != nil {
		return agent.ToolResult{}, err
	}
	summary := "集群 " + c.Name + " 的概览"
	if ov.Pods != nil {
		summary += fmt.Sprintf("（Pod %d 个，%d 个异常）", ov.Pods.Total, ov.Pods.Unhealthy)
	}
	return agent.ToolResult{Content: content, Summary: summary}, nil
}

// fitKube marshals what build makes with at most keep nested entries and halves keep until the
// result fits maxKubeContent. build marks its output truncated when it cut something.
func fitKube(keep int, build func(keep int) any) (string, error) {
	for {
		content, err := marshal(build(keep))
		if err != nil {
			return "", err
		}
		if len(content) <= maxKubeContent || keep == 0 {
			return content, nil
		}
		keep /= 2
	}
}

// ---- list ----

func (t *toolset) kubeList(ctx context.Context, user auth.User, c kubeCluster, base string, a kubeArgs) (agent.ToolResult, error) {
	limit := defaultKubeLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	set := func(key, value string) {
		if value != "" {
			q.Set(key, value)
		}
	}
	set("namespace", a.Namespace)
	set("q", a.Q)
	path := base + "/" + a.Resource
	label := kubeListResources[a.Resource]
	switch a.Resource {
	case "nodes":
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, func(n kubeNode) any { return n.row() },
			func(n kubeNode) bool { return n.Status != "ready" || len(n.Pressures) > 0 })
	case "namespaces":
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, func(n kubeNamespace) any { return n },
			func(n kubeNamespace) bool { return n.Phase != "Active" })
	case "workloads":
		set("kind", a.Kind)
		set("status", a.Status)
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, func(w kubeWorkload) any { return w.row() },
			func(w kubeWorkload) bool {
				switch w.Status {
				case "down", "degraded", "failed":
					return true
				}
				return false
			})
	case "pods":
		set("node", a.Node)
		set("health", a.Health)
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, func(p kubePod) any { return t.podRow(p, false) },
			func(p kubePod) bool { return p.Health == "warn" || p.Health == "error" })
	case "services":
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, kubeServiceRow, nil)
	case "ingresses":
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, kubeIngressRow, nil)
	default: // events
		set("type", a.Type)
		return kubeListOf(ctx, t, user, c, a.Resource, label, path, q, func(e kubeEvent) any { return t.eventRow(e) },
			func(e kubeEvent) bool { return e.Type == "Warning" })
	}
}

type kubeNamespace struct {
	Name  string `json:"name"`
	Phase string `json:"phase"`
}

type kubeService struct {
	Namespace   string   `json:"namespace"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	ClusterIP   string   `json:"cluster_ip"`
	ExternalIPs []string `json:"external_ips"`
	Ports       []struct {
		Port       int32  `json:"port"`
		TargetPort string `json:"target_port"`
		NodePort   int32  `json:"node_port"`
		Protocol   string `json:"protocol"`
	} `json:"ports"`
	PodsReady *int `json:"pods_ready"`
	PodsTotal *int `json:"pods_total"`
}

func kubeServiceRow(s kubeService) any {
	ports := make([]string, 0, len(s.Ports))
	for _, p := range s.Ports {
		text := fmt.Sprintf("%d->%s/%s", p.Port, p.TargetPort, p.Protocol)
		if p.NodePort != 0 {
			text += fmt.Sprintf("(node %d)", p.NodePort)
		}
		ports = append(ports, text)
	}
	row := map[string]any{"namespace": s.Namespace, "name": s.Name, "type": s.Type, "cluster_ip": s.ClusterIP, "ports": ports}
	if len(s.ExternalIPs) > 0 {
		row["external_ips"] = s.ExternalIPs
	}
	if s.PodsReady != nil && s.PodsTotal != nil {
		row["pods_ready"], row["pods_total"] = *s.PodsReady, *s.PodsTotal
	}
	return row
}

type kubeIngress struct {
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	Class     string   `json:"class"`
	Addresses []string `json:"addresses"`
	Rules     []struct {
		Host    string `json:"host"`
		Path    string `json:"path"`
		Service string `json:"service"`
		Port    string `json:"port"`
	} `json:"rules"`
}

func kubeIngressRow(i kubeIngress) any {
	rules := make([]string, 0, len(i.Rules))
	for _, r := range i.Rules {
		rules = append(rules, fmt.Sprintf("%s%s -> %s:%s", r.Host, r.Path, r.Service, r.Port))
	}
	return map[string]any{"namespace": i.Namespace, "name": i.Name, "class": i.Class, "rules": rules, "addresses": i.Addresses}
}

type kubeListOut struct {
	Cluster   string            `json:"cluster"`
	Resource  string            `json:"resource"`
	Total     int               `json:"total"`
	Returned  int               `json:"returned"`
	Truncated bool              `json:"truncated"`
	Note      string            `json:"note,omitempty"`
	Items     []json.RawMessage `json:"items"`
}

// kubeListOf reads one list route and packs it: total and the route's truncated flag always, and
// as many items as fit in maxKubeContent. bad marks the items counted as abnormal in the summary.
func kubeListOf[T any](ctx context.Context, t *toolset, user auth.User, c kubeCluster, resource, label, path string,
	q url.Values, convert func(T) any, bad func(T) bool) (agent.ToolResult, error) {
	var page kubePage[T]
	if err := t.kubeGetJSON(ctx, user, path, q, &page); err != nil {
		return agent.ToolResult{}, err
	}
	out := kubeListOut{Cluster: c.Name, Resource: resource, Total: page.Total, Truncated: page.Truncated, Items: []json.RawMessage{}}
	size, abnormal, apiCut := kubeListOverhead, 0, page.Truncated
	sizeCut := false
	for _, item := range page.Items {
		encoded, err := marshal(convert(item))
		if err != nil {
			return agent.ToolResult{}, err
		}
		if size+len(encoded)+1 > maxKubeContent {
			sizeCut = true
			break
		}
		size += len(encoded) + 1
		out.Items = append(out.Items, json.RawMessage(encoded))
		if bad != nil && bad(item) {
			abnormal++
		}
	}
	out.Returned = len(out.Items)
	var notes []string
	if apiCut {
		notes = append(notes, "集群里的对象多于平台一次读取的上限，total 只是下限")
	}
	if sizeCut {
		out.Truncated = true
		notes = append(notes, fmt.Sprintf("结果超过大小上限，只保留了前 %d 条（接口返回 %d 条，共 %d 条），请加 namespace、q 或筛选条件缩小范围", out.Returned, len(page.Items), page.Total))
	} else if page.Total > len(page.Items) {
		notes = append(notes, fmt.Sprintf("只返回了前 %d 条，共 %d 条，请加筛选条件缩小范围", len(page.Items), page.Total))
	}
	out.Note = strings.Join(notes, "；")
	summary := fmt.Sprintf("集群 %s 的 %s（%d 个）", c.Name, label, page.Total)
	if bad != nil {
		switch {
		case out.Returned < page.Total:
			summary = fmt.Sprintf("集群 %s 的 %s（共 %d 个，返回 %d 个，其中 %d 个异常）", c.Name, label, page.Total, out.Returned, abnormal)
		default:
			summary = fmt.Sprintf("集群 %s 的 %s（%d 个，%d 个异常）", c.Name, label, page.Total, abnormal)
		}
	}
	return result(out, summary)
}

// ---- get ----

func (t *toolset) kubeGetOne(ctx context.Context, user auth.User, c kubeCluster, base string, a kubeArgs) (agent.ToolResult, error) {
	esc := url.PathEscape
	switch a.Resource {
	case "node":
		return t.kubeNodeDetail(ctx, user, c, base+"/nodes/"+esc(a.Name))
	case "workload":
		return t.kubeWorkloadDetail(ctx, user, c, base+"/workloads/"+esc(a.Kind)+"/"+esc(a.Namespace)+"/"+esc(a.Name))
	default:
		return t.kubePodDetail(ctx, user, c, base+"/pods/"+esc(a.Namespace)+"/"+esc(a.Name))
	}
}

func (t *toolset) kubePodDetail(ctx context.Context, user auth.User, c kubeCluster, path string) (agent.ToolResult, error) {
	var d struct {
		kubePod
		Conditions []kubeCondition `json:"conditions"`
		Events     []kubeEvent     `json:"events"`
	}
	if err := t.kubeGetJSON(ctx, user, path, nil, &d); err != nil {
		return agent.ToolResult{}, err
	}
	content, err := fitKube(maxKubeNested, func(keep int) any {
		events := d.Events
		if len(events) > keep {
			events = events[:keep]
		}
		return struct {
			Cluster     string             `json:"cluster"`
			Pod         kubePodRow         `json:"pod"`
			Conditions  []kubeConditionRow `json:"conditions"`
			EventsTotal int                `json:"events_total"`
			Events      []kubeEventRow     `json:"events"`
			Truncated   bool               `json:"truncated,omitempty"`
		}{c.Name, t.podRow(d.kubePod, true), conditionRows(d.Conditions), len(d.Events), t.eventRows(events), len(events) < len(d.Events)}
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("集群 %s 的 Pod %s/%s：%s，重启 %d 次", c.Name, d.Namespace, d.Name, d.Status, d.Restarts)
	return agent.ToolResult{Content: content, Summary: summary}, nil
}

func (t *toolset) kubeNodeDetail(ctx context.Context, user auth.User, c kubeCluster, path string) (agent.ToolResult, error) {
	var d struct {
		kubeNode
		Conditions []kubeCondition `json:"conditions"`
		Taints     []struct {
			Key    string `json:"key"`
			Value  string `json:"value"`
			Effect string `json:"effect"`
		} `json:"taints"`
		Pods   []kubePod   `json:"pods"`
		Events []kubeEvent `json:"events"`
	}
	if err := t.kubeGetJSON(ctx, user, path, nil, &d); err != nil {
		return agent.ToolResult{}, err
	}
	taints := make([]string, 0, len(d.Taints))
	for _, tt := range d.Taints {
		key := tt.Key
		if tt.Value != "" {
			key += "=" + tt.Value
		}
		taints = append(taints, key+":"+tt.Effect)
	}
	content, err := fitKube(maxKubeNested, func(keep int) any {
		events := d.Events
		if len(events) > keep {
			events = events[:keep]
		}
		return struct {
			Node        map[string]any     `json:"node"`
			Cluster     string             `json:"cluster"`
			Conditions  []kubeConditionRow `json:"conditions"`
			Taints      []string           `json:"taints"`
			PodsTotal   int                `json:"pods_total"`
			Pods        []kubePodRow       `json:"pods"`
			EventsTotal int                `json:"events_total"`
			Events      []kubeEventRow     `json:"events"`
			Truncated   bool               `json:"truncated,omitempty"`
		}{d.kubeNode.row(), c.Name, conditionRows(d.Conditions), taints, len(d.Pods), t.podRows(d.Pods, keep),
			len(d.Events), t.eventRows(events), len(events) < len(d.Events) || keep < len(d.Pods)}
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("集群 %s 的节点 %s：%s，上面 %d 个 Pod", c.Name, d.Name, d.Status, len(d.Pods))
	return agent.ToolResult{Content: content, Summary: summary}, nil
}

func (t *toolset) kubeWorkloadDetail(ctx context.Context, user auth.User, c kubeCluster, path string) (agent.ToolResult, error) {
	var d struct {
		kubeWorkload
		Strategy   string          `json:"strategy"`
		Conditions []kubeCondition `json:"conditions"`
		Pods       []kubePod       `json:"pods"`
		Events     []kubeEvent     `json:"events"`
	}
	if err := t.kubeGetJSON(ctx, user, path, nil, &d); err != nil {
		return agent.ToolResult{}, err
	}
	content, err := fitKube(maxKubeNested, func(keep int) any {
		events := d.Events
		if len(events) > keep {
			events = events[:keep]
		}
		return struct {
			Cluster     string             `json:"cluster"`
			Workload    map[string]any     `json:"workload"`
			Strategy    string             `json:"strategy,omitempty"`
			Conditions  []kubeConditionRow `json:"conditions"`
			PodsTotal   int                `json:"pods_total"`
			Pods        []kubePodRow       `json:"pods"`
			EventsTotal int                `json:"events_total"`
			Events      []kubeEventRow     `json:"events"`
			Truncated   bool               `json:"truncated,omitempty"`
		}{c.Name, d.kubeWorkload.row(), d.Strategy, conditionRows(d.Conditions), len(d.Pods), t.podRows(d.Pods, keep),
			len(d.Events), t.eventRows(events), len(events) < len(d.Events) || keep < len(d.Pods)}
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("集群 %s 的 %s %s/%s：%s，就绪 %d/%d", c.Name, d.Kind, d.Namespace, d.Name, d.Status, d.Ready, d.Desired)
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
	text, cut := tailKubeLog(logs.Text, maxKubeLogBytes)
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
