package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
)

const (
	kubeClustersAPI = "GET /api/v1/kube/clusters"
	kubePodsAPI     = "GET /api/v1/kube/clusters/{id}/pods"
	kubeLogsAPI     = "GET /api/v1/kube/clusters/{id}/pods/{namespace}/{name}/logs"
)

const oneCluster = `{"items":[{"id":3,"name":"Prod","mode":"direct","status":"ok","version":"v1.33.1","checked_at":null}],"total":1}`

func TestKubeSingleClusterIsResolvedAndListPodsPassesParameters(t *testing.T) {
	f := newFake(map[string]reply{
		kubeClustersAPI: ok(oneCluster),
		kubePodsAPI: ok(`{"items":[
			{"namespace":"shop","name":"cart-1","status":"CrashLoopBackOff","health":"error","ready":0,"total":1,"restarts":7,"node":"n1",
			 "owner":{"kind":"Deployment","name":"cart"},
			 "containers":[{"name":"app","ready":false,"restarts":7,"state":"waiting","reason":"CrashLoopBackOff",
			   "resources":{"limits":{"memory":"256Mi"}},
			   "last_termination":{"reason":"OOMKilled","exit_code":137}}]},
			{"namespace":"shop","name":"web-1","status":"Running","health":"ok","ready":1,"total":1,"restarts":0,"node":"n1",
			 "containers":[{"name":"web","ready":true,"restarts":0,"state":"running"}]}],
			"total":2,"truncated":false}`),
	})
	res, out := mustRun(t, f, "query_kube", `{"action":"list","resource":"pods","namespace":"shop","health":"unhealthy","node":"n1","q":"cart","limit":10}`)

	calls := f.all()
	if len(calls) != 2 || calls[0].path != "/api/v1/kube/clusters" {
		t.Fatalf("calls = %+v", calls)
	}
	pods := calls[1]
	if pods.path != "/api/v1/kube/clusters/3/pods" {
		t.Errorf("path = %s", pods.path)
	}
	for key, want := range map[string]string{"namespace": "shop", "health": "unhealthy", "node": "n1", "q": "cart", "limit": "10"} {
		if got := pods.query.Get(key); got != want {
			t.Errorf("query %s = %q, want %q", key, got, want)
		}
	}
	if out["total"].(float64) != 2 || out["truncated"].(bool) || out["cluster"] != "Prod" {
		t.Errorf("content = %v", out)
	}
	first := asMap(t, asList(t, out["items"])[0])
	container := asMap(t, asList(t, first["containers"])[0])
	if _, ok := container["resources"]; ok {
		t.Errorf("a pod list includes container resources: %v", container)
	}
	last := asMap(t, container["last_termination"])
	if owner := asMap(t, first["owner"]); owner["kind"] != "Deployment" || owner["name"] != "cart" || last["reason"] != "OOMKilled" || last["exit_code"].(float64) != 137 {
		t.Errorf("first pod = %v", first)
	}
	if healthy := asMap(t, asList(t, out["items"])[1]); healthy["containers"] != nil {
		t.Errorf("a healthy pod keeps its containers: %v", healthy)
	}
	if want := "集群 Prod 的 Pod（2 个，1 个异常）"; res.Summary != want {
		t.Errorf("summary = %q, want %q", res.Summary, want)
	}
}

