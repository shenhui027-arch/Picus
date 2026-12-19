package kube

import (
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestSummarizeEvents(t *testing.T) {
	if got := summarizeEvents(nil); got == nil || len(got.Buckets) != 0 || len(got.Reasons) != 0 {
		t.Fatalf("empty summary = %+v, want empty buckets and reasons", got)
	}

	base := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	t1 := base
	t2 := base.Add(2 * time.Minute)
	t3 := base.Add(4 * time.Minute)
	items := []Event{
		{Type: corev1.EventTypeNormal, Reason: "Pulled", Count: 3, LastSeen: &t1},
		{Type: corev1.EventTypeWarning, Reason: "BackOff", Count: 5, LastSeen: &t1},
		{Type: corev1.EventTypeWarning, Reason: "FailedMount", Count: 0, FirstSeen: &t2},
		{Type: corev1.EventTypeWarning, Reason: "BackOff", Count: 2, LastSeen: &t3},
		{Type: corev1.EventTypeWarning, Reason: "OOMKilling", Count: 4},
	}

	got := summarizeEvents(items)
	if len(got.Buckets) != 5 {
		t.Fatalf("buckets len = %d, want 5: %+v", len(got.Buckets), got.Buckets)
	}
	if got.Buckets[0].Normal != 3 || got.Buckets[0].Warning != 5 {
		t.Fatalf("bucket[0] = %+v, want normal=3 warning=5", got.Buckets[0])
	}
	if got.Buckets[1].Normal != 0 || got.Buckets[1].Warning != 0 {
		t.Fatalf("bucket[1] = %+v, want zeroes", got.Buckets[1])
	}
	if got.Buckets[2].Warning != 1 {
		t.Fatalf("bucket[2] = %+v, want warning=1 (Count<=0 treated as 1)", got.Buckets[2])
	}
	if got.Buckets[4].Warning != 2 {
		t.Fatalf("bucket[4] = %+v, want warning=2", got.Buckets[4])
	}

	wantReasons := []EventReasonCount{
		{Reason: "BackOff", Count: 7},
		{Reason: "OOMKilling", Count: 4},
		{Reason: "FailedMount", Count: 1},
	}
	if !slices.Equal(got.Reasons, wantReasons) {
		t.Fatalf("reasons = %+v, want %+v", got.Reasons, wantReasons)
	}
}
