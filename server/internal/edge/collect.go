package edge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	psnet "github.com/shirou/gopsutil/v4/net"

	"picus/internal/edgeproto"
)

// CollectFacts gathers what the machine is. Only a missing hostname is an error; any other
// item that cannot be read is logged and left empty.
func CollectFacts(ctx context.Context) (edgeproto.HostFacts, error) {
	var f edgeproto.HostFacts
	info, err := host.InfoWithContext(ctx)
	if err != nil && info == nil {
		return f, fmt.Errorf("读取主机信息失败：%w", err)
	}
	if err != nil {
		slog.Warn("host info incomplete", "error", err)
	}
	f.Hostname = info.Hostname
	f.EdgeRuntime = edgeproto.EdgeRuntimeHost
	// The service environment also identifies Pods using older DaemonSet manifests.
	if os.Getenv("PICUS_EDGE_RUNTIME") == edgeproto.EdgeRuntimeK8s || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		f.EdgeRuntime = edgeproto.EdgeRuntimeK8s
	}
	f.MachineID = readMachineID(f.EdgeRuntime)
	f.BootID = edgeproto.NormalizeBootID(readBootID())
	f.OS = info.OS
	f.Platform = info.Platform
	f.PlatformVersion = info.PlatformVersion
	f.KernelVersion = info.KernelVersion
	f.Arch = info.KernelArch
	if f.Arch == "" {
		f.Arch = runtime.GOARCH
	}
	if info.BootTime > 0 {
		f.BootTime = time.Unix(int64(info.BootTime), 0).UTC()
	}
	if f.Hostname == "" {
		return f, errors.New("取不到主机名")
	}

	if infos, err := cpu.InfoWithContext(ctx); err != nil {
		slog.Warn("cpu info failed", "error", err)
	} else if len(infos) > 0 {
		f.CPUModel = infos[0].ModelName
	}
	if n, err := cpu.CountsWithContext(ctx, true); err != nil || n <= 0 {
		slog.Warn("cpu count failed", "error", err)
		f.CPUCores = runtime.NumCPU()
	} else {
		f.CPUCores = n
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err != nil {
		slog.Warn("memory info failed", "error", err)
	} else {
		f.MemoryBytes = vm.Total
	}

	f.Disks = []edgeproto.Disk{}
	for _, p := range partitions(ctx) {
		usage, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil || usage.Total == 0 {
			continue
		}
		fstype := p.Fstype
		if fstype == "" {
			fstype = usage.Fstype
		}
		f.Disks = append(f.Disks, edgeproto.Disk{Mountpoint: p.Mountpoint, Device: p.Device, FSType: fstype, TotalBytes: usage.Total})
	}

	f.Interfaces = []edgeproto.Interface{}
	ifaces, err := psnet.InterfacesWithContext(ctx)
	if err != nil {
		slog.Warn("network interfaces failed", "error", err)
	}
	for _, i := range ifaces {
		if hasFlag(i.Flags, net.FlagLoopback.String()) {
			continue
		}
		addrs := make([]string, 0, len(i.Addrs))
		for _, a := range i.Addrs {
			addrs = append(addrs, a.Addr)
		}
		f.Interfaces = append(f.Interfaces, edgeproto.Interface{
			Name: i.Name, MAC: i.HardwareAddr, Addrs: addrs, Up: hasFlag(i.Flags, net.FlagUp.String()),
		})
	}
	return f, nil
}

func hasFlag(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}
	return false
}

// partitions lists physical filesystems, one per device, or just the root when there is none.
func partitions(ctx context.Context) []disk.PartitionStat {
	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil {
		slog.Warn("disk partitions failed", "error", err)
	}
	return onePerDevice(parts)
}

// onePerDevice keeps one mount per device, the one with the shortest path. A device mounted in
// several places has one capacity, and the systemd sandbox the Edge runs in bind-mounts parts
// of the root device (/home, /tmp, the state directory) that would otherwise show up as disks.
func onePerDevice(parts []disk.PartitionStat) []disk.PartitionStat {
	index := map[string]int{}
	var out []disk.PartitionStat
	for _, p := range parts {
		key := p.Device
		if key == "" {
			key = p.Mountpoint
		}
		if i, seen := index[key]; seen {
			if len(p.Mountpoint) < len(out[i].Mountpoint) {
				out[i] = p
			}
			continue
		}
		index[key] = len(out)
		out = append(out, p)
	}
	if len(out) == 0 {
		// A container or a minimal system lists no physical partition; its root filesystem still fills up.
		out = append(out, disk.PartitionStat{Mountpoint: "/"})
	}
	return out
}

// CollectMetrics samples usage figures. CPU is measured since the previous call, so call it once
// at startup to set the baseline. A failed item is logged and left nil: missing data stays missing, never 0.
func CollectMetrics(ctx context.Context) edgeproto.Metrics {
	m := edgeproto.Metrics{At: time.Now().UTC()}
	if p, err := cpu.PercentWithContext(ctx, 0, false); err != nil || len(p) == 0 {
		slog.Warn("cpu usage failed", "error", err)
	} else {
		m.CPUPercent = pct(p[0])
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err != nil {
		slog.Warn("memory usage failed", "error", err)
	} else {
		m.MemoryPercent = pct(vm.UsedPercent)
	}
	for _, p := range partitions(ctx) {
		usage, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil || usage.Total == 0 {
			continue
		}
		v := pct(usage.UsedPercent)
		if v == nil {
			continue
		}
		if m.DiskPercent == nil || *v > *m.DiskPercent {
			m.DiskPercent, m.DiskMountpoint = v, p.Mountpoint
		}
	}
	return m
}

// pct clamps to 0-100 and rounds to one decimal; NaN is no reading, so nil.
func pct(v float64) *float64 {
	if math.IsNaN(v) {
		return nil
	}
	v = math.Round(math.Min(math.Max(v, 0), 100)*10) / 10
	return &v
}
