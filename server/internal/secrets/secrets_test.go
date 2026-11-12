package secrets

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testKey = strings.Repeat("0123456789abcdef", 2)

func newBox(t *testing.T, key string) *Box {
	t.Helper()
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestSealOpenRoundTrip(t *testing.T) {
	box := newBox(t, testKey)
	sealed, err := box.Seal("notify.channel", []byte("https://example.com/hook?token=abc"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("token=abc")) {
		t.Fatal("sealed value contains the plaintext")
	}
	got, err := box.Open("notify.channel", sealed)
	if err != nil || string(got) != "https://example.com/hook?token=abc" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	again, _ := box.Seal("notify.channel", []byte("https://example.com/hook?token=abc"))
	if bytes.Equal(sealed, again) {
		t.Fatal("two seals of the same value are identical: nonce is reused")
	}
}

func TestOpenRejectsWhatIsNotTheirs(t *testing.T) {
	box := newBox(t, testKey)
	sealed, _ := box.Seal("notify.channel", []byte("secret"))

	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 1

	cases := map[string]func() error{
		"other purpose": func() error { _, err := box.Open("other", sealed); return err },
		"tampered":      func() error { _, err := box.Open("notify.channel", tampered); return err },
		"other key": func() error {
			_, err := newBox(t, strings.Repeat("z", 40)).Open("notify.channel", sealed)
			return err
		},
		"too short": func() error { _, err := box.Open("notify.channel", sealed[:5]); return err },
		"unknown version": func() error {
			wrong := bytes.Clone(sealed)
			wrong[0] = 0x02
			_, err := box.Open("notify.channel", wrong)
			return err
		},
	}
	for name, open := range cases {
		if open() == nil {
			t.Errorf("%s: Open succeeded", name)
		}
	}
}

func TestNewRejectsShortKey(t *testing.T) {
	if _, err := New("too-short"); err == nil {
		t.Fatal("expected an error for a short key")
	}
}

func TestLoadGeneratesOnceAndReusesIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first, err := Load("", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "secret_key")); err != nil {
		t.Fatalf("key file not written: %v", err)
	}
	sealed, _ := first.Seal("p", []byte("v"))

	second, err := Load("", dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := second.Open("p", sealed); err != nil || string(got) != "v" {
		t.Fatalf("second Load derived another key: %q, %v", got, err)
	}
}

func TestLoadPrefersConfiguredKey(t *testing.T) {
	dir := t.TempDir()
	box, err := Load(testKey, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "secret_key")); err == nil {
		t.Fatal("a configured key must not create a key file")
	}
	sealed, _ := box.Seal("p", []byte("v"))
	if _, err := newBox(t, testKey).Open("p", sealed); err != nil {
		t.Fatal(err)
	}
}
