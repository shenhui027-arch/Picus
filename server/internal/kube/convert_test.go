package kube

import (
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func basePod(statuses ...corev1.ContainerStatus) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "api-1"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "app", Image: "app:1",
			Env: []corev1.EnvVar{{Name: "DB_PASSWORD", Value: "hunter2-secret"}},
		}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: statuses},
	}
	return p
}

func running(ready bool) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: "app", Ready: ready, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
}

func TestPodViewStatus(t *testing.T) {
	deleting := basePod(running(true))
	now := metav1.Now()
	deleting.DeletionTimestamp = &now

	succeeded := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"}}})
	succeeded.Status.Phase = corev1.PodSucceeded

	initializing := basePod()
	initializing.Status.Phase = corev1.PodPending
	initializing.Spec.InitContainers = []corev1.Container{{Name: "a", Image: "x"}, {Name: "b", Image: "x"}}
	initializing.Status.InitContainerStatuses = []corev1.ContainerStatus{
		{Name: "a", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}}},
		{Name: "b", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
	}

	crashing := basePod(corev1.ContainerStatus{
		Name: "app", RestartCount: 7,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			Reason: "OOMKilled", ExitCode: 137}},
	})

	oom := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}})
	oom.Status.Phase = corev1.PodFailed

	pulling := basePod(corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}})
	pulling.Status.Phase = corev1.PodPending

	notReady := basePod(running(false))

	cases := []struct {
		name           string
		pod            *corev1.Pod
		status, health string
	}{
		{"running", basePod(running(true)), "Running", "ok"},
		{"not ready", notReady, "Running", "warn"},
		{"crashloop", crashing, "CrashLoopBackOff", "error"},
		{"oom", oom, "OOMKilled", "error"},
		{"image pull", pulling, "ImagePullBackOff", "error"},
		{"init", initializing, "Init:1/2", "warn"},
		{"completed", succeeded, "Completed", "done"},
		{"terminating", deleting, "Terminating", "warn"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := podView(c.pod, owners{})
			if v.Status != c.status || v.Health != c.health {
				t.Fatalf("status/health = %q/%q, want %q/%q", v.Status, v.Health, c.status, c.health)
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

	v := podView(crashing, owners{})
	if v.Restarts != 7 || v.Containers[0].LastTermination == nil || v.Containers[0].LastTermination.Reason != "OOMKilled" {
		t.Fatalf("crashloop container = %+v", v.Containers[0])
	}
	if v := podView(initializing, owners{}); !v.Containers[0].Init || v.Total != 1 {
		t.Fatalf("init container not listed first or counted: %+v", v)
	}
}

func controller(kind, name string) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{Kind: kind, Name: name, Controller: &yes}}
}

func TestOwnersOf(t *testing.T) {
	o := ownersOf(
		[]appsv1.ReplicaSet{{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "api-abc", OwnerReferences: controller("Deployment", "api")}}},
		[]batchv1.Job{{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "nightly-1", OwnerReferences: controller("CronJob", "nightly")}}},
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
		{pod("", ""), nil},
	}
	for _, c := range cases {
		got := o.of(c.pod)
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
		if got := jobView(c.j, nil).Status; got != c.want {
			t.Errorf("%s: status = %q, want %q", c.name, got, c.want)
		}
	}
}
