package snmpprofiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/catalog"
)

func TestSNMPProfileTrial(t *testing.T) {
	d, ok := catalog.Lookup(Dir)
	if !ok || d.Try == nil {
		t.Fatal("SNMP profile trial is unavailable")
	}
	root := t.TempDir()
	for _, tc := range []struct {
		name, input string
		want        profileTrial
		wantOrder   []string
	}{
		{
			name: "vendor and OID", input: `{"sys_object_id":".1.3.6.1.4.1.2011.2.23.96","sys_descr":"Huawei Versatile Routing Platform Software"}`,
			want:      profileTrial{Profile: "huawei", Kind: "network", OIDPrefix: "1.3.6.1.4.1.2011", DescrKeyword: "huawei"},
			wantOrder: []string{"huawei", "generic-network"},
		},
		{
			name: "generic", input: `{"sys_object_id":"1.3.6.1.4.1.32473.1.1","sys_descr":"Unknown box"}`,
			want: profileTrial{Profile: "generic", Kind: "network", Fallback: true},
		},
		{
			name: "subtype keyword", input: `{"sys_descr":"Huawei AirEngine WIRELESS access point"}`,
			want:      profileTrial{Profile: "huawei", Kind: "network", DescrKeyword: "huawei", Subtype: "ap", SubtypeBy: "keyword", SubtypeKeyword: "wireless"},
			wantOrder: []string{"huawei"},
		},
		{
			name: "network before host", input: `{"sys_descr":"Linux Huawei router"}`,
			want:      profileTrial{Profile: "huawei", Kind: "network", DescrKeyword: "huawei"},
			wantOrder: []string{"huawei", "generic-network", "linux"},
		},
		{
			name: "fallback subtype rule", input: `{"sys_object_id":"1.3.6.1.4.1.12356.106.1","sys_descr":"FortiSwitch-448E"}`,
			want:      profileTrial{Profile: "fortinet", Kind: "network", OIDPrefix: "1.3.6.1.4.1.12356", DescrKeyword: "fortiswitch", SubtypeBy: "fallback", SubtypeKeyword: "fortiswitch"},
			wantOrder: []string{"fortinet"},
		},
		{
			name: "default subtype", input: `{"sys_object_id":"1.3.6.1.4.1.25461.2.3.18"}`,
			want:      profileTrial{Profile: "paloalto", Kind: "network", OIDPrefix: "1.3.6.1.4.1.25461", Subtype: "firewall", SubtypeBy: "default"},
			wantOrder: []string{"paloalto"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := d.Try(root, json.RawMessage(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			got := value.(profileTrial)
			order := make([]string, 0, len(got.Candidates))
			for _, candidate := range got.Candidates {
				order = append(order, candidate.Profile)
			}
			if got.Profile != tc.want.Profile || got.Fallback != tc.want.Fallback || got.Host != tc.want.Host ||
				got.Kind != tc.want.Kind || got.Subtype != tc.want.Subtype || got.SubtypeBy != tc.want.SubtypeBy ||
				got.SubtypeKeyword != tc.want.SubtypeKeyword || got.OIDPrefix != tc.want.OIDPrefix ||
				got.DescrKeyword != tc.want.DescrKeyword || got.Candidates == nil || !slices.Equal(order, tc.wantOrder) {
				t.Errorf("trial = %+v, want %+v with candidates %v", got, tc.want, tc.wantOrder)
			}
		})
	}
	for _, tc := range []struct{ data, field string }{
		{`{}`, "sys_object_id"},
		{`{"sys_object_id":"1.3.6.x","sys_descr":"Huawei"}`, "sys_object_id"},
		{`{"sys_descr":"` + strings.Repeat("a", 513) + `"}`, "sys_descr"},
	} {
		_, err := d.Try(root, json.RawMessage(tc.data))
		var input *catalog.TryInputError
		if !errors.As(err, &input) || input.Field != tc.field {
			t.Errorf("input error = %v, want field %q", err, tc.field)
		}
	}
}

func TestSNMPProfileTrialUsesCandidateCatalog(t *testing.T) {
	d, ok := catalog.Lookup(Dir)
	if !ok || d.Try == nil {
		t.Fatal("SNMP profile trial is unavailable")
	}
	root := t.TempDir()
	dir := filepath.Join(root, Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "10-x.yaml"), []byte(`
name: trial-router
match:
  sys_object_id: ["1.3.6.1.4.1.32473.42"]
  sys_descr: ["TrialVendor"]
device:
  default_subtype: router
`), 0o644); err != nil {
		t.Fatal(err)
	}
	active := Current()
	value, err := d.Try(root, json.RawMessage(`{"sys_object_id":"1.3.6.1.4.1.32473.42.1","sys_descr":"TRIALVENDOR"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := value.(profileTrial)
	if got.Profile != "trial-router" || got.Subtype != "router" ||
		got.OIDPrefix != "1.3.6.1.4.1.32473.42" || got.DescrKeyword != "TrialVendor" {
		t.Errorf("trial = %+v", got)
	}
	if Current() != active || Current().Match("1.3.6.1.4.1.32473.42.1", "TRIALVENDOR").Profile != "generic" {
		t.Fatal("trial changed the active catalog")
	}
}
