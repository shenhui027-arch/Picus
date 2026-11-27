package edgeproto

import "testing"

func TestVersionMatches(t *testing.T) {
	for _, tc := range []struct {
		name, installed, want string
		matches               bool
	}{
		{"plain exact", "1.24.0", "1.24.0", true},
		{"rpm epoch and release", "1:1.24.0-1.el7.ngx", "1.24.0", true},
		{"rpm without epoch", "1.24.0-1.el7.ngx", "1.24.0", true},
		{"multi-digit epoch", "12:1.24.0-1.el7.ngx", "1.24.0", true},
		{"dpkg epoch and revision", "2:1.26.1-3ubuntu2", "1.26.1", true},
		{"dpkg without epoch", "1.26.1~rc1-3ubuntu2", "1.26.1~rc1", true},
		{"dpkg without revision", "2:1.26.1~rc1", "1.26.1~rc1", true},
		{"different dpkg upstream", "1.26.1~rc1-3ubuntu2", "1.26.1", false},
		{"upstream contains hyphen", "1.26.1-rc1-3ubuntu2", "1.26.1", false},
		{"epoch is not numeric", "v1:1.24.0-1.el7.ngx", "1.24.0", false},
		{"epoch is missing digits", ":1.24.0-1.el7.ngx", "1.24.0", false},
		{"different upstream", "1:1.24.0-1.el7.ngx", "1.26.1", false},
		{"full evr exact", "1:1.24.0-1.el7.ngx", "1:1.24.0-1.el7.ngx", true},
		{"full evr different release", "1:1.24.0-1.el7.ngx", "1:1.24.0-2.el7.ngx", false},
		{"full evr different epoch", "1:1.24.0-1.el7.ngx", "0:1.24.0-1.el7.ngx", false},
		{"declared epoch requires exact match", "1:1.24.0-1.el7.ngx", "1:1.24.0", false},
		{"declared revision requires exact match", "2:1.26.1-3ubuntu2", "1.26.1-3ubuntu2", false},
		{"declaration is not normalized", "1.24.0", "1:1.24.0-1.el7.ngx", false},
		{"missing installed", "", "1.24.0", false},
		{"missing want", "1.24.0", "", false},
		{"both empty", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := VersionMatches(tc.installed, tc.want); got != tc.matches {
				t.Fatalf("VersionMatches(%q, %q) = %t, want %t", tc.installed, tc.want, got, tc.matches)
			}
		})
	}
}
