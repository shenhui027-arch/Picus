package snmp

import (
	"encoding/hex"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
)

// octets returns the bytes of an OCTET STRING value, nil for any other type.
func octets(p gosnmp.SnmpPDU) []byte {
	if p.Type != gosnmp.OctetString {
		return nil
	}
	switch v := p.Value.(type) {
	case []byte:
		return v
	case string:
		return []byte(v)
	}
	return nil
}

// text is an OCTET STRING as display text: surrounding blanks and NULs trimmed, bad UTF-8 replaced.
func text(p gosnmp.SnmpPDU) string {
	b := octets(p)
	return strings.ToValidUTF8(strings.Trim(string(b), "\x00 \t\r\n"), "?")
}

// integer reads any of SNMP's integer types.
func integer(p gosnmp.SnmpPDU) (int64, bool) {
	switch v := p.Value.(type) {
	case int:
		return int64(v), true
	case uint:
		return int64(v), true
	case uint32:
		return int64(v), true
	case int64:
		return v, true
	case uint64:
		if v > 1<<63-1 {
			return 0, false
		}
		return int64(v), true
	}
	return 0, false
}

// oidValue reads an OBJECT IDENTIFIER value without its leading dot.
func oidValue(p gosnmp.SnmpPDU) string {
	if p.Type != gosnmp.ObjectIdentifier {
		return ""
	}
	s, _ := p.Value.(string)
	return strings.TrimPrefix(s, ".")
}

// macText formats a 6-byte physical address as lower case, colon separated hex; anything else is "".
func macText(b []byte) string {
	if len(b) != 6 {
		return ""
	}
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 17)
	for i, x := range b {
		if i > 0 {
			out = append(out, ':')
		}
		out = append(out, digits[x>>4], digits[x&15])
	}
	return string(out)
}

func printable(b []byte) bool {
	if len(b) == 0 || !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// LLDP identifier subtypes. The two id kinds number their subtypes differently (IEEE 802.1AB
// LldpChassisIdSubtype and LldpPortIdSubtype), and both map onto one set of names.
type idKind int

const (
	chassisID idKind = iota
	portID
)

var chassisSubtypes = map[int]string{1: "chassis", 2: "ifalias", 3: "port", 4: "mac", 5: "ip", 6: "ifname", 7: "local"}
var portSubtypes = map[int]string{1: "ifalias", 2: "port", 3: "mac", 4: "ip", 5: "ifname", 6: "agent", 7: "local"}

// decodeLLDPID names the subtype and renders the id as text: a MAC as lower case colon-separated
// hex, a network address as an IP, everything else as the string it is when printable and as plain
// hex when it is not. An unknown subtype gets the empty name and the same text rules.
func decodeLLDPID(kind idKind, subtype int, raw []byte) (name, value string) {
	if kind == chassisID {
		name = chassisSubtypes[subtype]
	} else {
		name = portSubtypes[subtype]
	}
	switch name {
	case "mac":
		if m := macText(raw); m != "" {
			return name, m
		}
	case "ip":
		// networkAddress: one byte of address family (IANA: 1 = IPv4, 2 = IPv6) then the address.
		if len(raw) == 5 && raw[0] == 1 || len(raw) == 17 && raw[0] == 2 {
			if ip, ok := netip.AddrFromSlice(raw[1:]); ok {
				return name, ip.String()
			}
		}
	}
	if printable(raw) {
		return name, strings.TrimSpace(string(raw))
	}
	return name, hex.EncodeToString(raw)
}
