package skillclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTLSConfig(t *testing.T) {
	ca, cert := testCertificate(t, []net.IP{net.ParseIP("127.0.0.1")}, nil)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	address := server.Listener.Addr().String()
	host, _, _ := net.SplitHostPort(address)
	for _, tc := range []struct {
		name, mode, serverName string
		ca                     []byte
		want                   Kind
	}{
		{"matching SAN", "verify", host, ca, ""},
		{"mismatched SAN", "verify", "wrong.example.com", ca, KindTLS},
		{"system CAs", "verify", host, nil, KindTLS},
		{"skip verification", "skip-verify", "wrong.example.com", nil, ""},
		{"bad PEM", "verify", host, []byte("invalid"), KindConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, enabled, err := TLSConfig(&Target{TLS: tc.mode, CA: tc.ca}, tc.serverName, "disable")
			if tc.want == KindConfig {
				requireKind(t, err, tc.want)
				return
			}
			if err != nil || !enabled {
				t.Fatalf("TLS configuration: %v, enabled=%v", err, enabled)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, err := tlsDial(ctx, ctx, NewDialer([]string{address}, time.Second, 0), "tcp", address, cfg)
			if tc.want != "" {
				requireKind(t, err, tc.want)
			} else if err != nil {
				t.Fatal(err)
			}
			if conn != nil {
				conn.Close()
			}
		})
	}
	cfg, enabled, err := TLSConfig(&Target{TLS: "disable"}, host, "verify")
	if cfg != nil || enabled || err != nil {
		t.Fatalf("disable returned a TLS config: %v %v", enabled, err)
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	endpoint := plain.Listener.Addr().String()
	conn, err := tlsDial(ctx, ctx, NewDialer([]string{endpoint}, time.Second, 0), "tcp", endpoint, cfg)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func testCertificate(t *testing.T, ips []net.IP, dnsNames []string) ([]byte, tls.Certificate) {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	caKey, leafKey := key(), key()
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Picus test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "unnamed test server"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: ips,
		DNSNames:    dnsNames,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), tls.Certificate{
		Certificate: [][]byte{leafDER}, PrivateKey: leafKey,
	}
}
