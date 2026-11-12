// Package snmp reads network devices over SNMP on behalf of the Edge: it finds which addresses
// answer (Probe) and reads the tables of one device (Walk). It only reads. Credentials arrive with
// each call, live for that call and never reach a log or an error message.
//
// The package returns the tables as the device reports them. Deciding what they mean (which
// device is which, who is cabled to whom) is the server's job.
package snmp

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"

	"picus/internal/edgeproto"
)

const defaultPort = 161

// client is one connected SNMP session.
type client struct {
	g       *gosnmp.GoSNMP
	stop    func() bool
	secrets []string
}

// dial prepares a session and "connects" its UDP socket (no packet is sent yet). Cancelling ctx
// closes the socket, so a request in flight returns at once instead of waiting out its timeout.
func dial(ctx context.Context, host string, port uint16, cred edgeproto.SNMPCredential, timeout time.Duration, retries int) (*client, error) {
	g := &gosnmp.GoSNMP{
		Target:         host,
		Port:           port,
		Transport:      "udp",
		Timeout:        timeout,
		Retries:        retries,
		Context:        ctx,
		MaxRepetitions: maxRepetitions,
	}
	c := &client{g: g, secrets: credentialSecrets(cred)}
	if err := applyCredential(g, cred); err != nil {
		return nil, err
	}
	if err := g.Connect(); err != nil {
		return nil, c.fail(ctx, err)
	}
	conn := g.Conn
	c.stop = context.AfterFunc(ctx, func() { conn.Close() })
	return c, nil
}

func (c *client) close() {
	c.stop()
	if c.g.Conn != nil {
		c.g.Conn.Close()
	}
}

// fail turns a library error into one that is safe to show: cancellation keeps its identity, and
// anything that happens to contain a secret has it masked.
func (c *client) fail(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return redacted{redact(err.Error(), c.secrets)}
}

type redacted struct{ msg string }

func (e redacted) Error() string { return e.msg }

func redact(msg string, secrets []string) string {
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return msg
}

func credentialSecrets(c edgeproto.SNMPCredential) []string {
	return []string{c.Community, c.AuthPassword, c.PrivPassword}
}

var authProtocols = map[string]gosnmp.SnmpV3AuthProtocol{
	"MD5": gosnmp.MD5, "SHA": gosnmp.SHA, "SHA224": gosnmp.SHA224,
	"SHA256": gosnmp.SHA256, "SHA384": gosnmp.SHA384, "SHA512": gosnmp.SHA512,
}

var privProtocols = map[string]gosnmp.SnmpV3PrivProtocol{
	"DES": gosnmp.DES, "AES": gosnmp.AES, "AES192": gosnmp.AES192, "AES256": gosnmp.AES256,
}

// applyCredential sets the version and security of a session. The v3 security level follows what
// was supplied: no protocols is noAuthNoPriv, an auth protocol alone is authNoPriv, both is authPriv.
// Errors name the field, never its value.
func applyCredential(g *gosnmp.GoSNMP, c edgeproto.SNMPCredential) error {
	switch c.Version {
	case "2c":
		if c.Community == "" {
			return fmt.Errorf("SNMP v2c 缺少 community")
		}
		g.Version = gosnmp.Version2c
		g.Community = c.Community
		return nil
	case "3":
	default:
		return fmt.Errorf("不支持的 SNMP 版本 %q（只支持 2c 和 3）", c.Version)
	}

	if c.Username == "" {
		return fmt.Errorf("SNMP v3 缺少用户名")
	}
	usm := &gosnmp.UsmSecurityParameters{
		UserName:               c.Username,
		AuthenticationProtocol: gosnmp.NoAuth,
		PrivacyProtocol:        gosnmp.NoPriv,
	}
	flags := gosnmp.NoAuthNoPriv
	if c.AuthProtocol != "" {
		p, ok := authProtocols[strings.ToUpper(c.AuthProtocol)]
		if !ok {
			return fmt.Errorf("不支持的 SNMP v3 认证协议 %q", c.AuthProtocol)
		}
		if c.AuthPassword == "" {
			return fmt.Errorf("SNMP v3 设置了认证协议但没有认证密码")
		}
		usm.AuthenticationProtocol, usm.AuthenticationPassphrase = p, c.AuthPassword
		flags = gosnmp.AuthNoPriv
	}
	if c.PrivProtocol != "" {
		p, ok := privProtocols[strings.ToUpper(c.PrivProtocol)]
		if !ok {
			return fmt.Errorf("不支持的 SNMP v3 加密协议 %q", c.PrivProtocol)
		}
		if c.AuthProtocol == "" {
			return fmt.Errorf("SNMP v3 不能只加密不认证，请同时设置认证协议")
		}
		if c.PrivPassword == "" {
			return fmt.Errorf("SNMP v3 设置了加密协议但没有加密密码")
		}
		usm.PrivacyProtocol, usm.PrivacyPassphrase = p, c.PrivPassword
		flags = gosnmp.AuthPriv
	}
	g.Version = gosnmp.Version3
	g.SecurityModel = gosnmp.UserSecurityModel
	g.MsgFlags = flags
	g.SecurityParameters = usm
	return nil
}

// splitHostPort accepts "host", "host:port", "ip", "[v6]:port" and a bare IPv6 address.
func splitHostPort(addr string) (string, uint16, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", 0, fmt.Errorf("地址是空的")
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		// No port: a bare name, IPv4 address or (unbracketed) IPv6 address.
		return strings.Trim(addr, "[]"), defaultPort, nil
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || port == 0 {
		return "", 0, fmt.Errorf("端口 %q 不对", portStr)
	}
	if host == "" {
		return "", 0, fmt.Errorf("地址缺少主机")
	}
	return host, uint16(port), nil
}
