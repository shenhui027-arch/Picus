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
	oids     [][]oidPrefix
	words    []*regexp.Regexp
}

type oidPrefix struct {
	value string
	arcs  []string
}

type matchCandidate struct {
	index, oidLength int
	oidPrefix        string
	keyword          []int
}

// Candidate identifies a matched profile and the original features that matched.
type Candidate struct {
	Index        int
	OIDPrefix    string
	DescrKeyword string
}

func NewMatcher(profiles []edgeproto.SNMPProfile) *Matcher {
	m := &Matcher{profiles: profiles}
	for _, p := range profiles {
		var prefixes []oidPrefix
		for _, o := range p.Match.SysObjectID {
			if arcs := splitOID(o); len(arcs) > 0 {
				prefixes = append(prefixes, oidPrefix{value: o, arcs: arcs})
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
	found := m.matching(sysObjectID, sysDescr)
	if len(found) == 0 {
		return -1
	}
	return slices.MinFunc(found, m.compare).index
}

// Candidates returns every match in Select's order, with the features that matched.
func (m *Matcher) Candidates(sysObjectID, sysDescr string) []Candidate {
	found := m.matching(sysObjectID, sysDescr)
	slices.SortStableFunc(found, m.compare)
	out := make([]Candidate, 0, len(found))
	for _, c := range found {
		item := Candidate{Index: c.index, OIDPrefix: c.oidPrefix}
		if c.keyword != nil {
			item.DescrKeyword = OriginalKeyword(m.profiles[c.index].Match.SysDescr, sysDescr[c.keyword[0]:c.keyword[1]])
		}
		out = append(out, item)
	}
	return out
}

func (m *Matcher) matching(sysObjectID, sysDescr string) []matchCandidate {
	device := splitOID(sysObjectID)
	var found []matchCandidate
	for i := range m.profiles {
		c := matchCandidate{index: i}
		for _, prefix := range m.oids[i] {
			n := len(prefix.arcs)
			if n > c.oidLength && n <= len(device) && slices.Equal(prefix.arcs, device[:n]) {
				c.oidLength, c.oidPrefix = n, prefix.value
			}
		}
		if re := m.words[i]; re != nil {
			c.keyword = re.FindStringIndex(sysDescr)
		}
		if c.oidLength > 0 || c.keyword != nil {
			found = append(found, c)
		}
	}
	return found
}

func (m *Matcher) compare(a, b matchCandidate) int {
	pa, pb := m.profiles[a.index], m.profiles[b.index]
	return cmp.Or(
		compareBool(pa.Host, pb.Host),
		cmp.Compare(pb.Depth, pa.Depth),
		cmp.Compare(b.oidLength, a.oidLength),
		compareAt(a.keyword, b.keyword),
		strings.Compare(pa.Name, pb.Name),
	)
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

// compareAt orders keyword positions ascending, with unmatched keywords last.
func compareAt(a, b []int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(a[0], b[0])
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

// OriginalKeyword recovers the catalog spelling for a substring matched by Keywords.
func OriginalKeyword(words []string, match string) string {
	if match != "" {
		for _, word := range words {
			if strings.EqualFold(strings.TrimSpace(word), match) {
				return word
			}
		}
	}
	return ""
}