func TestKubePodAndWorkloadDetailsIncludeContainerResources(t *testing.T) {
	const pod = `{"namespace":"shop","name":"cart-1","containers":[
		{"name":"app","ready":true,"state":"running","resources":{"requests":{"cpu":"100m","memory":"64Mi"},"limits":{"cpu":"500m","memory":"256Mi"}}},
		{"name":"sidecar","ready":true,"state":"running","resources":{"limits":{"memory":"32Mi"}}},
		{"name":"unset","ready":true,"state":"running"}]}`
	f := newFake(map[string]reply{
		kubeClustersAPI: ok(oneCluster),
		"GET /api/v1/kube/clusters/{id}/pods/{namespace}/{name}":             ok(pod),
		"GET /api/v1/kube/clusters/{id}/workloads/{kind}/{namespace}/{name}": ok(`{"name":"cart","pods":[` + pod + `]}`),
	})
	_, podDetail := mustRun(t, f, "query_kube", `{"action":"get","resource":"pod","namespace":"shop","name":"cart-1"}`)
	_, workload := mustRun(t, f, "query_kube", `{"action":"get","resource":"workload","kind":"Deployment","namespace":"shop","name":"cart"}`)
	workloadPod := asMap(t, asList(t, workload["pods"])[0])
	want := []struct {
		name      string
		resources any
	}{
		{"app", map[string]any{
			"requests": map[string]any{"cpu": "100m", "memory": "64Mi"},
			"limits":   map[string]any{"cpu": "500m", "memory": "256Mi"},
		}},
		{"sidecar", map[string]any{"limits": map[string]any{"memory": "32Mi"}}},
		{"unset", nil},
	}
	for name, detail := range map[string]map[string]any{"pod": podDetail, "workload": workloadPod} {
		t.Run(name, func(t *testing.T) {
			containers := asList(t, detail["containers"])
			if len(containers) != len(want) {
				t.Fatalf("containers = %v", containers)
			}
			for i, expected := range want {
				container := asMap(t, containers[i])
				got, present := container["resources"]
				if container["name"] != expected.name || present != (expected.resources != nil) || !reflect.DeepEqual(got, expected.resources) {
					t.Errorf("container %d = %v, want %s with resources %v", i, container, expected.name, expected.resources)
				}
			}
		})
	}
}

func TestKubeLongListIsCutAndSaysSo(t *testing.T) {
	var items []string
	for i := 0; i < 100; i++ {
		items = append(items, fmt.Sprintf(`{"namespace":"ns","name":"pod-%03d","status":"CrashLoopBackOff","health":"error","ready":0,"total":1,"restarts":%d,
			"containers":[{"name":"app","ready":false,"restarts":3,"state":"waiting","reason":"CrashLoopBackOff","message":%q}]}`,
			i, i, strings.Repeat("x", 280)))
	}
	f := newFake(map[string]reply{
		kubeClustersAPI: ok(oneCluster),
		kubePodsAPI:     ok(`{"items":[` + strings.Join(items, ",") + `],"total":250,"truncated":true}`),
	})
	res, out := mustRun(t, f, "query_kube", `{"action":"list","resource":"pods","limit":100}`)
	if len(res.Content) > maxKubeContent {
		t.Errorf("content is %d bytes, over the %d limit", len(res.Content), maxKubeContent)
	}
	returned := int(out["returned"].(float64))
	if !out["truncated"].(bool) || out["total"].(float64) != 250 || returned >= 100 || returned != len(asList(t, out["items"])) {
		t.Errorf("returned %d, truncated %v, total %v", returned, out["truncated"], out["total"])
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "大小上限") {
		t.Errorf("note = %q", note)
	}
}

func TestKubeLogsAreRefusedForViewerWithoutAnyRequest(t *testing.T) {
	f := newFake(map[string]reply{kubeClustersAPI: ok(oneCluster), kubeLogsAPI: ok(`{"container":"app","text":"hello
"}`)})
	tool := toolNamed(t, Builtin(f.handler(), nil, func() time.Time { return testNow }), "query_kube")
	args := json.RawMessage(`{"action":"logs","namespace":"shop","name":"cart-1"}`)
	for _, user := range []auth.User{
		viewer,
		{ID: viewer.ID, Username: "picus-investigator", Role: "viewer"},
		{Username: viewer.Username, Role: "viewer"},
	} {
		_, err := tool.Run(context.Background(), user, args)
		wantUserError(t, err, "operator")
		wantUserError(t, err, "get pod")
	}
	if calls := f.all(); len(calls) != 0 {
		t.Errorf("a refused call still sent requests: %+v", calls)
	}
}

