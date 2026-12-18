package httpapi

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckDialAddr(t *testing.T) {
	blocked := []string{
		"169.254.169.254",
		"169.254.170.2",
		"169.254.1.1",
		"fe80::1",
		"fe80::1%eth0",
		"224.0.0.251",
		"ff02::1",
		"0.0.0.0",
		"::",
		"100.100.100.200",
		"fd00:ec2::254",
		"::ffff:169.254.169.254",
		"::ffff:100.100.100.200",
		"::ffff:0.0.0.0",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			// Handle zone ID case such as fe80::1%eth0 via ResolveIPAddr.
			resolved, err := net.ResolveIPAddr("ip", raw)
			if err != nil {
				t.Fatalf("parse/resolve %q: %v", raw, err)
			}
			ip = resolved.IP
		}
		if err := CheckDialAddr(ip); !errors.Is(err, ErrBlockedDial) {
			t.Fatalf("CheckDialAddr(%s) = %v, want ErrBlockedDial", raw, err)
		}
	}

	allowed := []string{
		"127.0.0.1",
		"::1",
		"10.0.1.5",
		"172.16.42.10",
		"192.168.1.25",
		"8.8.8.8",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid IP literal %q", raw)
		}
		if err := CheckDialAddr(ip); err != nil {
			t.Fatalf("CheckDialAddr(%s) unexpected error = %v", raw, err)
		}
	}
}

func TestSafeClientBlocksMetadataAndProxyBypassButAllowsLoopback(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)

	client := NewSafeClient(2 * time.Second)

	// Loopback succeeds directly and bypasses HTTP_PROXY.
	resp, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("GET loopback failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback status = %d, want 200", resp.StatusCode)
	}
	if targetHits.Load() != 1 || proxyHits.Load() != 0 {
		t.Fatalf("hits target=%d proxy=%d, want 1 and 0", targetHits.Load(), proxyHits.Load())
	}

	// Metadata/link-local/unspecified targets fail before connect, even with HTTP_PROXY set.
	for _, blockedURL := range []string{
		"http://169.254.169.254/latest/meta-data",
		"http://100.100.100.200/latest/meta-data",
		"http://[fd00:ec2::254]/latest/meta-data",
		"http://0.0.0.0:8080/",
	} {
		req, err := http.NewRequest(http.MethodGet, blockedURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			t.Fatalf("expected request to %s to be blocked", blockedURL)
		} else if !errors.Is(err, ErrBlockedDial) {
			t.Fatalf("request to %s error = %v, want ErrBlockedDial", blockedURL, err)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxyHits = %d, want 0 (HTTP_PROXY must not bypass safe dial)", proxyHits.Load())
	}
}

func TestSafeClientRedirectDefaultAndOption(t *testing.T) {
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer final.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, final.URL, http.StatusFound)
	}))
	defer redirector.Close()

	noRedir := NewSafeClient(2 * time.Second)
	resp, err := noRedir.Get(redirector.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("default client status = %d, want 302 (no redirect)", resp.StatusCode)
	}

	follow := NewSafeClient(2*time.Second, WithFollowRedirects(true))
	resp, err = follow.Get(redirector.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("follow client status = %d, want 200", resp.StatusCode)
	}
}
