package kube

import (
	"reflect"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func boolPtr(v bool) *bool    { return &v }
func int32Ptr(v int32) *int32 { return &v }

func TestExtractWorkloadChanges(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	start, end := now.Add(-1*time.Hour), now

	// Deployment with two ReplicaSets: rev 1 created before window, rev 2 created inside window.
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "shop",
			Name:              "order-api",
			Generation:        2,
			CreationTimestamp: metav1.NewTime(now.Add(-48 * time.Hour)),
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision":                "2",
				"kubectl.kubernetes.io/last-applied-configuration": `{"secret":"must-not-appear"}`,
			},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(2),
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app", Image: "registry/order-api:v2.1.0"}},
			}},
		},
		Status: appsv1.DeploymentStatus{ReadyReplicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2},
	}
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "shop",
			Name:              "order-api-111111111",
			CreationTimestamp: metav1.NewTime(now.Add(-24 * time.Hour)),
			Annotations:       map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences:   []metav1.OwnerReference{{Kind: KindDeployment, Name: "order-api", Controller: boolPtr(true)}},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app", Image: "registry/order-api:v2.0.0"}},
			}},
		},
	}
	rs2 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "shop",
			Name:              "order-api-222222222",
			CreationTimestamp: metav1.NewTime(now.Add(-15 * time.Minute)),
			Annotations:       map[string]string{"deployment.kubernetes.io/revision": "2"},
			OwnerReferences:   []metav1.OwnerReference{{Kind: KindDeployment, Name: "order-api", Controller: boolPtr(true)}},
		},
		Spec: appsv1.ReplicaSetSpec{
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app", Image: "registry/order-api:v2.1.0"}},
			}},
		},
	}

	// StatefulSet updated inside the window via a newer pod rollout (generation > 1).
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "shop",
			Name:              "pay-db",
			Generation:        3,
			CreationTimestamp: metav1.NewTime(now.Add(-72 * time.Hour)),
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas: int32Ptr(1),
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "db", Image: "postgres:16.4"}},
			}},
		},
		Status: appsv1.StatefulSetStatus{ReadyReplicas: 1, UpdateRevision: "pay-db-6b7c8d9e"},
	}

	// DaemonSet untouched outside the window must NOT be returned.
	oldDS := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "kube-system",
			Name:              "node-agent",
			Generation:        1,
			CreationTimestamp: metav1.NewTime(now.Add(-10 * 24 * time.Hour)),
		},
		Spec: appsv1.DaemonSetSpec{
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "agent", Image: "agent:v1"}},
			}},
		},
		Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 1, NumberReady: 1},
	}

	pods := []podItem{
		podItemOf(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:         "shop",
				Name:              "order-api-222222222-abcde",
				CreationTimestamp: metav1.NewTime(now.Add(-14 * time.Minute)),
				OwnerReferences:   []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "order-api-222222222", Controller: boolPtr(true)}},
			},
			Spec: corev1.PodSpec{NodeName: "k8s-node-1"},
		}, "Running"),
		podItemOf(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:         "shop",
				Name:              "pay-db-0",
				CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute)),
				OwnerReferences:   []metav1.OwnerReference{{Kind: KindStatefulSet, Name: "pay-db", Controller: boolPtr(true)}},
			},
			Spec: corev1.PodSpec{NodeName: "k8s-node-2"},
		}, "Running"),
	}
	nodes := []nodeItem{
		nodeItemOf(&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "k8s-node-1"},
			Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
				{Type: corev1.NodeHostName, Address: "worker-01"},
			}},
		}),
		nodeItemOf(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "k8s-node-2"}}),
	}

	got := extractWorkloadChanges("prod",
		[]workloadItem{deploymentItemOf(dep)},
		[]ownerItem{replicaSetItemOf(rs1), replicaSetItemOf(rs2)},
		[]workloadItem{statefulSetItemOf(sts)},
		[]workloadItem{daemonSetItemOf(oldDS)},
		pods, nodes, start, end)

	if len(got) != 2 {
		t.Fatalf("got %d workload changes, want 2: %+v", len(got), got)
	}
	// Newest first: pay-db (-5m), then order-api (-15m).
	if got[0].Kind != KindStatefulSet || got[0].Name != "pay-db" || got[0].Revision != "pay-db-6b7c8d9e" ||
		!reflect.DeepEqual(got[0].ToImages, []string{"postgres:16.4"}) || !reflect.DeepEqual(got[0].Nodes, []string{"k8s-node-2"}) {
		t.Fatalf("first change (StatefulSet) = %+v", got[0])
	}
	if got[1].Kind != KindDeployment || got[1].Name != "order-api" || got[1].FromRevision != "1" || got[1].Revision != "2" ||
		!reflect.DeepEqual(got[1].FromImages, []string{"registry/order-api:v2.0.0"}) ||
		!reflect.DeepEqual(got[1].ToImages, []string{"registry/order-api:v2.1.0"}) ||
		!reflect.DeepEqual(got[1].Nodes, []string{"k8s-node-1", "worker-01"}) {
		t.Fatalf("second change (Deployment) = %+v", got[1])
	}
}
