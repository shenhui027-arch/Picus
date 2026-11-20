// Package snmpprofiles is the platform's catalog of SNMP vendor profiles: the built-in files of
// this directory, the generic profile the Edge shares (edgeproto/snmpprofile), and the site files
// under catalog.d/snmp-profiles/. It validates and expands them into the list snmp.walk_profile
// sends, and classifies devices by the profile they land on.
//
// Site files have the format of the built-in ones. A site entry with a new name is a new profile;
// one with the name of an existing profile is merged into it: extends, device.kind and
// device.default_subtype replace,
// match lists and samples add up, subtypes merge by subtype with their keywords adding up, tables
// merge column by column and enum value by enum value, and disabled: true turns a table off.
// Inheritance (extends) merges the same way, except that match and samples are not inherited.
// Every sample, built in or site, must land on its profile, so a site file cannot silently take a
// device away from a built-in profile.
package snmpprofiles

import (
	"embed"
	"regexp"
	"sync/atomic"

	"picus/internal/catalog"
	"picus/internal/edgeproto"
	"picus/internal/edgeproto/snmpprofile"
)

// Dir is the sub-directory of catalog.d with the site files.
const Dir = "snmp-profiles"

//go:embed *.yaml
var builtinFS embed.FS

// Subtypes a keyword rule may give, the ones the console knows.
var Subtypes = []string{"firewall", "ap", "switch", "l3-switch", "router"}

// Catalog is a built, valid set of profiles. It is immutable.
type Catalog struct {
	profiles []snmpprofile.Profile // resolved (tables complete, subtypes merged), generic first, then by name
	wire     []edgeproto.SNMPProfile
	matcher  *snmpprofile.Matcher
	byName   map[string]int
	subtypes [][]subtypeRule // per profile, in order
}

type subtypeRule struct {
	subtype string
	re      *regexp.Regexp
	words   []string
}

// Match is what the catalog says of one device.
type Match struct {
	Profile string
	Host    bool // the profile is a host operating system's
	// Subtype is from the first subtype rule of the profile that hits sysDescr, else the profile's
	// default subtype; "" when neither gives one or the rule that hits is a fallback rule.
	Subtype string
}

// Wire is every profile as snmp.walk_profile sends it. The slice is shared: do not modify it.
func (c *Catalog) Wire() []edgeproto.SNMPProfile { return c.wire }

// Profiles returns detached copies of the resolved profiles in catalog order.
func (c *Catalog) Profiles() []snmpprofile.Profile {
	out := make([]snmpprofile.Profile, 0, len(c.profiles))
	for _, p := range c.profiles {
		out = append(out, mergeProfile(snmpprofile.Profile{}, p))
	}
	return out
}

// Match picks the profile of a device from its system group (generic when nothing matches) and
// applies that profile's subtype rules to sysDescr.
func (c *Catalog) Match(sysObjectID, sysDescr string) Match {
	i := c.matcher.Select(sysObjectID, sysDescr)
	if i < 0 {
		i = c.byName[snmpprofile.Generic]
	}
	m, _ := c.match(i, sysDescr)
	return m
}

// Named is Match for a device the Edge already matched to profile name; ok is false when the
// catalog has no such profile (it changed since the request went out).
func (c *Catalog) Named(name, sysDescr string) (m Match, ok bool) {
	i, ok := c.byName[name]
	if !ok {
		return Match{}, false
	}
	m, _ = c.match(i, sysDescr)
	return m, true
}

func (c *Catalog) match(i int, sysDescr string) (Match, *subtypeRule) {
	m := Match{Profile: c.profiles[i].Name, Host: c.wire[i].Host}
	for j := range c.subtypes[i] {
		rule := &c.subtypes[i][j]
		if rule.re.MatchString(sysDescr) {
			m.Subtype = rule.subtype
			return m, rule
		}
	}
	m.Subtype = c.profiles[i].Device.DefaultSubtype
	return m, nil
}

// Builtin is the built-in profile files: generic first, then this directory's in file-name order.
func Builtin() ([]catalog.File[snmpprofile.Profile], error) {
	files, err := catalog.Load[snmpprofile.Profile](builtinFS, "*.yaml")
	if err != nil {
		return nil, err
	}
	generic := catalog.File[snmpprofile.Profile]{Name: snmpprofile.GenericName, Value: snmpprofile.GenericProfile()}
	return append([]catalog.File[snmpprofile.Profile]{generic}, files...), nil
}

// Build validates the built-in files and the site entries, merges the site entries in order,
// resolves inheritance and checks every sample. Problems come back together, each with its file
// and field path (catalog.FieldError).
func Build(builtin []catalog.File[snmpprofile.Profile], site []catalog.Item[snmpprofile.Profile]) (*Catalog, error) {
	return build(builtin, site)
}

var current atomic.Pointer[Catalog]

// Current is the active catalog: the built-in one until catalog.Activate makes the site files count.
func Current() *Catalog { return current.Load() }

func init() {
	files, err := Builtin()
	if err != nil {
		panic("snmpprofiles: " + err.Error())
	}
	c, err := Build(files, nil)
	if err != nil {
		panic("snmpprofiles: " + err.Error())
	}
	current.Store(c)
	key := catalog.KeyField("name")
	catalog.Register(catalog.Domain{
		Name: "SNMP 厂商档案", Dir: Dir, Key: key, Apply: catalog.NextWalk, Try: trySite,
		Fields: []catalog.FieldRule{
			{Path: "name", Merge: "fixed", Note: "已有档案的键不能修改。"},
			{Path: "extends", Merge: "replace", Note: "可填写另一份父档案，通用档案没有父档案。"},
			{Path: "match", Merge: "append", Note: "识别条件只追加，通用档案不配置识别条件。"},
			{Path: "samples", Merge: "append", Note: "识别样例只追加。"},
			{Path: "device.kind", Merge: "replace", Note: "填写非空值可覆盖设备种类。"},
			{Path: "device.default_subtype", Merge: "replace", Note: "填写非空值可覆盖设备的默认子类。"},
			{Path: "device.subtypes", Merge: "patch", Note: "按子类合并，已有子类的关键词只追加。"},
			{Path: "device.subtypes[*].sys_descr", Merge: "append", Note: "已有子类的关键词只追加。"},
			{Path: "tables", Merge: "patch", Note: "按表名、列名及枚举值合并，可停用已有表，不能重新启用下层已停用的表。"},
		},
		Build: func(root string) (func(), error) {
			c, err := buildSite(root)
			if err != nil {
				return nil, err
			}
			return func() { current.Store(c) }, nil
		},
		Builtin: func() ([]catalog.Doc, error) {
			files, err := catalog.BuiltinDocs(builtinFS, "*.yaml", key)
			if err != nil {
				return nil, err
			}
			generic, err := catalog.ValueDocs([]snmpprofile.Profile{snmpprofile.GenericProfile()}, profileKey)
			if err != nil {
				return nil, err
			}
			generic[0].File = snmpprofile.GenericName
			return append(generic, files...), nil
		},
		Effective: func(root string) ([]catalog.Doc, error) {
			c, err := buildSite(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(c.profiles, profileKey)
		},
	})
}

func profileKey(p snmpprofile.Profile) string { return p.Name }

func buildSite(root string) (*Catalog, error) {
	files, err := Builtin()
	if err != nil {
		return nil, err
	}
	var site []catalog.Item[snmpprofile.Profile]
	if root != "" {
		if site, err = catalog.LoadSite[snmpprofile.Profile](root, Dir); err != nil {
			return nil, err
		}
	}
	return Build(files, site)
}
