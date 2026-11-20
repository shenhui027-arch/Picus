package topology

import (
	"cmp"
	"maps"
	"net/http"
	"slices"

	"picus/internal/auth"
	"picus/internal/edgeproto/snmpprofile"
	"picus/internal/httpapi"
	"picus/internal/topology/snmpprofiles"
)

type snmpCatalogSubtype struct {
	Subtype  string   `json:"subtype"`
	Fallback bool     `json:"fallback"`
	SysDescr []string `json:"sys_descr"`
}

type snmpCatalogMatch struct {
	SysObjectID []string `json:"sys_object_id"`
	SysDescr    []string `json:"sys_descr"`
}

type snmpCatalogProfile struct {
	Name           string               `json:"name"`
	Extends        string               `json:"extends"`
	Host           bool                 `json:"host"`
	Kind           string               `json:"kind"`
	DefaultSubtype string               `json:"default_subtype"`
	Subtypes       []snmpCatalogSubtype `json:"subtypes"`
	Match          snmpCatalogMatch     `json:"match"`
	Tables         []string             `json:"tables"`
	DisabledTables []string             `json:"disabled_tables"`
}

// vendorProfilesHandler lists the SNMP vendor profiles in use, inheritance resolved, for the
// console's profile list (the SNMP polling settings are /topology/snmp-profiles).
func (m *Module) vendorProfilesHandler(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	profiles := snmpprofiles.Current().Profiles()
	items := make([]snmpCatalogProfile, 0, len(profiles))
	for _, p := range profiles {
		item := snmpCatalogProfile{
			Name: p.Name, Extends: p.Extends, Host: p.Device.Kind == snmpprofile.KindHost,
			Kind: cmp.Or(p.Device.Kind, snmpprofile.KindNetwork), DefaultSubtype: p.Device.DefaultSubtype,
			Subtypes: make([]snmpCatalogSubtype, 0, len(p.Device.Subtypes)),
			Match: snmpCatalogMatch{
				SysObjectID: append([]string{}, p.Match.SysObjectID...),
				SysDescr:    append([]string{}, p.Match.SysDescr...),
			},
			Tables: []string{}, DisabledTables: []string{},
		}
		if p.Name != snmpprofile.Generic && item.Extends == "" {
			item.Extends = snmpprofile.Generic
		}
		for _, subtype := range p.Device.Subtypes {
			item.Subtypes = append(item.Subtypes, snmpCatalogSubtype{
				Subtype: subtype.Subtype, Fallback: subtype.Fallback, SysDescr: subtype.SysDescr,
			})
		}
		for _, table := range slices.Sorted(maps.Keys(p.Tables)) {
			if p.Tables[table].Disabled {
				item.DisabledTables = append(item.DisabledTables, table)
			} else {
				item.Tables = append(item.Tables, table)
			}
		}
		items = append(items, item)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}
