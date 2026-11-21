package edge

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

// The Edge declares SNMP probing and profile walks in separate feature groups.
func TestSNMPProfileFeature(t *testing.T) {
	if edgeproto.FeatureOf[edgeproto.MethodSNMPWalkProfile] != edgeproto.FeatureSNMPProfile {
		t.Fatal("snmp.walk_profile is not in snmp.profile")
	}
	got := helloFeatures(DefaultMethods())
	if !slices.Contains(got, edgeproto.FeatureSNMPProfile) || !slices.Contains(got, edgeproto.FeatureSNMP) {
		t.Errorf("hello features = %v", got)
	}
}

func TestSNMPWalkProfileMethodChecksProfiles(t *testing.T) {
	method := DefaultMethods()[edgeproto.MethodSNMPWalkProfile]
	raw, _ := json.Marshal(edgeproto.SNMPWalkProfileParams{Address: "192.0.2.1:161", Credential: edgeproto.SNMPCredential{Version: "2c", Community: "x"},
		Profiles: []edgeproto.SNMPProfile{{Name: ""}}})
	if _, err := method(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "档案格式不对") {
		t.Fatalf("err = %v", err)
	}
	if _, err := method(context.Background(), json.RawMessage(`{"profiles": 3}`)); err == nil {
		t.Fatal("a malformed request was accepted")
	}
}
