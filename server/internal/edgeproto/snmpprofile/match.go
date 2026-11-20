package snmpprofile

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"picus/internal/edgeproto"
)

// Matcher picks the profile of a device from its sysObjectID and sysDescr. Build it once per
// profile list; it is safe for concurrent use.
type Matcher struct {
	profiles []edgeproto.SNMPProfile
	oids     [][][]string // per profile, the OID prefixes split into arcs
	words    []*regexp.Regexp
}

func NewMatcher(profiles []edgeproto.SNMPProfile) *Matcher {
	m := &Matcher{profiles: profiles}
	for _, p := range profiles {
		var prefixes [][]string
		for _, o := range p.Match.SysObjectID {
			if arcs := splitOID(o); len(arcs) > 0 {
				prefixes = append(prefixes, arcs)
			}
		}
		m.oids = append(m.oids, prefixes)
		m.words = append(m.words, Keywords(p.Match.SysDescr))
	}
	return m
}

// Select returns the index of the device's profile, -1 when none matches (the caller then uses
// generic). A profile matches when one of its OID prefixes is a prefix of sysObjectID or one of
// its keywords is in sysDescr. Of several, the first by:
//
//  1. a network profile before a host one: a vendor's mark or a network word outweighs "Linux";
//  2. the deeper in the inheritance, the more specific;
//  3. the longer the matching OID prefix (none counts 0);
//  4. the earlier its keyword appears in sysDescr (none counts last): vendors lead their descriptions;
//  5. the name.
func (m *Matcher) Select(sysObjectID, sysDescr string) int {
	device := splitOID(sysObjectID)
	type candidate struct {
		index, oid, at int
	}
	var found []candidate
	for i := range m.profiles {
		c := candidate{index: i, at: -1}
		for _, prefix := range m.oids[i] {
			if len(prefix) <= len(device) && slices.Equal(prefix, device[:len(prefix)]) {
				c.oid = max(c.oid, len(prefix))
			}
		}
		if re := m.words[i]; re != nil {
			if loc := re.FindStringIndex(sysDescr); loc != nil {
				c.at = loc[0]
			}
		}
		if c.oid > 0 || c.at >= 0 {
			found = append(found, c)
		}
	}
	if len(found) == 0 {
		return -1
	}
	best := slices.MinFunc(found, func(a, b candidate) int {
		pa, pb := m.profiles[a.index], m.profiles[b.index]
		return cmp.Or(
			compareBool(pa.Host, pb.Host),
			cmp.Compare(pb.Depth, pa.Depth),
			cmp.Compare(b.oid, a.oid),
			compareAt(a.at, b.at),
			strings.Compare(pa.Name, pb.Name),
		)
	})
	return best.index
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

// compareAt orders keyword positions ascending, with "no keyword" (-1) last.
func compareAt(a, b int) int {
	switch {
	case a == b:
		return 0
	case a < 0:
		return 1
	case b < 0:
		return -1
	}
	return cmp.Compare(a, b)
}

func splitOID(s string) []string {
	s = strings.TrimPrefix(strings.TrimSpace(s), ".")
	if s == "" {
		return nil
	}
	return strings.Split(s, ".")
}

// Keywords compiles keywords into one case-insensitive pattern that matches any of them on word
// boundaries ("ap" is not in "apache"); nil for none.
func Keywords(words []string) *regexp.Regexp {
	var quoted []string
	for _, w := range words {
		if w = strings.TrimSpace(w); w != "" {
			quoted = append(quoted, regexp.QuoteMeta(w))
		}
	}
	if len(quoted) == 0 {
		return nil
	}
	return regexp.MustCompile(`(?i)\b(?:` + strings.Join(quoted, "|") + `)\b`)
}
