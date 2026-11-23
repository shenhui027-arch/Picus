package kube

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func basePod(statuses ...corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-pod-a"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "app", Image: "app:1",
			Env: []corev1.EnvVar{{Name: "DB_PASSWORD", Value: "hunter2-secret"}},
		}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: statuses},
	}
}

func running(ready bool) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: "app", Ready: ready, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
}

// table builds a Table answer for pods with the given columns, one row per pod with cells.
func table(t *testing.T, columns []string, rows map[*corev1.Pod][]any, cont string) []byte {
	t.Helper()
	tb := metav1.Table{ListMeta: metav1.ListMeta{Continue: cont}}
	for _, c := range columns {
		tb.ColumnDefinitions = append(tb.ColumnDefinitions, metav1.TableColumnDefinition{Name: c, Type: "string"})
	}
	for p, cells := range rows {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		row := metav1.TableRow{Cells: cells}
		row.Object.Raw = raw
		tb.Rows = append(tb.Rows, row)
	}
	raw, err := json.Marshal(tb)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPodTableStatus(t *testing.T) {
	pod := basePod(corev1.ContainerStatus{Name: "app", RestartCount: 7,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}})

	// The Status cell is taken by column name, wherever the column is.
	raw := table(t, []string{"Name", "Ready", "Restarts", "Status"}, map[*corev1.Pod][]any{pod: {"web-pod-a", "0/1", "7 (2m ago)", "CrashLoopBackOff"}}, "next")
	rows, cont, err := podTablePage(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cont != "next" || len(rows) != 1 {
		t.Fatalf("rows/continue = %d/%q", len(rows), cont)
	}
	it := podItemOf(&rows[0].pod, rows[0].status)
	if it.view.Status != "CrashLoopBackOff" || it.view.Restarts != 7 || it.view.Name != "web-pod-a" {
		t.Fatalf("view = %+v", it.view)
	}
	out, err := json.Marshal(it.withOwner(owners{}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "hunter2-secret") || strings.Contains(string(out), "DB_PASSWORD") {
		t.Fatalf("view carries an environment variable: %s", out)
	}

	// No Status column, or a cell that is not a string: Status stays empty.
	for _, raw := range [][]byte{
		table(t, []string{"Name", "Ready"}, map[*corev1.Pod][]any{pod: {"web-pod-a", "0/1"}}, ""),
		table(t, []string{"Name", "Status"}, map[*corev1.Pod][]any{pod: {"web-pod-a", 3}}, ""),
	} {
		rows, _, err := podTablePage(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := podItemOf(&rows[0].pod, rows[0].status).view.Status; got != "" {
			t.Fatalf("status = %q, want empty", got)
		}
	}
}

func TestPodContainerResources(t *testing.T) {
	pod := basePod()
	pod.Spec.InitContainers = []corev1.Container{{
		Name: "init", Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
		},
	}}
	pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0")},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
			"example.com/gpu":     resource.MustParse("1"),
		},
	}
	pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "unset"})
	raw, err := json.Marshal(podItemOf(pod, "Pending").view.Containers)
	if err != nil {
		t.Fatal(err)
	}
	var containers []map[string]any
	if err := json.Unmarshal(raw, &containers); err != nil {
		t.Fatal(err)
	}
	want := []any{
		map[string]any{"requests": map[string]any{"memory": "64Mi"}},
		map[string]any{"requests": map[string]any{"cpu": "0"}, "limits": map[string]any{"cpu": "500m", "memory": "256Mi"}},
		nil,
	}
	if len(containers) != len(want) {
		t.Fatalf("containers = %v", containers)
	}
	for i, resources := range want {
		got, present := containers[i]["resources"]
		if present != (resources != nil) || !reflect.DeepEqual(got, resources) {
			t.Errorf("%s resources = %v (present %v), want %v", containers[i]["name"], got, present, resources)
		}
	}
}

func TestPodHealth(t *testing.T) {
	deleting := basePod(running(true))
	now := metav1.Now()
	deleting.DeletionTimestamp = &now

	succeeded := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"}}})
	succeeded.Status.Phase = corev1.PodSucceeded

	failed := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}})
	failed.Status.Phase = corev1.PodFailed

	crashing := basePod(corev1.ContainerStatus{Name: "app", RestartCount: 7,
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}})

	pulling := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}})
	pulling.Status.Phase = corev1.PodPending

	// What a real cluster showed for an image it cannot pull before the back-off starts.
	pullFailed := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "failed to pull and unpack image"}}})
	pullFailed.Status.Phase = corev1.PodPending

	// Not scheduled (FailedScheduling: Insufficient cpu): no node, no container status yet.
	unscheduled := basePod()
	unscheduled.Spec.NodeName = ""
	unscheduled.Status.Phase = corev1.PodPending
	unscheduled.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable"}}

	creating := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}})
	creating.Status.Phase = corev1.PodPending

	initializing := basePod()
	initializing.Status.Phase = corev1.PodPending
	initializing.Spec.InitContainers = []corev1.Container{{Name: "a", Image: "x"}, {Name: "b", Image: "x"}}
	initializing.Status.InitContainerStatuses = []corev1.ContainerStatus{
		{Name: "a", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}},
		{Name: "b", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
	}

	cases := []struct {
		name   string
		pod    *corev1.Pod
		health string
	}{
		{"running", basePod(running(true)), "ok"},
		{"not ready", basePod(running(false)), "warn"},
		{"crashloop", crashing, "error"},
		{"image pull", pulling, "error"},
		{"image pull failed", pullFailed, "error"},
		{"unscheduled", unscheduled, "warn"},
		{"failed", failed, "error"},
		{"creating", creating, "warn"},
		{"init", initializing, "warn"},
		{"completed", succeeded, "done"},
		{"terminating", deleting, "warn"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			it := podItemOf(c.pod, "")
			v := it.withOwner(owners{})
			if v.Health != c.health {
				t.Fatalf("health = %q, want %q", v.Health, c.health)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "hunter2-secret") || strings.Contains(string(raw), "DB_PASSWORD") {
				t.Fatalf("view carries an environment variable: %s", raw)
			}
		})
	}

	v := podItemOf(crashing, "").view
	if v.Restarts != 7 || v.Containers[0].LastTermination == nil || v.Containers[0].LastTermination.Reason != "OOMKilled" {
		t.Fatalf("crashloop container = %+v", v.Containers[0])
	}
	if v := podItemOf(initializing, "").view; !v.Containers[0].Init || v.Total != 1 {
		t.Fatalf("init container not listed first or counted: %+v", v)
	}
}

