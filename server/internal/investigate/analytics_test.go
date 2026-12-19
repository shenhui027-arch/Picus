package investigate

import (
	"testing"
	"time"
)

func TestParseAnalyticsParams(t *testing.T) {
	if d, ok := parseAnalyticsDays(""); !ok || d != defaultAnalyticsDays {
		t.Fatalf("default days = (%d, %v)", d, ok)
	}
	for _, raw := range []string{"7", "14", "30"} {
		if _, ok := parseAnalyticsDays(raw); !ok {
			t.Fatalf("expected %s to be accepted", raw)
		}
	}
	if _, ok := parseAnalyticsDays("90"); ok {
		t.Fatal("expected 90 to be rejected")
	}
	if _, _, ok := parseAnalyticsLocation("Local", nil); ok {
		t.Fatal("expected Local to be rejected")
	}
	if loc, tz, ok := parseAnalyticsLocation("", time.Local); !ok || loc != time.UTC || tz != "UTC" {
		t.Fatalf("expected UTC fallback when default is Local, got %v %q %v", loc, tz, ok)
	}
	if r := ratioOpt(0, 0); r != nil {
		t.Fatalf("expected nil ratio for zero denominator, got %v", *r)
	}
	if r := ratioOpt(3, 4); r == nil || *r != 0.75 {
		t.Fatalf("expected 0.75, got %v", r)
	}
}
