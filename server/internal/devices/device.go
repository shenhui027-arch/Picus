package devices

import (
	"net/netip"
	"time"

	"picus/internal/edgeproto"
)

// WarnPercent is the usage at which CPU, memory or disk marks a device as needing attention.
const WarnPercent = 90

// Device is a machine as the console shows it.
type Device struct {
	ID          int64               `json:"id"`
	Name        string              `json:"name"`
	Status      string              `json:"status"` // "online" or "offline"
	Health      string              `json:"health"` // "ok", "warn" or "offline"
	Warnings    []string            `json:"warnings"`
	PrimaryIP   string              `json:"primary_ip"`
	EdgeVersion string              `json:"edge_version"`
	EnrolledAt  time.Time           `json:"enrolled_at"`
	LastSeenAt  *time.Time          `json:"last_seen_at"` // nil until the first tunnel frame
	Facts       edgeproto.HostFacts `json:"facts"`
	// Metrics is the last snapshot; it is kept for an offline device, so check Status before trusting it as current.
	Metrics *edgeproto.Metrics `json:"metrics"`
}

func present(r row, now time.Time) Device {
	d := Device{
		ID: r.ID, Name: r.Name, EdgeVersion: r.EdgeVersion, EnrolledAt: r.EnrolledAt, LastSeenAt: r.LastSeenAt,
		Facts: r.Facts, Metrics: r.Metrics, PrimaryIP: primaryIP(r.Facts.Interfaces), Warnings: []string{},
		Status: "offline", Health: "offline",
	}
	if r.LastSeenAt != nil && now.Sub(*r.LastSeenAt) < edgeproto.OfflineAfter {
		d.Status, d.Health = "online", "ok"
		if m := r.Metrics; m != nil {
			for _, check := range []struct {
				label string
				value float64
			}{{"CPU", m.CPUPercent}, {"内存", m.MemoryPercent}, {"磁盘", m.DiskPercent}} {
				if check.value >= WarnPercent {
					d.Warnings = append(d.Warnings, check.label)
				}
			}
		}
		if len(d.Warnings) > 0 {
			d.Health = "warn"
		}
	}
	return d
}

// primaryIP is the first global unicast IPv4 address, else the first global IPv6 one.
func primaryIP(interfaces []edgeproto.Interface) string {
	var v6 string
	for _, iface := range interfaces {
		for _, cidr := range iface.Addrs {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil || !prefix.Addr().IsGlobalUnicast() {
				continue
			}
			if prefix.Addr().Is4() {
				return prefix.Addr().String()
			}
			if v6 == "" {
				v6 = prefix.Addr().String()
			}
		}
	}
	return v6
}
