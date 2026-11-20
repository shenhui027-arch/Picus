package snmpprofile

import (
	"encoding/json"
	"slices"
	"testing"

	"picus/internal/edgeproto"
)

func TestGenericProfileIsCompleteAndValid(t *testing.T) {
	g := GenericWire()
	if g.Name != Generic || g.Depth != 0 || g.Host || len(g.Match.SysObjectID)+len(g.Match.SysDescr) != 0 {
		t.Errorf("generic = %+v", g)
	}
	if len(g.Tables) != len(edgeproto.SNMPTables) {
		t.Errorf("generic reads %d tables, want all %d", len(g.Tables), len(edgeproto.SNMPTables))
	}
	if err := CheckWire([]edgeproto.SNMPProfile{g}); err != nil {
		t.Fatal(err)
	}
	// CDP stays in the generic profile: every device is asked for it, as before profiles.
	if g.Tables[edgeproto.SNMPTableCDP].Columns["device_id"] != "1.3.6.1.4.1.9.9.23.1.2.1.1.6" {
		t.Errorf("cdp = %+v", g.Tables[edgeproto.SNMPTableCDP])
	}
	// What the platform sends survives JSON, integer enum keys included.
	raw, _ := json.Marshal(g)
	var back edgeproto.SNMPProfile
	if err := json.Unmarshal(raw, &back); err != nil || back.Tables["fdb"].Enums["status"][3] != "learned" {
		t.Errorf("round trip: %v %+v", err, back.Tables["fdb"])
	}
}

func TestKeywordsMatchOnWordBoundariesIgnoringCase(t *testing.T) {
	re := Keywords([]string{"ap", "check point", " pan-os ", ""})
	for s, want := range map[string]bool{
		"Cisco AP 2802": true, "apache": false, "snapshot": false, "CHECK POINT Gaia": true,
		"checkpoint": false, "PAN-OS 10": true, "(ap)": true, "": false,
	} {
		if got := re.MatchString(s); got != want {
			t.Errorf("%q = %v, want %v", s, got, want)
		}
	}
	if Keywords(nil) != nil || Keywords([]string{" "}) != nil {
		t.Error("no keywords, no pattern")
	}
}

func TestSelectRanksCandidates(t *testing.T) {
	p := func(name string, depth int, host bool, oids []string, words ...string) edgeproto.SNMPProfile {
		return edgeproto.SNMPProfile{Name: name, Depth: depth, Host: host, Match: edgeproto.SNMPProfileMatch{SysObjectID: oids, SysDescr: words}}
	}
	profiles := []edgeproto.SNMPProfile{
		GenericWire(),
		p("network", 1, false, nil, "switch", "router"),
		p("linux", 1, true, nil, "linux"),
		p("windows", 1, true, []string{"1.3.6.1.4.1.311"}, "windows"),
		p("cisco", 1, false, []string{"1.3.6.1.4.1.9"}, "cisco"),
		p("cisco-asa", 2, false, nil, "asa"),
		p("huawei", 1, false, []string{"1.3.6.1.4.1.2011"}, "huawei"),
		p("huawei-ce", 2, false, []string{".1.3.6.1.4.1.2011.2.239"}),
		p("huawei-x", 1, false, []string{"1.3.6.1.4.1.2011.2"}),
	}
	m := NewMatcher(profiles)
	for _, c := range []struct{ oid, descr, want string }{
		{"", "", ""},
		{"1.3.6.1.4.1.32473.1", "unknown box", ""},
		{"", "Linux files 6.1", "linux"},
		{"", "Linux switch", "network"},                    // 1: a network profile beats a host one
		{"1.3.6.1.4.1.311.1.1.3", "Linux", "windows"},      // two host profiles: the OID decides
		{"1.3.6.1.4.1.9.1.2114", "Cisco ASA", "cisco-asa"}, // 2: deeper wins over an OID match
		{"1.3.6.1.4.1.2011.2.239.1", "", "huawei-ce"},
		{"1.3.6.1.4.1.2011.2.23", "", "huawei-x"}, // 3: the longer prefix
		{"1.3.6.1.4.1.20110", "", ""},             // prefixes compare by arc, not by character
		{"1.3.6.1.4.1.2011", "", "huawei"},
		{"", "Huawei S5735 switch", "huawei"}, // 4: the earlier keyword
		{"", "Layer 3 switch by Cisco", "network"},
		{"", "Cisco router", "cisco"},
	} {
		got := ""
		i := m.Select(c.oid, c.descr)
		if i >= 0 {
			got = profiles[i].Name
		}
		if got != c.want {
			t.Errorf("Select(%q, %q) = %q, want %q", c.oid, c.descr, got, c.want)
		}
		found := m.Candidates(c.oid, c.descr)
		if (i < 0 && len(found) != 0) || (i >= 0 && (len(found) == 0 || found[0].Index != i)) {
			t.Errorf("Candidates(%q, %q) = %+v, Select = %d", c.oid, c.descr, found, i)
		}
	}
	// 5: the name breaks a tie.
	tie := NewMatcher([]edgeproto.SNMPProfile{p("b", 1, false, nil, "box"), p("a", 1, false, nil, "box")})
	if i := tie.Select("", "box"); i != 1 {
		t.Errorf("tie = %d, want a", i)
	}
}

