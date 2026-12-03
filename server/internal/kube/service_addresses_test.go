package kube

import (
	"net/netip"
	"slices"
	"testing"
)

func TestServiceAddressesUsePodSelectorsAndWorkloadOwners(t *testing.T) {
	workloads := []InventoryWorkload{
		{Kind: "Deployment", Namespace: "shop", Name: "blue"},
		{Kind: "DaemonSet", Namespace: "shop", Name: "green"},
		{Kind: "StatefulSet", Namespace: "other", Name: "blue"},
		{Kind: "StatefulSet", Namespace: "shop", Name: "unmatched"},
		{Kind: "Job", Namespace: "shop", Name: "finished"},
	}
	pods := make([]podItem, 0, len(workloads)+1)
	for _, w := range workloads {
		app := "checkout"
		if w.Name == "unmatched" {
			app = "orders"
		}
		pods = append(pods, podItem{
			view:       Pod{Namespace: w.Namespace, Phase: "Running"},
			labels:     map[string]string{"app": app},
			controller: &OwnerRef{Kind: w.Kind, Name: w.Name},
		})
	}
	pods[len(pods)-1].view.Phase = "Succeeded"
	pods[0].controller = &OwnerRef{Kind: "ReplicaSet", Name: "blue-7cf"}
	pods = append(pods, pods[0])
	tcp := ServicePort{Port: 80, TargetPort: "http", Protocol: "TCP"}
	services := []Service{
		{Namespace: "shop", Name: "checkout", Type: "ClusterIP", ClusterIP: "10.96.0.10",
			clusterIPs: []string{"10.96.0.10", "fd00::10"}, Selector: map[string]string{"app": "checkout"},
			Ports: []ServicePort{tcp, {Port: 53, Protocol: "UDP"}}},
		{Namespace: "shop", Name: "headless", Type: "ClusterIP", ClusterIP: "None", Selector: map[string]string{"app": "checkout"}, Ports: []ServicePort{tcp}},
		{Namespace: "shop", Name: "node-port", Type: "NodePort", ClusterIP: "10.96.0.11", Selector: map[string]string{"app": "checkout"}, Ports: []ServicePort{tcp}},
		{Namespace: "shop", Name: "no-selector", Type: "ClusterIP", ClusterIP: "10.96.0.12", Ports: []ServicePort{tcp}},
	}
	owners := ownersOf([]ownerItem{{namespace: "shop", name: "blue-7cf",
		controller: &OwnerRef{Kind: "Deployment", Name: "blue"}}}, nil)
	endpoints := addServiceAddresses(workloads, services, pods, owners)
	want := []netip.AddrPort{netip.MustParseAddrPort("10.96.0.10:80"), netip.MustParseAddrPort("[fd00::10]:80")}
	if len(endpoints) != len(want) {
		t.Fatalf("Service owners = %v, want one for each of %v", endpoints, want)
	}
	for _, endpoint := range want {
		if got := endpoints[endpoint]; got != (InventoryService{Namespace: "shop", Name: "checkout"}) {
			t.Errorf("Service owning %s = %+v, want shop/checkout", endpoint, got)
		}
	}
	for i, w := range workloads {
		if i < 2 && !slices.Equal(w.ServiceAddresses, want) || i >= 2 && len(w.ServiceAddresses) != 0 {
			t.Errorf("%s/%s endpoints = %v", w.Namespace, w.Name, w.ServiceAddresses)
		}
	}
	t.Run("single backend retains both addresses", func(t *testing.T) {
		blue := workloads[0]
		blue.ServiceAddresses = nil
		onlyBlue := []InventoryWorkload{blue}
		addServiceAddresses(onlyBlue, services, pods, owners)
		if !slices.Equal(onlyBlue[0].ServiceAddresses, want) {
			t.Errorf("single backend addresses = %v, want %v", onlyBlue[0].ServiceAddresses, want)
		}
	})
}