func TestKubeInvestigatorLogsUseOperatorOnlyOnLogRequest(t *testing.T) {
	f := newFake(map[string]reply{
		kubeClustersAPI: ok(oneCluster),
		kubeLogsAPI:     ok(`{"container":"app","text":"hello\n"}`),
	})
	tool := toolNamed(t, Builtin(f.handler(), nil, func() time.Time { return testNow }), "query_kube")
	user := auth.User{Username: "picus-investigator", Role: "viewer"}
	res, err := tool.Run(context.Background(), user, json.RawMessage(`{"action":"logs","namespace":"shop","name":"cart-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := content(t, res)["text"]; got != "hello\n" {
		t.Errorf("log text = %q", got)
	}
	calls := f.all()
	if len(calls) != 2 || calls[0].path != "/api/v1/kube/clusters" || calls[0].user != user {
		t.Fatalf("calls = %+v", calls)
	}
	operator := user
	operator.Role = "operator"
	logs := calls[1]
	if logs.method != http.MethodGet || logs.path != "/api/v1/kube/clusters/3/pods/shop/cart-1/logs" || logs.user != operator || logs.query.Get("tail") != "100" {
		t.Errorf("logs call = %+v", logs)
	}
}

func TestKubeLogsPassesPreviousAndKeepsTheTail(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&b, "line %04d %s\n", i, strings.Repeat("y", 50))
	}
	body, _ := json.Marshal(map[string]any{"container": "app", "text": b.String(), "lines": 1000, "truncated": false})
	f := newFake(map[string]reply{kubeClustersAPI: ok(oneCluster), kubeLogsAPI: ok(string(body))})
	tool := toolNamed(t, Builtin(f.handler(), nil, func() time.Time { return testNow }), "query_kube")
	res, err := tool.Run(context.Background(), auth.User{ID: 8, Username: "otto", Role: "operator"},
		json.RawMessage(`{"action":"logs","cluster":"prod","namespace":"shop","name":"cart-1","tail":500,"previous":true}`))
	if err != nil {
		t.Fatal(err)
	}
	out := content(t, res)

	logs := f.all()[1]
	if logs.path != "/api/v1/kube/clusters/3/pods/shop/cart-1/logs" || logs.query.Get("previous") != "true" || logs.query.Get("tail") != "500" {
		t.Errorf("logs call = %s %v", logs.path, logs.query)
	}
	text := out["text"].(string)
	if len(text) > maxKubeLogBytes || !strings.HasSuffix(text, "line 0999 "+strings.Repeat("y", 50)+"\n") || strings.HasPrefix(text, "line 0000") {
		t.Errorf("text is %d bytes, starts %q", len(text), text[:20])
	}
	if !out["truncated"].(bool) || !out["previous"].(bool) {
		t.Errorf("content = truncated %v, previous %v", out["truncated"], out["previous"])
	}
}

// A list cut at the read limit makes the overview's counts lower bounds; the model must be told so.
func TestKubeOverviewSaysWhenItIsPartial(t *testing.T) {
	f := newFake(map[string]reply{
		kubeClustersAPI: ok(oneCluster),
		"GET /api/v1/kube/clusters/{id}/overview": ok(`{"version":"v1.33.1","pods":{"total":5000,"running":5000,"unhealthy":0},
			"workloads":{},"unhealthy":[],"restarting":[],"warnings":[],"truncated":["pods"],"fetched_at":"2026-11-13T00:00:00Z"}`),
	})
	res, out := mustRun(t, f, "query_kube", `{"action":"overview"}`)
	if got := asList(t, out["truncated"]); len(got) != 1 || got[0] != "pods" {
		t.Errorf("truncated = %v", out["truncated"])
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "下限") || !strings.HasSuffix(res.Summary, "部分结果") {
		t.Errorf("note %q, summary %q", note, res.Summary)
	}
}

// What could not be read is unknown: the lists built from it stay null and the model is told so.
func TestKubeOverviewKeepsUnreadablePartsUnknown(t *testing.T) {
	f := newFake(map[string]reply{
		kubeClustersAPI: ok(oneCluster),
		"GET /api/v1/kube/clusters/{id}/overview": ok(`{"version":"v1.33.1","nodes":{"total":3,"healthy":3},"pods":null,"workloads":{},
			"unhealthy":null,"restarting":null,"warnings":[],"warning_count":0,
			"missing":{"deployments":{"code":"forbidden","params":{"resource":"deployments"}},"pods":{"code":"forbidden","params":{"resource":"pods"}}},
			"fetched_at":"2026-11-13T00:00:00Z"}`),
	})
	_, out := mustRun(t, f, "query_kube", `{"action":"overview"}`)
	if out["unhealthy"] != nil || out["restarting"] != nil || out["pods"] != nil || len(asList(t, out["warnings"])) != 0 {
		t.Errorf("content = %v", out)
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "读不到") || asMap(t, out["missing"])["pods"] == nil {
		t.Errorf("note %q, missing %v", note, out["missing"])
	}
}
