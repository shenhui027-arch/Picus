package skilltool

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestDetectedVersion(t *testing.T) {
	for _, tt := range []struct {
		component, raw, flavor string
		parts                  []int
	}{
		{"redis", "7.2.4", "", []int{7, 2, 4}},
		{"mysql", "8.4.3", "", []int{8, 4, 3}},
		{"mysql", "5.7.44-log", "", []int{5, 7, 44}},
		{"mysql", "10.11.6-MariaDB-1:10.11.6+maria~ubu2204", "mariadb", []int{10, 11, 6}},
		{"mysql", "5.5.5-10.3.39-MariaDB", "mariadb", []int{10, 3, 39}},
		{"tidb", "8.0.11-TiDB-v7.5.1", "", []int{7, 5, 1}},
		{"tidb", "v7.5.1", "", []int{7, 5, 1}},
		{"starrocks", "3.2.4-ab12cd3", "", []int{3, 2, 4}},
		{"starrocks", "3.2.4 ab12cd3", "", []int{3, 2, 4}},
		{"doris", "doris-2.1.3-rc04-abcdef", "", []int{2, 1, 3}},
		{"doris", "Doris version doris-2.1.3", "", []int{2, 1, 3}},
		{"postgres", "16.4 (Debian 16.4-1.pgdg120+1)", "", []int{16, 4}},
		{"postgres", "9.6.24", "", []int{9, 6, 24}},
		{"postgres", "17beta1", "", []int{17}},
		{"kafka", "3.9 kraft", "kraft", []int{3, 9}},
		{"kafka", "2.8 zookeeper", "zookeeper", []int{2, 8}},
		{"zookeeper", "3.9.2-e454e8c, built on Monday", "", []int{3, 9, 2}},
		{"tidb-pd", "v7.5.1", "", []int{7, 5, 1}},
	} {
		raw, traits := tt.raw, map[string]string{}
		if tt.component == "kafka" {
			raw, _, _ = strings.Cut(raw, " ")
			traits["mode"] = tt.flavor
		} else if tt.flavor != "" {
			traits["flavor"] = tt.flavor
		}
		got, ok := DetectedVersion(tt.component, raw, traits)
		if !ok || got.Raw != raw || !maps.Equal(got.Traits, traits) || !slices.Equal(got.Parts, tt.parts) {
			t.Errorf("%s %q => %+v %t", tt.component, tt.raw, got, ok)
		}
	}
	for _, tt := range [][2]string{{"missing", "1.2.3"}, {"tidb", "8.0.11"}, {"redis", "unknown"}, {"redis", "7..4"}, {"kafka", "3.9 unknown"}} {
		if _, ok := DetectedVersion(tt[0], tt[1], nil); ok {
			t.Errorf("parsed unsupported %v", tt)
		}
	}
}

func TestVersionRanges(t *testing.T) {
	for _, tt := range []struct {
		raw, ranges string
		match       bool
	}{
		{"8.0.22", ">=8.0.22", true},
		{"8.0.21", ">=8.0.22", false},
		{"5.7.44", ">=5.7 <8.0", true},
		{"8.0", ">=5.7 <8.0", false},
		{"9.5.9", "<9.6 || >=10", true},
		{"9.6", "<9.6 || >=10", false},
		{"10.0", "<9.6 || >=10", true},
		{"10", "=10.0.0 <=10.0", true},
		{"10", ">10.0.0", false},
		{"10", "", true},
	} {
		v, _ := DetectedVersion("postgres", tt.raw, nil)
		if CheckVersions(tt.ranges) != nil || v.Matches(tt.ranges) != tt.match {
			t.Errorf("%s matches %q: want %t", tt.raw, tt.ranges, tt.match)
		}
	}
	for _, expression := range []string{"10", ">= 8.0", ">=8.x", ">=8.", ">=8 ||", "|| >8", ">=8.0 <+9", ">=999999999999999999999"} {
		if CheckVersions(expression) == nil || (Version{Parts: []int{8}}).Matches(expression) {
			t.Errorf("accepted invalid range %q", expression)
		}
	}
}

func TestMySQLCalendarVersions(t *testing.T) {
	for _, tc := range []struct{ raw, bounds string }{
		{"9.7", ">=9.7 <26.7"},
		{"26.7", ">9.7 <26.10"},
		{"26.10", ">26.7"},
	} {
		version, ok := DetectedVersion("mysql", tc.raw, map[string]string{"flavor": "mysql"})
		if !ok || !version.Matches(tc.bounds) {
			t.Fatalf("%s does not match %s: %+v", tc.raw, tc.bounds, version)
		}
	}
}
