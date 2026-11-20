// Package snmpprofile is what the Edge and the platform share of SNMP vendor profiles: the file
// format, the built-in generic profile, and the matcher that picks a device's profile. Both ends
// pick with this code, so a device lands on the same profile whichever end looks at it.
//
// It is compiled into the Edge: only the generic profile lives here. The vendor profiles, site
// files and their validation are the platform's (topology/snmpprofiles); changing them does not
// change the Edge.
package snmpprofile

// Generic is the root profile: standard MIBs only (plus CISCO-CDP-MIB, which many vendors
// implement), used when no other profile matches. Every other profile inherits from it.
const Generic = "generic"

// Kinds a profile can give a device; empty inherits, and generic's empty means "network".
const (
	KindNetwork = "network"
	KindHost    = "host"
)

// Profile is one profile file, built in or a site file.
type Profile struct {
	Name string `yaml:"name"`
	// Extends names the profile this one inherits from; empty means generic (generic itself has none).
	Extends string `yaml:"extends,omitempty"`
	Match   Match  `yaml:"match,omitempty"`
	Device  Device `yaml:"device,omitempty"`
	// Tables overrides the inherited tables column by column; a table with Disabled true is not read.
	Tables  map[string]Table `yaml:"tables,omitempty"`
	Samples []Sample         `yaml:"samples,omitempty"`
}

// Match says which devices the profile is for. A profile without either list matches nothing and
// is only a parent of others. Match is not inherited.
type Match struct {
	SysObjectID []string `yaml:"sys_object_id,omitempty"` // OID prefixes, compared arc by arc
	SysDescr    []string `yaml:"sys_descr,omitempty"`     // keywords, case-insensitive, on word boundaries
}

// Device is how the platform classifies a device of this profile.
type Device struct {
	Kind string `yaml:"kind,omitempty"`
	// Subtypes are keyword rules on sysDescr, merged with the inherited ones by subtype (keywords
	// add up, the parent's order stays). The first rule that hits gives the subtype; when none does,
	// DefaultSubtype applies.
	Subtypes []Subtype `yaml:"subtypes,omitempty"`
	// DefaultSubtype is the subtype when no rule hits (a vendor that makes firewalls only); empty
	// leaves it to the bridge tables and sysServices. Inherited, replaced by a non-empty value.
	DefaultSubtype string `yaml:"default_subtype,omitempty"`
}

// Subtype is one keyword rule: it gives Subtype, or with Fallback (instead of a subtype) it leaves
// the device to the bridge tables and sysServices, skipping DefaultSubtype — for a vendor that is
// mostly one kind of device but also makes switches.
type Subtype struct {
	Subtype  string   `yaml:"subtype,omitempty"`
	Fallback bool     `yaml:"fallback,omitempty"`
	SysDescr []string `yaml:"sys_descr"`
}

// Table is one table of edgeproto.SNMPTableSchema: column name -> OID, enum name -> value -> name.
type Table struct {
	Disabled bool                      `yaml:"disabled,omitempty"`
	Columns  map[string]string         `yaml:"columns,omitempty"`
	Enums    map[string]map[int]string `yaml:"enums,omitempty"`
}

// Sample is a device the profile file says it is for: Want is the profile it must land on, and
// Subtype, when set, the subtype its rules must give.
type Sample struct {
	SysObjectID string `yaml:"sys_object_id,omitempty"`
	SysDescr    string `yaml:"sys_descr,omitempty"`
	Want        string `yaml:"want"`
	Subtype     string `yaml:"subtype,omitempty"`
}
