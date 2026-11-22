package skillclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"time"
)

// TLSConfig builds the connection's TLS configuration for the host being dialed.
func TLSConfig(t *Target, serverName string, defaultMode string) (cfg *tls.Config, enabled bool, err error) {
	mode := t.TLS
	if mode == "" {
		mode = defaultMode
		if len(t.CA) > 0 {
			mode = "verify"
		}
	}
	if mode == "disable" {
		return nil, false, nil
	}

	cfg = &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}
	switch mode {
	case "skip-verify":
		cfg.InsecureSkipVerify = true
	case "verify":
		if len(t.CA) > 0 {
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM(t.CA) {
				return nil, false, Errorf(KindConfig, "CA file contains no PEM certificate")
			}
			verifyChainOnly(cfg)
		}
	default:
		return nil, false, Errorf(KindConfig, "TLS mode is not supported")
	}
	return cfg, true, nil
}

func verifyChainOnly(cfg *tls.Config) {
	roots := cfg.RootCAs
	cfg.InsecureSkipVerify = true
	cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("tls: server sent no certificate")
		}
		leaf, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return err
		}
		intermediates := x509.NewCertPool()
		for _, raw := range rawCerts[1:] {
			cert, err := x509.ParseCertificate(raw)
			if err != nil {
				return err
			}
			intermediates.AddCert(cert)
		}
		_, err = leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates})
		return err
	}
}

func tlsDial(lifetime, ctx context.Context, d *Dialer, network, address string, cfg *tls.Config) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.dialContext(lifetime, ctx, network, address)
	if err != nil || cfg == nil {
		return conn, err
	}
	secure := tls.Client(conn, cfg)
	if err := secure.HandshakeContext(ctx); err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, Errorf(KindTimeout, "%s", ctx.Err())
		}
		return nil, &Error{Kind: KindTLS, Msg: err.Error()}
	}
	return secure, nil
}

