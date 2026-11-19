package hostrules

import (
	"testing"

	"picus/internal/edgeproto"
)

// The two Judges of these categories turn one attribute into a level.
func TestFaultRulesJudge(t *testing.T) {
	rule, ok := Lookup(LocalCertExpiring)
	if !ok {
		t.Fatal("local_cert_expiring is not in the catalog")
	}
	cases := []struct {
		days, level string
	}{
		{"3", High},
		{"7", High},  // a week left is already urgent
		{"-2", High}, // expired
		{"7.5", Medium},
		{"20", Medium},
		{"", Medium}, // an unparseable value never drops a finding
	}
	for _, c := range cases {
		level, ok := rule.Judged("", edgeproto.SecurityItem{Key: "/etc/ssl/certs/site.crt", Attrs: map[string]string{"days": c.days}})
		if !ok || level != c.level {
			t.Errorf("days %q: got %q %v, want %q", c.days, level, ok, c.level)
		}
	}
}

func TestAnomalyRulesJudge(t *testing.T) {
	rule, ok := Lookup(LoadExceedsCores)
	if !ok {
		t.Fatal("load_exceeds_cores is not in the catalog")
	}
	cases := []struct {
		ratio, level string
		ok           bool
	}{
		{"4", High, true},
		{"6.25", High, true},
		{"3.99", Medium, true},
		{"2", Medium, true},
		{"1.99", "", false}, // below twice the cores is not a finding
		{"", "", false},
	}
	for _, c := range cases {
		level, ok := rule.Judged("", edgeproto.SecurityItem{Key: "load", Attrs: map[string]string{"ratio": c.ratio}})
		if ok != c.ok || level != c.level {
			t.Errorf("ratio %q: got %q %v, want %q %v", c.ratio, level, ok, c.level, c.ok)
		}
	}
	// Rules without a Judge report every sighting at their catalog level.
	for _, id := range []string{FileDescriptorsHigh, ConntrackHigh, PIDUsageHigh, TimeWaitExhaustion} {
		r, _ := Lookup(id)
		if level, ok := r.Judged("", edgeproto.SecurityItem{Key: "x"}); !ok || level != Medium {
			t.Errorf("%s: got %q %v", id, level, ok)
		}
	}
}
