package snmpprofiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"picus/internal/catalog"
	"picus/internal/catalog/catalogtest"
	"picus/internal/edgeproto"
	"picus/internal/edgeproto/snmpprofile"
)

func builtin(t *testing.T) []catalog.File[snmpprofile.Profile] {
	t.Helper()
	files, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestBuiltinSamples(t *testing.T) {
	c := Current()
	catalogtest.RunSamples(t, builtin(t), func(p snmpprofile.Profile) []snmpprofile.Sample { return p.Samples },
		func(s snmpprofile.Sample) error {
			got := c.Match(s.SysObjectID, s.SysDescr)
			if got.Profile != s.Want || (s.Subtype != "" && got.Subtype != s.Subtype) {
				return fmt.Errorf("%q %q landed on %+v, want %s %s", s.SysObjectID, s.SysDescr, got, s.Want, s.Subtype)
			}
			return nil
		})
}

func TestBuiltinCatalogExpands(t *testing.T) {
	c := Current()
	wire := c.Wire()
	if wire[0].Name != snmpprofile.Generic || len(wire) != len(builtin(t)) {
		t.Fatalf("wire = %d profiles, first %s", len(wire), wire[0].Name)
	}
	byName := map[string]edgeproto.SNMPProfile{}
	for _, p := range wire {
		byName[p.Name] = p
		// Every built-in profile reads what generic reads: vendor files only add matching and classification.
		if len(p.Tables) != len(edgeproto.SNMPTables) {
			t.Errorf("%s reads %d tables", p.Name, len(p.Tables))
		}
	}
	if byName["cisco-asa"].Depth != 2 || byName["cisco"].Depth != 1 || !byName["linux"].Host || byName["cisco-asa"].Host {
		t.Errorf("depth / host: %+v %+v", byName["cisco-asa"], byName["linux"])
	}
	if m := c.Match("", "Cisco ASA 5516-X"); m.Profile != "cisco-asa" || m.Subtype != "firewall" {
		t.Errorf("asa = %+v", m)
	}
	// Subtype rules are inherited: a vendor's AP is an AP by generic's keywords.
	if m := c.Match("1.3.6.1.4.1.2011.2.240", "Huawei AirEngine wireless access point"); m.Profile != "huawei" || m.Subtype != "ap" {
		t.Errorf("huawei ap = %+v", m)
	}
	if m, ok := c.Named("linux", "Linux AP"); !ok || !m.Host || m.Subtype != "ap" {
		t.Errorf("named = %+v %v", m, ok)
	}
	// A firewall vendor's device is a firewall by its OID alone; a keyword rule still comes first.
	for _, x := range []struct{ oid, descr, profile, subtype string }{
		{"1.3.6.1.4.1.25461.2.3.18", "", "paloalto", "firewall"},
		{"1.3.6.1.4.1.8741.1", "TZ 370", "sonicwall", "firewall"},
		{"1.3.6.1.4.1.2620.1.6", "", "checkpoint", "firewall"},
		{"1.3.6.1.4.1.2604.5", "", "sophos", "firewall"},
		{"1.3.6.1.4.1.12356.101.1", "", "fortinet", "firewall"},
		{"1.3.6.1.4.1.12356.106.1", "FortiSwitch-448E", "fortinet", ""}, // fallback: the tables decide
		{"1.3.6.1.4.1.12356.120.1", "FortiAP-231F", "fortinet", "ap"},
		{"1.3.6.1.4.1.2011.2.23", "", "huawei", ""},
	} {
		if m := c.Match(x.oid, x.descr); m.Profile != x.profile || m.Subtype != x.subtype {
			t.Errorf("%s %q = %+v, want %s / %s", x.oid, x.descr, m, x.profile, x.subtype)
		}
	}
	if _, ok := c.Named("gone", ""); ok {
		t.Error("an unknown profile name")
	}
	// Every request carries all profiles: keep that well inside one tunnel frame.
	raw, _ := json.Marshal(wire)
	if len(raw) > 128<<10 {
		t.Errorf("profiles are %d bytes on the wire", len(raw))
	}
	t.Logf("%d profiles, %d bytes on the wire", len(wire), len(raw))
}

func site(t *testing.T, files map[string]string) []catalog.Item[snmpprofile.Profile] {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	items, err := catalog.LoadSite[snmpprofile.Profile](root, Dir)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestSiteFilesAddAndOverride(t *testing.T) {
	items := site(t, map[string]string{
		"10-huawei-ce.yaml": `
name: huawei-ce
extends: huawei
match: {sys_object_id: [1.3.6.1.4.1.2011.2.239]}
samples: [{sys_object_id: 1.3.6.1.4.1.2011.2.239.12, sys_descr: "Huawei CE6881", want: huawei-ce}]
`,
		"20-overrides.yaml": `
- name: generic
  tables: {interfaces: {columns: {alias: 1.3.6.1.4.1.32473.9.18}}}
- name: huawei
  match: {sys_descr: [cloudengine]}
  tables: {cdp: {disabled: true}}
- name: huawei-ce
  tables: {lldp: {enums: {port_id_subtype: {8: custom}}}}
- name: huawei-ce
  device: {default_subtype: router}
`,
	})
	c, err := Build(builtin(t), items)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]edgeproto.SNMPProfile{}
	for _, p := range c.Wire() {
		by[p.Name] = p
	}
	ce, hw, cisco := by["huawei-ce"], by["huawei"], by["cisco"]
	if ce.Depth != 2 || ce.Tables["interfaces"].Columns["alias"] != "1.3.6.1.4.1.32473.9.18" || cisco.Tables["interfaces"].Columns["alias"] != "1.3.6.1.4.1.32473.9.18" {
		t.Errorf("a column overridden in generic reaches every profile: %+v", ce.Tables["interfaces"])
	}
	if _, ok := hw.Tables["cdp"]; ok {
		t.Error("huawei still reads cdp")
	}
	if _, ok := ce.Tables["cdp"]; ok {
		t.Error("huawei-ce inherits the disabled cdp table")
	}
	if _, ok := cisco.Tables["cdp"]; !ok {
		t.Error("cisco lost cdp")
	}
	if ce.Tables["lldp"].Enums["port_id_subtype"][8] != "custom" || ce.Tables["lldp"].Enums["port_id_subtype"][5] != "ifname" {
		t.Errorf("enum merge: %+v", ce.Tables["lldp"].Enums)
	}
	if m := c.Match("1.3.6.1.4.1.2011.2.239.12", ""); m.Profile != "huawei-ce" || m.Subtype != "router" {
		t.Errorf("site default subtype: %+v", m)
	}
	if m := c.Match("", "CloudEngine 6881"); m.Profile != "huawei" {
		t.Errorf("added keyword: %+v", m)
	}
	if m := c.Match("1.3.6.1.4.1.2011.2.239.12", ""); m.Profile != "huawei-ce" {
		t.Errorf("site profile: %+v", m)
	}
	// Built-in samples still hold, and the active catalog is untouched by Build.
	if Current().Match("1.3.6.1.4.1.2011.2.239.12", "").Profile != "huawei" {
		t.Error("Build changed the active catalog")
	}
}

func TestSiteFilesAreValidatedWithPaths(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"unknown field":   {"name: x\nmatchs: {}\n", "matchs"},
		"bad name":        {"name: Huawei_CE\n", "$.name"},
		"unknown parent":  {"name: x\nextends: nobody\n", "$.extends"},
		"cycle":           {"- {name: a, extends: b}\n- {name: b, extends: a}\n", "extends"},
		"generic extends": {"name: generic\nextends: cisco\n", "$.extends"},
		"bad oid":         {"name: x\nmatch: {sys_object_id: [1.3.6.1.4.1.x]}\n", "$.match.sys_object_id[0]"},
		"empty keyword":   {"name: x\nmatch: {sys_descr: [\"\"]}\n", "$.match.sys_descr[0]"},
		"bad kind":        {"name: x\ndevice: {kind: server}\n", "$.device.kind"},
		"both":            {"name: x\ndevice: {subtypes: [{subtype: ap, fallback: true, sys_descr: [x]}]}\n", "$.device.subtypes[0]"},
		"bad default":     {"name: x\ndevice: {default_subtype: nas}\n", "$.device.default_subtype"},
		"wrong subtype":   {"name: x\nmatch: {sys_descr: [xbox]}\nsamples: [{sys_descr: xbox, want: x, subtype: router}]\n", "$.samples[0].subtype"},
		"bad subtype":     {"name: x\ndevice: {subtypes: [{subtype: nas, sys_descr: [nas]}]}\n", "$.device.subtypes[0].subtype"},
		"unknown table":   {"name: x\ntables: {entity: {columns: {a: 1.3.6.1}}}\n", "$.tables.entity"},
		"unknown column":  {"name: x\ntables: {interfaces: {columns: {mtu: 1.3.6.1.2.1.2.2.1.4}}}\n", "$.tables.interfaces.columns.mtu"},
		"bad column oid":  {"name: x\ntables: {arp: {columns: {phys_address: arp}}}\n", "$.tables.arp.columns.phys_address"},
		"unknown enum":    {"name: x\ntables: {arp: {enums: {kind: {1: a}}}}\n", "$.tables.arp.enums.kind"},
		"unknown want":    {"name: x\nsamples: [{sys_descr: x, want: nobody}]\n", "$.samples[0].want"},
		"wrong sample":    {"name: x\nmatch: {sys_descr: [xbox]}\nsamples: [{sys_descr: Huawei, want: x}]\n", "$.samples[0]"},
		// A site keyword that takes the built-in samples elsewhere is caught at the built-in file.
		"breaks builtin": {"name: grabber\nextends: cisco\nmatch: {sys_descr: [huawei]}\n", "huawei.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, Dir)
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "site.yaml"), []byte(c.body), 0o644)
			items, err := catalog.LoadSite[snmpprofile.Profile](root, Dir)
			if err == nil {
				_, err = Build(builtin(t), items)
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to name %s", err, c.want)
			}
			var fe catalog.FieldError
			if err != nil && !errors.As(err, &fe) {
				t.Errorf("err %T is not a catalog.FieldError", err)
			}
		})
	}
}

