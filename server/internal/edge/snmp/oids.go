package snmp

const (
	// SNMPv2-MIB system group (RFC 3418); scalars, read with one GET.
	oidSysDescr    = ".1.3.6.1.2.1.1.1.0" // sysDescr
	oidSysObjectID = ".1.3.6.1.2.1.1.2.0" // sysObjectID
	oidSysName     = ".1.3.6.1.2.1.1.5.0" // sysName
	oidSysServices = ".1.3.6.1.2.1.1.7.0" // sysServices
)
