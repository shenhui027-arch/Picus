package snmp

// Object identifiers read from devices. Table columns are listed without the row index: a
// column is walked and the rest of each OID is the row's index. Names are the MIB object names,
// numbers follow RFC 1213 / 2863 / 4188 / 4363, the IEEE 802.1AB LLDP-MIB and CISCO-CDP-MIB.
const (
	// SNMPv2-MIB system group (RFC 3418); scalars, read with one GET.
	oidSysDescr    = ".1.3.6.1.2.1.1.1.0" // sysDescr
	oidSysObjectID = ".1.3.6.1.2.1.1.2.0" // sysObjectID
	oidSysName     = ".1.3.6.1.2.1.1.5.0" // sysName
	oidSysServices = ".1.3.6.1.2.1.1.7.0" // sysServices

	// IF-MIB ifTable (RFC 2863), index = ifIndex.
	oidIfDescr       = ".1.3.6.1.2.1.2.2.1.2" // ifDescr
	oidIfType        = ".1.3.6.1.2.1.2.2.1.3" // ifType
	oidIfSpeed       = ".1.3.6.1.2.1.2.2.1.5" // ifSpeed, bits per second, 4294967295 = "faster than this can say"
	oidIfPhysAddress = ".1.3.6.1.2.1.2.2.1.6" // ifPhysAddress
	oidIfOperStatus  = ".1.3.6.1.2.1.2.2.1.8" // ifOperStatus, 1 = up

	// IF-MIB ifXTable, index = ifIndex.
	oidIfName      = ".1.3.6.1.2.1.31.1.1.1.1"  // ifName
	oidIfHighSpeed = ".1.3.6.1.2.1.31.1.1.1.15" // ifHighSpeed, megabits per second
	oidIfAlias     = ".1.3.6.1.2.1.31.1.1.1.18" // ifAlias

	// IP-MIB ipAddrTable (RFC 1213), index = the IPv4 address.
	oidIpAdEntIfIndex = ".1.3.6.1.2.1.4.20.1.2" // ipAdEntIfIndex

	// IP-MIB ipNetToMediaTable (RFC 1213), index = ifIndex . IPv4 address.
	oidIpNetToMediaPhysAddress = ".1.3.6.1.2.1.4.22.1.2" // ipNetToMediaPhysAddress

	// LLDP-MIB (IEEE 802.1AB), local system group; scalars.
	oidLldpLocChassisIDSubtype = ".1.0.8802.1.1.2.1.3.1.0" // lldpLocChassisIdSubtype
	oidLldpLocChassisID        = ".1.0.8802.1.1.2.1.3.2.0" // lldpLocChassisId

	// LLDP-MIB lldpLocPortTable, index = lldpLocPortNum.
	oidLldpLocPortIDSubtype = ".1.0.8802.1.1.2.1.3.7.1.2" // lldpLocPortIdSubtype
	oidLldpLocPortID        = ".1.0.8802.1.1.2.1.3.7.1.3" // lldpLocPortId
	oidLldpLocPortDesc      = ".1.0.8802.1.1.2.1.3.7.1.4" // lldpLocPortDesc

	// LLDP-MIB lldpRemTable, index = lldpRemTimeMark . lldpRemLocalPortNum . lldpRemIndex.
	oidLldpRemChassisIDSubtype = ".1.0.8802.1.1.2.1.4.1.1.4"  // lldpRemChassisIdSubtype
	oidLldpRemChassisID        = ".1.0.8802.1.1.2.1.4.1.1.5"  // lldpRemChassisId
	oidLldpRemPortIDSubtype    = ".1.0.8802.1.1.2.1.4.1.1.6"  // lldpRemPortIdSubtype
	oidLldpRemPortID           = ".1.0.8802.1.1.2.1.4.1.1.7"  // lldpRemPortId
	oidLldpRemPortDesc         = ".1.0.8802.1.1.2.1.4.1.1.8"  // lldpRemPortDesc
	oidLldpRemSysName          = ".1.0.8802.1.1.2.1.4.1.1.9"  // lldpRemSysName
	oidLldpRemSysDesc          = ".1.0.8802.1.1.2.1.4.1.1.10" // lldpRemSysDesc

	// LLDP-MIB lldpRemManAddrTable, index = lldpRemTimeMark . lldpRemLocalPortNum . lldpRemIndex .
	// lldpRemManAddrSubtype . length . address bytes. The address is in the index; the walked column
	// (lldpRemManAddrIfSubtype) only enumerates the rows.
	oidLldpRemManAddrIfSubtype = ".1.0.8802.1.1.2.1.4.2.1.3" // lldpRemManAddrIfSubtype

	// CISCO-CDP-MIB cdpCacheTable, index = cdpCacheIfIndex . cdpCacheDeviceIndex.
	oidCdpCacheAddressType = ".1.3.6.1.4.1.9.9.23.1.2.1.1.3" // cdpCacheAddressType, 1 = ip, 20 = ipv6
	oidCdpCacheAddress     = ".1.3.6.1.4.1.9.9.23.1.2.1.1.4" // cdpCacheAddress
	oidCdpCacheDeviceID    = ".1.3.6.1.4.1.9.9.23.1.2.1.1.6" // cdpCacheDeviceId
	oidCdpCacheDevicePort  = ".1.3.6.1.4.1.9.9.23.1.2.1.1.7" // cdpCacheDevicePort
	oidCdpCachePlatform    = ".1.3.6.1.4.1.9.9.23.1.2.1.1.8" // cdpCachePlatform

	// BRIDGE-MIB (RFC 4188) dot1dBasePortTable, index = dot1dBasePort.
	oidDot1dBasePortIfIndex = ".1.3.6.1.2.1.17.1.4.1.2" // dot1dBasePortIfIndex

	// Q-BRIDGE-MIB (RFC 4363) dot1qTpFdbTable, index = dot1qFdbId . MAC address (6 sub-identifiers).
	oidDot1qTpFdbPort   = ".1.3.6.1.2.1.17.7.1.2.2.1.2" // dot1qTpFdbPort
	oidDot1qTpFdbStatus = ".1.3.6.1.2.1.17.7.1.2.2.1.3" // dot1qTpFdbStatus

	// BRIDGE-MIB dot1dTpFdbTable (RFC 4188), index = MAC address (6 sub-identifiers).
	oidDot1dTpFdbPort   = ".1.3.6.1.2.1.17.4.3.1.2" // dot1dTpFdbPort
	oidDot1dTpFdbStatus = ".1.3.6.1.2.1.17.4.3.1.3" // dot1dTpFdbStatus
)

// fdbLearned is dot1dTpFdbStatus / dot1qTpFdbStatus "learned(3)": the other values are the bridge's
// own addresses, management entries and the like, not hosts on a port.
const fdbLearned = 3