// The domain is registered and checks catalog.d: an empty or missing directory is the built-in catalog.
func TestDomainBuildsAgainstTheSiteRoot(t *testing.T) {
	var d catalog.Domain
	for _, r := range catalog.Domains() {
		if r.Dir == Dir {
			d = r
		}
	}
	if d.Build == nil {
		t.Fatal("snmp-profiles is not registered")
	}
	if _, err := d.Build(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, Dir), 0o755)
	_ = os.WriteFile(filepath.Join(root, Dir, "x.yaml"), []byte("name: x\nextends: nobody\n"), 0o644)
	if _, err := d.Build(root); err == nil {
		t.Error("a broken site file passed")
	}
	t.Run("example", func(t *testing.T) {
		// The example shipped with the install bundle is all comments and checks as empty.
		example, err := filepath.Abs("../../../../deploy/catalog.d/snmp-profiles")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(example); errors.Is(err, fs.ErrNotExist) {
			t.Skipf("没有 %s（只拷贝了 server 目录），跳过 SNMP 配置示例构建", example)
		} else if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Build(filepath.Dir(example)); err != nil {
			t.Error(err)
		}
	})
	before := Current()
	activate, err := d.Build(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	activate()
	if Current() == before {
		t.Error("activate did not install the new catalog")
	}
}
