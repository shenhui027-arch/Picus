package edgeproto

// # SNMP vendor profiles (Edge 1.0.5)
//
//	snmp.walk_profile  SNMPWalkProfileParams -> SNMPDevice   the tables of one device, read as its profile says
//
// A profile says which objects to read for each table and how to name enumerated values. The
// platform sends every profile it has, inheritance resolved and site files applied, in every
// snmp.walk_profile request; the Edge reads the system group, picks the profile with
// snmpprofile.Matcher (the platform classifies with the same code) and walks the tables of that
// profile only. SNMPDevice.Profile names the one it used.
//
// Edges before 1.0.5 do not declare FeatureSNMPProfile and answer snmp.walk only, which reads the
// tables of the built-in generic profile (CDP included) and leaves Profile empty, as it always did.
// The platform then picks the profile itself from sysObjectID and sysDescr.
const MethodSNMPWalkProfile = "snmp.walk_profile"

// Caps on what a profile list may hold. The Edge refuses a request over any of them.
const (
	MaxSNMPProfiles         = 256
	MaxSNMPProfileMatches   = 64  // entries of each match list of one profile
	MaxSNMPProfileString    = 128 // bytes of a name, a keyword, an OID or an enum value
	MaxSNMPProfileEnumItems = 64  // values of one enum
)

// Tables a profile can read, as named in SNMPDevice.Missing and Truncated.
const (
	SNMPTableInterfaces = "interfaces"
	SNMPTableAddresses  = "addresses"
	SNMPTableLLDP       = "lldp"
	SNMPTableCDP        = "cdp"
	SNMPTableBridge     = "bridge"
	SNMPTableFDB        = "fdb"
	SNMPTableARP        = "arp"
)

// SNMPTableSchema is, per table, the columns a profile must give (each an OID without the row
// index; a scalar without its ".0") and the enums it may give. The Edge reads a table in the order
// of SNMPTables. A table a profile leaves out is not read.
var SNMPTableSchema = map[string]SNMPTableColumns{
	SNMPTableInterfaces: {
		Columns: []string{"descr", "type", "speed", "phys_address", "oper_status", "name", "high_speed", "alias"},
		Enums:   []string{"oper_status"}, // "up" is the value that counts
	},
	SNMPTableAddresses: {Columns: []string{"if_index"}},
	SNMPTableLLDP: {
		Columns: []string{
			"loc_chassis_id_subtype", "loc_chassis_id", // scalars
			"loc_port_id_subtype", "loc_port_id", "loc_port_desc",
			"rem_chassis_id_subtype", "rem_chassis_id", "rem_port_id_subtype", "rem_port_id", "rem_port_desc", "rem_sys_name", "rem_sys_desc",
			"rem_man_addr_if_subtype",
		},
		// Names of the id subtypes; "mac" and "ip" ids are decoded, "ifname" ones matched to interfaces.
		Enums: []string{"chassis_id_subtype", "port_id_subtype"},
	},
	SNMPTableCDP: {
		Columns: []string{"device_id", "device_port", "platform", "address_type", "address"},
		Enums:   []string{"address_type"}, // "ipv4" and "ipv6" are decoded
	},
	SNMPTableBridge: {Columns: []string{"port_if_index"}},
	SNMPTableFDB: {
		// The VLAN-aware table first, the VLAN-unaware one when it is empty.
		Columns: []string{"dot1q_port", "dot1q_status", "dot1d_port", "dot1d_status"},
		Enums:   []string{"status"}, // "learned" entries are kept
	},
	SNMPTableARP: {Columns: []string{"phys_address"}},
}

// SNMPTables is the order the tables are read in.
var SNMPTables = []string{SNMPTableInterfaces, SNMPTableAddresses, SNMPTableLLDP, SNMPTableCDP, SNMPTableBridge, SNMPTableFDB, SNMPTableARP}

type SNMPTableColumns struct {
	Columns []string
	Enums   []string
}

// SNMPWalkProfileParams is SNMPWalkParams with the profiles to choose from.
type SNMPWalkProfileParams struct {
	Address       string         `json:"address"`
	Credential    SNMPCredential `json:"credential"`
	TimeoutMillis int            `json:"timeout_millis"`
	Profiles      []SNMPProfile  `json:"profiles"`
}

// SNMPProfile is a vendor profile as sent: inheritance resolved, so Tables is complete. Depth is
// how many profiles it inherits from (generic 0, a direct child of generic 1, ...). Host marks a
// profile of a host operating system, which loses to any network profile that matches as well.
type SNMPProfile struct {
	Name   string                      `json:"name"`
	Depth  int                         `json:"depth,omitempty"`
	Host   bool                        `json:"host,omitempty"`
	Match  SNMPProfileMatch            `json:"match"`
	Tables map[string]SNMPProfileTable `json:"tables"`
}

// SNMPProfileMatch: SysObjectID holds OID prefixes, compared arc by arc; SysDescr holds keywords,
// matched case-insensitively on word boundaries.
type SNMPProfileMatch struct {
	SysObjectID []string `json:"sys_object_id,omitempty"`
	SysDescr    []string `json:"sys_descr,omitempty"`
}

// SNMPProfileTable maps column names (SNMPTableSchema) to OIDs and enum names to value -> name.
type SNMPProfileTable struct {
	Columns map[string]string         `json:"columns"`
	Enums   map[string]map[int]string `json:"enums,omitempty"`
}