func TestCandidatesExplainMatchingFeaturesInOrder(t *testing.T) {
	m := NewMatcher([]edgeproto.SNMPProfile{
		{Name: "host", Depth: 3, Host: true, Match: edgeproto.SNMPProfileMatch{SysDescr: []string{"Linux"}}},
		{Name: "vendor", Depth: 1, Match: edgeproto.SNMPProfileMatch{
			SysObjectID: []string{"1.3.6.1.4.1.2011", ".1.3.6.1.4.1.2011.2"},
			SysDescr:    []string{"ap", "Huawei", " Router "},
		}},
		{Name: "other", Depth: 1, Match: edgeproto.SNMPProfileMatch{SysDescr: []string{"router"}}},
	})
	want := []Candidate{
		{Index: 1, OIDPrefix: ".1.3.6.1.4.1.2011.2", DescrKeyword: " Router "},
		{Index: 2, DescrKeyword: "router"},
		{Index: 0, DescrKeyword: "Linux"},
	}
	if got := m.Candidates("1.3.6.1.4.1.2011.2.10", "Linux apache ROUTER HUAWEI"); !slices.Equal(got, want) {
		t.Errorf("candidates = %+v, want %+v", got, want)
	}
}

func TestCheckWireRejectsBadProfiles(t *testing.T) {
	good := GenericWire()
	mutate := func(f func(p *edgeproto.SNMPProfile)) []edgeproto.SNMPProfile {
		raw, _ := json.Marshal(good)
		var p edgeproto.SNMPProfile
		_ = json.Unmarshal(raw, &p)
		f(&p)
		return []edgeproto.SNMPProfile{p}
	}
	for name, profiles := range map[string][]edgeproto.SNMPProfile{
		"no name":       mutate(func(p *edgeproto.SNMPProfile) { p.Name = "" }),
		"bad match oid": mutate(func(p *edgeproto.SNMPProfile) { p.Match.SysObjectID = []string{"1.3.x"} }),
		"empty keyword": mutate(func(p *edgeproto.SNMPProfile) { p.Match.SysDescr = []string{" "} }),
		"unknown table": mutate(func(p *edgeproto.SNMPProfile) { p.Tables["entity"] = p.Tables["arp"] }),
		"missing column": mutate(func(p *edgeproto.SNMPProfile) {
			delete(p.Tables["interfaces"].Columns, "alias")
		}),
		"extra column": mutate(func(p *edgeproto.SNMPProfile) { p.Tables["arp"].Columns["mac"] = "1.3.6.1.2.1.4.22.1.2" }),
		"bad column":   mutate(func(p *edgeproto.SNMPProfile) { p.Tables["arp"].Columns["phys_address"] = "ipNetToMediaPhysAddress" }),
		"unknown enum": mutate(func(p *edgeproto.SNMPProfile) {
			p.Tables["arp"] = edgeproto.SNMPProfileTable{Columns: p.Tables["arp"].Columns, Enums: map[string]map[int]string{"x": {1: "y"}}}
		}),
		"too many": make([]edgeproto.SNMPProfile, edgeproto.MaxSNMPProfiles+1),
	} {
		if err := CheckWire(profiles); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A profile may read fewer tables: a table it leaves out is not read.
	if err := CheckWire(mutate(func(p *edgeproto.SNMPProfile) { delete(p.Tables, "cdp") })); err != nil {
		t.Error(err)
	}
}
