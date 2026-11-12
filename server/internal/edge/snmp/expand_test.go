package snmp

import (
	"context"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"

	"picus/internal/edgeproto"
)

func TestExpandTargets(t *testing.T) {
	expand := func(targets ...string) ([]string, bool, map[string]string) {
		aps, truncated, invalid := expandTargets(context.Background(), targets)
		var got []string
		for _, ap := range aps {
			got = append(got, ap.String())
		}
		return got, truncated, invalid
	}

	got, truncated, invalid := expand("10.0.0.1", "10.0.0.2:1161", "[2001:db8::1]:162", "10.0.0.1", "192.168.5.0/30", "bad target!")
	want := "10.0.0.1:161,10.0.0.2:1161,[2001:db8::1]:162,192.168.5.1:161,192.168.5.2:161" // network and broadcast dropped
	if strings.Join(got, ",") != want || truncated || invalid["bad target!"] == "" {
		t.Fatalf("got %v truncated=%v invalid=%v", got, truncated, invalid)
	}

	got, truncated, _ = expand("10.0.0.0/16")
	if len(got) != edgeproto.MaxProbeAddresses || !truncated {
		t.Fatalf("/16 gave %d addresses truncated=%v", len(got), truncated)
	}
	if got, truncated, _ = expand("10.0.0.0/22"); len(got) != 1022 || truncated {
		t.Fatalf("/22 gave %d truncated=%v", len(got), truncated)
	}
}

func TestApplyCredentialV3(t *testing.T) {
	level := func(c edgeproto.SNMPCredential) (gosnmp.SnmpV3MsgFlags, error) {
		g := &gosnmp.GoSNMP{}
		err := applyCredential(g, c)
		return g.MsgFlags, err
	}
	c := edgeproto.SNMPCredential{Version: "3", Username: "u"}
	if f, err := level(c); err != nil || f != gosnmp.NoAuthNoPriv {
		t.Fatalf("no protocols: %v %v", f, err)
	}
	c.AuthProtocol, c.AuthPassword = "sha256", "auth-password-1"
	if f, err := level(c); err != nil || f != gosnmp.AuthNoPriv {
		t.Fatalf("auth only: %v %v", f, err)
	}
	c.PrivProtocol, c.PrivPassword = "AES", "priv-password-1"
	if f, err := level(c); err != nil || f != gosnmp.AuthPriv {
		t.Fatalf("auth and priv: %v %v", f, err)
	}
	c.AuthProtocol = "ROT13"
	if _, err := level(c); err == nil || strings.Contains(err.Error(), "auth-password-1") {
		t.Fatalf("unknown protocol: %v", err)
	}
}
