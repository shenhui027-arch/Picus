package snmpprofile

import (
	"bytes"
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"picus/internal/edgeproto"
)

// GenericName is the file the generic profile is built from.
const GenericName = "generic.yaml"

//go:embed generic.yaml
var genericYAML []byte

// GenericProfile is the built-in generic profile, decoded strictly (unknown fields are errors). It
// panics when the embedded file does not decode: that is a build error, caught by the tests. The
// Edge does not import the catalog package, so a catalog change does not change the Edge.
var GenericProfile = sync.OnceValue(func() Profile {
	var p Profile
	dec := yaml.NewDecoder(bytes.NewReader(genericYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		panic(fmt.Sprintf("snmpprofile: %s: %v", GenericName, err))
	}
	return p
})

// GenericWire is the built-in generic profile in wire form, used when no supplied profile
// matches and the platform did not supply its own generic profile.
var GenericWire = sync.OnceValue(func() edgeproto.SNMPProfile { return Wire(GenericProfile(), 0) })

// Wire is a resolved profile (tables complete) as sent. Disabled tables are left out.
func Wire(p Profile, depth int) edgeproto.SNMPProfile {
	w := edgeproto.SNMPProfile{
		Name: p.Name, Depth: depth, Host: p.Device.Kind == KindHost,
		Match:  edgeproto.SNMPProfileMatch{SysObjectID: slices.Clone(p.Match.SysObjectID), SysDescr: slices.Clone(p.Match.SysDescr)},
		Tables: map[string]edgeproto.SNMPProfileTable{},
	}
	for name, t := range p.Tables {
		if t.Disabled {
			continue
		}
		wt := edgeproto.SNMPProfileTable{Columns: map[string]string{}}
		for c, oid := range t.Columns {
			wt.Columns[c] = oid
		}
		if len(t.Enums) > 0 {
			wt.Enums = map[string]map[int]string{}
			for e, values := range t.Enums {
				wt.Enums[e] = map[int]string{}
				for k, v := range values {
					wt.Enums[e][k] = v
				}
			}
		}
		w.Tables[name] = wt
	}
	return w
}

var oidRE = regexp.MustCompile(`^\.?[0-9]+(\.[0-9]+)+$`)

// ValidOID says whether s is a dotted numeric OID of at least two arcs, with or without a leading dot.
func ValidOID(s string) bool { return len(s) <= edgeproto.MaxSNMPProfileString && oidRE.MatchString(s) }

// CheckWire checks profiles as received: the caps, every name and keyword, every OID, and that
// every table it reads is a known one with all of its columns and only known enums.
func CheckWire(profiles []edgeproto.SNMPProfile) error {
	if len(profiles) > edgeproto.MaxSNMPProfiles {
		return fmt.Errorf("档案超过 %d 份", edgeproto.MaxSNMPProfiles)
	}
	text := func(s string) bool { return s != "" && len(s) <= edgeproto.MaxSNMPProfileString }
	for i, p := range profiles {
		at := fmt.Sprintf("profiles[%d]", i)
		if !text(p.Name) {
			return fmt.Errorf("%s.name 无效", at)
		}
		if len(p.Match.SysObjectID) > edgeproto.MaxSNMPProfileMatches || len(p.Match.SysDescr) > edgeproto.MaxSNMPProfileMatches {
			return fmt.Errorf("%s.match 超过 %d 项", at, edgeproto.MaxSNMPProfileMatches)
		}
		for j, o := range p.Match.SysObjectID {
			if !ValidOID(o) {
				return fmt.Errorf("%s.match.sys_object_id[%d] 不是 OID", at, j)
			}
		}
		for j, w := range p.Match.SysDescr {
			if !text(strings.TrimSpace(w)) {
				return fmt.Errorf("%s.match.sys_descr[%d] 无效", at, j)
			}
		}
		for name, t := range p.Tables {
			schema, ok := edgeproto.SNMPTableSchema[name]
			if !ok {
				return fmt.Errorf("%s.tables.%s 不是已知的表", at, name)
			}
			if len(t.Columns) != len(schema.Columns) {
				return fmt.Errorf("%s.tables.%s.columns 应有 %d 列", at, name, len(schema.Columns))
			}
			for _, c := range schema.Columns {
				if !ValidOID(t.Columns[c]) {
					return fmt.Errorf("%s.tables.%s.columns.%s 缺失或不是 OID", at, name, c)
				}
			}
			for e, values := range t.Enums {
				if !slices.Contains(schema.Enums, e) {
					return fmt.Errorf("%s.tables.%s.enums.%s 不是已知的枚举", at, name, e)
				}
				if len(values) > edgeproto.MaxSNMPProfileEnumItems {
					return fmt.Errorf("%s.tables.%s.enums.%s 超过 %d 项", at, name, e, edgeproto.MaxSNMPProfileEnumItems)
				}
				for k, v := range values {
					if !text(v) {
						return fmt.Errorf("%s.tables.%s.enums.%s.%d 无效", at, name, e, k)
					}
				}
			}
		}
	}
	return nil
}
