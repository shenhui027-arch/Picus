// Package snmpsim is an in-process SNMP agent that answers from a fixed table of values. Tests of the
// Edge's SNMP reader and the demo environment share it: it stands in for a switch so that no real
// network device is needed.
//
// Everything it serves is simulated data. It speaks SNMP v2c (GET, GETNEXT, GETBULK) and ignores a
// request whose community does not match, like a real agent. Packet encoding and decoding come from
// gosnmp; this package only decides what to answer.
package snmpsim

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/gosnmp/gosnmp"
)

// maxDatagram keeps responses inside one Ethernet frame, as a real agent does; a GETBULK that
// would not fit comes back with fewer rows and the manager continues from the last one.
const maxDatagram = 1400

// Value is one typed SNMP value.
type Value struct {
	typ gosnmp.Asn1BER
	v   any
}

func Int(n int) Value          { return Value{gosnmp.Integer, n} }
func Str(s string) Value       { return Value{gosnmp.OctetString, []byte(s)} }
func Bytes(b []byte) Value     { return Value{gosnmp.OctetString, b} }
func OID(s string) Value       { return Value{gosnmp.ObjectIdentifier, "." + strings.TrimPrefix(s, ".")} }
func IP(s string) Value        { return Value{gosnmp.IPAddress, s} }
func Gauge(n uint32) Value     { return Value{gosnmp.Gauge32, uint(n)} }
func Counter(n uint32) Value   { return Value{gosnmp.Counter32, uint(n)} }
func TimeTicks(n uint32) Value { return Value{gosnmp.TimeTicks, uint(n)} }

type oid []uint32

func parseOID(s string) (oid, error) {
	s = strings.TrimPrefix(s, ".")
	if s == "" {
		return nil, errors.New("empty OID")
	}
	parts := strings.Split(s, ".")
	o := make(oid, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("bad OID %q", s)
		}
		o[i] = uint32(n)
	}
	return o, nil
}

func (o oid) String() string {
	var b strings.Builder
	for _, n := range o {
		b.WriteByte('.')
		b.WriteString(strconv.FormatUint(uint64(n), 10))
	}
	return b.String()
}

// cmp orders OIDs the way SNMP does: sub-identifier by sub-identifier, a prefix before its extensions.
func (o oid) cmp(p oid) int {
	for i := 0; i < len(o) && i < len(p); i++ {
		if o[i] != p[i] {
			if o[i] < p[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(o) < len(p):
		return -1
	case len(o) > len(p):
		return 1
	}
	return 0
}

func (o oid) hasPrefix(p oid) bool {
	return len(o) >= len(p) && oid(o[:len(p)]).cmp(p) == 0
}

type entry struct {
	oid oid
	val Value
}

// Device is one simulated agent: an ordered OID -> value table plus the community it answers to.
// Fill it completely before Serve starts; it is read-only while serving.
type Device struct {
	Name      string
	Community string
	// Mute lists OID prefixes the agent never answers for, to simulate a table that times out.
	Mute []string

	entries []entry
	muted   []oid
	sorted  bool
}

// NewDevice returns an empty device.
func NewDevice(name, community string) *Device {
	return &Device{Name: name, Community: community}
}

// Set adds a value, replacing one at the same OID. It panics on a malformed OID: the tables are
// built from code, so a bad OID is a bug.
func (d *Device) Set(o string, v Value) {
	parsed, err := parseOID(o)
	if err != nil {
		panic("snmpsim: " + err.Error())
	}
	d.entries = append(d.entries, entry{parsed, v})
	d.sorted = false
}

// finalize sorts the table and keeps the last value set for each OID.
func (d *Device) finalize() {
	if !d.sorted {
		sort.SliceStable(d.entries, func(i, j int) bool { return d.entries[i].oid.cmp(d.entries[j].oid) < 0 })
		out := d.entries[:0]
		for _, e := range d.entries {
			if n := len(out); n > 0 && out[n-1].oid.cmp(e.oid) == 0 {
				out[n-1] = e
				continue
			}
			out = append(out, e)
		}
		d.entries = out
		d.sorted = true
	}
	d.muted = d.muted[:0]
	for _, m := range d.Mute {
		if p, err := parseOID(m); err == nil {
			d.muted = append(d.muted, p)
		}
	}
}

// next is the first entry strictly after o.
func (d *Device) next(o oid) (entry, bool) {
	i := sort.Search(len(d.entries), func(i int) bool { return d.entries[i].oid.cmp(o) > 0 })
	if i == len(d.entries) {
		return entry{}, false
	}
	return d.entries[i], true
}

func (d *Device) get(o oid) (entry, bool) {
	i := sort.Search(len(d.entries), func(i int) bool { return d.entries[i].oid.cmp(o) >= 0 })
	if i < len(d.entries) && d.entries[i].oid.cmp(o) == 0 {
		return d.entries[i], true
	}
	return entry{}, false
}

func (d *Device) isMuted(o oid) bool {
	for _, m := range d.muted {
		if o.hasPrefix(m) {
			return true
		}
	}
	return false
}

func pduOf(e entry) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: e.oid.String(), Type: e.val.typ, Value: e.val.v}
}

