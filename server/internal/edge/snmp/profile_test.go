package snmp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/edge/snmp"
	"picus/internal/edgeproto"
	"picus/internal/edgeproto/snmpprofile"
	"picus/internal/snmpsim"
)

func copyProfile(p edgeproto.SNMPProfile) edgeproto.SNMPProfile {
	raw, _ := json.Marshal(p)
	var out edgeproto.SNMPProfile
	_ = json.Unmarshal(raw, &out)
	return out
}

// A profile decides what is read: its own column OIDs, and no table it leaves out.
func TestWalkProfileReadsWhatTheProfileSays(t *testing.T) {
	sw := snmpsim.GenericDevice()
	d := sw.Device(snmpsim.DemoCommunity)
	for _, it := range sw.Interfaces {
		d.Set(fmt.Sprintf(".1.3.6.1.4.1.32473.9.18.%d", it.Index), snmpsim.Str("private alias "+it.Name))
	}
	addr := serve(t, d)

	acme := copyProfile(snmpprofile.GenericWire())
	acme.Name, acme.Depth = "acme", 1
	acme.Match = edgeproto.SNMPProfileMatch{SysObjectID: []string{"1.3.6.1.4.1.32473"}}
	acme.Tables["interfaces"].Columns["alias"] = ".1.3.6.1.4.1.32473.9.18"
	delete(acme.Tables, "cdp")
	other := copyProfile(snmpprofile.GenericWire())
	other.Name, other.Depth = "other", 1
	other.Match = edgeproto.SNMPProfileMatch{SysDescr: []string{"nothing like it"}}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dev, err := snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity),
		Profiles: []edgeproto.SNMPProfile{snmpprofile.GenericWire(), other, acme}})
	if err != nil {
		t.Fatal(err)
	}
	if dev.Profile != "acme" || dev.CDPNeighbors != nil || dev.Missing["cdp"] != "" || len(dev.Interfaces) != len(sw.Interfaces) {
		t.Fatalf("device = profile %q, cdp %v, missing %v, %d interfaces", dev.Profile, dev.CDPNeighbors, dev.Missing, len(dev.Interfaces))
	}
	for _, it := range dev.Interfaces {
		if !strings.HasPrefix(it.Alias, "private alias ") {
			t.Errorf("interface %d alias %q, want the private column", it.Index, it.Alias)
		}
	}

	// No profile matches: generic, whatever the list holds.
	dev, err = snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity),
		Profiles: []edgeproto.SNMPProfile{other}})
	if err != nil || dev.Profile != snmpprofile.Generic || dev.CDPNeighbors == nil {
		t.Fatalf("fallback: %v %q %v", err, dev.Profile, dev.CDPNeighbors)
	}

	// The platform's generic, site overrides included, comes before the built-in one.
	site := copyProfile(snmpprofile.GenericWire())
	delete(site.Tables, "cdp")
	dev, err = snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity),
		Profiles: []edgeproto.SNMPProfile{other, site}})
	if err != nil || dev.Profile != snmpprofile.Generic || dev.CDPNeighbors != nil {
		t.Fatalf("site generic: %v %q %v", err, dev.Profile, dev.CDPNeighbors)
	}
}

// Profiles are checked before the device is asked anything.
func TestWalkProfileRejectsBadProfiles(t *testing.T) {
	bad := copyProfile(snmpprofile.GenericWire())
	bad.Tables["arp"].Columns["phys_address"] = "not an oid"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: "192.0.2.1:161", Credential: v2c("x"),
		Profiles: []edgeproto.SNMPProfile{bad}})
	if err == nil || !strings.Contains(err.Error(), "档案格式不对") {
		t.Fatalf("err = %v", err)
	}
}

// snmp.walk answers platforms before Edge 1.0.5 exactly as before: the same keys, no profile.
func TestWalkKeepsTheOldAnswer(t *testing.T) {
	addr := serve(t, snmpsim.CiscoSwitch().Device(snmpsim.DemoCommunity))
	dev := walk(t, addr)
	raw, _ := json.Marshal(dev)
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{"addresses", "address", "arp", "bridge_ports", "cdp_neighbors", "fdb", "interfaces", "lldp_chassis_id",
		"lldp_neighbors", "lldp_ports", "sys_descr", "sys_name", "sys_object_id", "sys_services"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
	if len(dev.CDPNeighbors) == 0 {
		t.Error("snmp.walk no longer reads CDP")
	}
}