func controller(kind, name string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{Kind: kind, Name: name, Controller: &yes}}
}

func TestOwnersOf(t *testing.T) {
	o := ownersOf(
		[]ownerItem{replicaSetItemOf(&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "api-abc", OwnerReferences: controller("Deployment", "api")}})},
		[]workloadItem{jobItemOf(&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "nightly-1", OwnerReferences: controller("CronJob", "nightly")}})},
	)
	pod := func(ownerKind, ownerName string) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "p"}}
		if ownerKind != "" {
			p.OwnerReferences = controller(ownerKind, ownerName)
		}
		return p
	}
	cases := []struct {
		pod  *corev1.Pod
		want *OwnerRef
	}{
		{pod("ReplicaSet", "api-abc"), &OwnerRef{Kind: "Deployment", Name: "api"}},
		{pod("Job", "nightly-1"), &OwnerRef{Kind: "CronJob", Name: "nightly"}},
		{pod("ReplicaSet", "unlisted"), &OwnerRef{Kind: "ReplicaSet", Name: "unlisted"}},
		{pod("StatefulSet", "db"), &OwnerRef{Kind: "StatefulSet", Name: "db"}},
		{pod("Node", "node-1"), nil},
		{pod("", ""), nil},
	}
	for _, c := range cases {
		it := podItemOf(c.pod, "")
		got := it.withOwner(o).Owner
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("owner of %v = %v, want %v", c.pod.OwnerReferences, got, c.want)
		}
	}
}

func TestWorkloadStatus(t *testing.T) {
	for _, c := range []struct {
		desired, ready int32
		want           string
	}{{3, 3, "healthy"}, {0, 0, "idle"}, {3, 0, "down"}, {3, 1, "degraded"}} {
		if got := workloadStatus(c.desired, c.ready); got != c.want {
			t.Errorf("workloadStatus(%d, %d) = %q, want %q", c.desired, c.ready, got, c.want)
		}
	}
}

func TestJobStatus(t *testing.T) {
	yes := true
	job := func(mutate func(*batchv1.Job)) *batchv1.Job {
		j := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "j"}}
		mutate(j)
		return j
	}
	cond := func(t batchv1.JobConditionType) []batchv1.JobCondition {
		return []batchv1.JobCondition{{Type: t, Status: corev1.ConditionTrue}}
	}
	cases := []struct {
		name string
		j    *batchv1.Job
		want string
	}{
		{"failed", job(func(j *batchv1.Job) { j.Status.Conditions = cond(batchv1.JobFailed) }), "failed"},
		{"complete", job(func(j *batchv1.Job) { j.Status.Conditions = cond(batchv1.JobComplete) }), "complete"},
		{"suspended", job(func(j *batchv1.Job) { j.Spec.Suspend = &yes }), "suspended"},
		{"running", job(func(j *batchv1.Job) { j.Status.Active = 1 }), "running"},
		{"pending", job(func(*batchv1.Job) {}), "pending"},
	}
	for _, c := range cases {
		if got := jobItemOf(c.j).view.Status; got != c.want {
			t.Errorf("%s: status = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestFetchAllHalvesOnTooLarge(t *testing.T) {
	var asked []int64
	fits := int64(listChunk) / 4
	page := func(_ context.Context, limit int64, cont string) ([]int, string, error) {
		asked = append(asked, limit)
		if limit > fits {
			return nil, "", &Reason{Code: "too_large"}
		}
		if cont == "" {
			return []int{1, 2}, "more", nil
		}
		return []int{3}, "", nil
	}
	l, err := fetchAll(context.Background(), &clusterClient{}, resPods, page)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.items) != 3 {
		t.Fatalf("items = %v", l.items)
	}
	// Halved until it fits, then kept for the next page.
	want := []int64{listChunk, listChunk / 2, listChunk / 4, listChunk / 4}
	if len(asked) != len(want) {
		t.Fatalf("limits asked = %v, want %v", asked, want)
	}
	for i := range want {
		if asked[i] != want[i] {
			t.Fatalf("limits asked = %v, want %v", asked, want)
		}
	}

	// Still too large at the smallest page: the list fails with too_large.
	asked = nil
	_, err = fetchAll(context.Background(), &clusterClient{}, resPods, func(_ context.Context, limit int64, _ string) ([]int, string, error) {
		asked = append(asked, limit)
		return nil, "", &Reason{Code: "too_large"}
	})
	if r := reasonOf(err, resPods); r == nil || r.Code != "too_large" {
		t.Fatalf("err = %v, want too_large", err)
	}
	if last := asked[len(asked)-1]; last != minChunk {
		t.Fatalf("last limit = %d, want %d (asked %v)", last, minChunk, asked)
	}
}
