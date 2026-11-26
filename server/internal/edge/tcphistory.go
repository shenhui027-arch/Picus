package edge

import (
	"context"
	"slices"
	"sync"
	"time"

	"picus/internal/edgeproto"
)

const tcpRTTSampleEvery = 10 * time.Second

type tcpRTTHistory struct {
	mu      sync.Mutex
	scan    *procScan
	at      time.Time
	samples map[string][]uint32
	minutes []edgeproto.TCPRTTMinute // newest first, immutable once published
}

func (h *tcpRTTHistory) watch(ctx context.Context) {
	tick := time.NewTicker(tcpRTTSampleEvery)
	defer tick.Stop()
	for {
		at := time.Now().UTC()
		h.mu.Lock()
		scan := h.scan
		h.mu.Unlock()
		if scan != nil {
			sampleCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			values := sampleTCPRTT(sampleCtx, hostProc, scan)
			cancel()
			h.add(at, values)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (h *tcpRTTHistory) add(at time.Time, values map[string][]uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.roll(at)
	if len(values) == 0 || at.Before(h.at) {
		return
	}
	if h.samples == nil {
		h.samples = values
	} else {
		for key, samples := range values {
			h.samples[key] = append(h.samples[key], samples...)
		}
	}
	h.at = at
}

// roll closes only completed minutes, so a retry sends the same values.
func (h *tcpRTTHistory) roll(now time.Time) {
	bucket := now.Truncate(time.Minute)
	if len(h.samples) > 0 && h.at.Before(bucket) {
		minute := edgeproto.TCPRTTMinute{ObservedAt: h.at, RTTUS: medianTCPRTT(h.samples)}
		h.minutes = append([]edgeproto.TCPRTTMinute{minute}, h.minutes...)
		h.samples = nil
	}
	cutoff := bucket.Add(-edgeproto.MaxTCPRTTMinutes * time.Minute)
	for i, minute := range h.minutes {
		if minute.ObservedAt.Before(cutoff) {
			h.minutes = h.minutes[:i]
			break
		}
	}
}

func (h *tcpRTTHistory) observations(now time.Time, scan *procScan) []edgeproto.TCPRTTMinute {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Only the namespace membership is used by the sampler. The collector still updates other
	// fields of its scan while it reads socket tables.
	h.scan = &procScan{hostNamespace: scan.hostNamespace, hostMembers: scan.hostMembers, namespaces: scan.namespaces}
	cutoff := now.Truncate(time.Minute).Add(-edgeproto.MaxTCPRTTMinutes * time.Minute)
	for i, minute := range h.minutes {
		if minute.ObservedAt.Before(cutoff) {
			return slices.Clone(h.minutes[:i])
		}
	}
	return slices.Clone(h.minutes)
}
