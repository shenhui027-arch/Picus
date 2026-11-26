package edgeproto

import "testing"

func TestNormalizeMachineID(t *testing.T) {
	for raw, want := range map[string]string{
		"0123456789ABCDEF0123456789abcdef\n": "0123456789abcdef0123456789abcdef",
		"00000000000000000000000000000000":   "",
		"0123456789abcdef0123456789abcde":    "",
		"0123456789abcdef0123456789abcdeg":   "",
		"":                                   "",
	} {
		if got := NormalizeMachineID(raw); got != want {
			t.Errorf("NormalizeMachineID(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestNormalizeBootID(t *testing.T) {
	for raw, want := range map[string]string{
		"3F2504E0-4F89-11D3-9A0C-0305E82C3301\n": "3f2504e0-4f89-11d3-9a0c-0305e82c3301",
		"3f2504e0-4f89-11d3-9a0c-0305e82c330":    "",
		"3f2504e0x4f89-11d3-9a0c-0305e82c3301":   "",
		"":                                       "",
	} {
		if got := NormalizeBootID(raw); got != want {
			t.Errorf("NormalizeBootID(%q) = %q, want %q", raw, got, want)
		}
	}
}