func endOfMib(o oid) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.EndOfMibView}
}

// Serve answers requests arriving on conn until ctx ends (then it returns nil) or the socket
// fails. It closes conn on the way out.
func Serve(ctx context.Context, conn net.PacketConn, d *Device) error {
	d.finalize()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()

	dec := &gosnmp.GoSNMP{}
	buf := make([]byte, 65535)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if resp := d.respond(dec, buf[:n]); resp != nil {
			// A lost response is the same as a lost UDP datagram: the manager retries.
			_, _ = conn.WriteTo(resp, addr)
		}
	}
}

// respond builds the datagram to send back, or nil when the request is to be ignored.
func (d *Device) respond(dec *gosnmp.GoSNMP, req []byte) []byte {
	pkt, err := dec.SnmpDecodePacket(req)
	if err != nil || pkt.Version != gosnmp.Version2c || pkt.Community != d.Community {
		return nil
	}
	names := make([]oid, len(pkt.Variables))
	for i, v := range pkt.Variables {
		o, err := parseOID(v.Name)
		if err != nil {
			return nil
		}
		if d.isMuted(o) {
			return nil
		}
		names[i] = o
	}

	var vars []gosnmp.SnmpPDU
	switch pkt.PDUType {
	case gosnmp.GetRequest:
		for _, o := range names {
			if e, ok := d.get(o); ok {
				vars = append(vars, pduOf(e))
			} else {
				vars = append(vars, gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.NoSuchObject})
			}
		}
	case gosnmp.GetNextRequest:
		for _, o := range names {
			vars = append(vars, d.nextPDU(o))
		}
	case gosnmp.GetBulkRequest:
		vars = d.bulk(names, int(pkt.NonRepeaters), int(pkt.MaxRepetitions))
	default:
		return nil
	}

	out := &gosnmp.SnmpPacket{
		Version: gosnmp.Version2c, Community: pkt.Community, PDUType: gosnmp.GetResponse,
		RequestID: pkt.RequestID, Variables: vars,
	}
	for {
		b, err := out.MarshalMsg()
		if err != nil {
			return nil
		}
		if len(b) <= maxDatagram || len(out.Variables) <= 1 {
			return b
		}
		out.Variables = out.Variables[:(len(out.Variables)+1)/2]
	}
}

func (d *Device) nextPDU(o oid) gosnmp.SnmpPDU {
	if e, ok := d.next(o); ok {
		return pduOf(e)
	}
	return endOfMib(o)
}

// bulk implements GETBULK (RFC 3416 4.2.3): the first nonRepeaters names are answered like GETNEXT,
// the rest are walked maxRep times, one row per round.
func (d *Device) bulk(names []oid, nonRep, maxRep int) []gosnmp.SnmpPDU {
	nonRep = max(0, min(nonRep, len(names)))
	var vars []gosnmp.SnmpPDU
	for _, o := range names[:nonRep] {
		vars = append(vars, d.nextPDU(o))
	}
	cur := append([]oid(nil), names[nonRep:]...)
	for r := 0; r < maxRep && len(cur) > 0; r++ {
		done := true
		for i, o := range cur {
			p := d.nextPDU(o)
			vars = append(vars, p)
			if p.Type != gosnmp.EndOfMibView {
				done = false
				cur[i], _ = parseOID(p.Name)
			}
		}
		if done {
			break
		}
	}
	return vars
}
