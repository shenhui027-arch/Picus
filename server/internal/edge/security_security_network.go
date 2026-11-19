package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

const secSecurityTCPSource = "/proc/1/net/tcp{,6}, /proc/net/tcp{,6}"

var secRiskyTCPServices = map[uint16]string{
	3306: "mysql", 5432: "postgresql", 6379: "redis", 27017: "mongodb",
	9200: "elasticsearch", 9300: "elasticsearch", 11211: "memcached",
	2181: "zookeeper", 9092: "kafka", 1521: "oracle", 1433: "sqlserver",
	5984: "couchdb", 8086: "influxdb", 5672: "rabbitmq", 15672: "rabbitmq",
	2379: "etcd", 873: "rsync", 2049: "nfs", 445: "smb", 5900: "vnc", 6000: "x11",
}

type secSecurityTCPPort struct {
	addresses map[netip.Addr]struct{}
	inodes    []string
}

func secListenPortsNew(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secSecurityTCPCheck(ctx, env, nil, true)
}

func secRiskyServiceExposed(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secSecurityTCPCheck(ctx, env, secRiskyTCPServices, true)
}

func secSecurityTCPCheck(ctx context.Context, env *secEnv, selected map[uint16]string, withOwners bool) (out edgeproto.SecurityCheck) {
	out = edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: secSecurityTCPSource}
	usedProcesses := false
	defer func() {
		if detail := secTCPCoverage(env); out.State == edgeproto.SecurityOK && detail != "" {
			out.State, out.Detail = edgeproto.SecurityDegraded, detail
		}
		if usedProcesses {
			secApplyProcCoverage(&out, env)
		}
	}()
	sockets, err := secTCPSockets(env)
	if err != nil {
		out.State, out.Detail = edgeproto.SecurityFailed, secSecurityError(err, "/proc/net/tcp")
		return out
	}
	ports := make(map[uint16]*secSecurityTCPPort)
	for _, socket := range sockets {
		if ctx.Err() != nil {
			return out
		}
		address, port := socket.Local.Addr().Unmap(), socket.Local.Port()
		if !socket.Listen || address.IsLoopback() {
			continue
		}
		if _, ok := selected[port]; selected != nil && !ok {
			continue
		}
		entry := ports[port]
		if entry == nil {
			entry = &secSecurityTCPPort{addresses: make(map[netip.Addr]struct{})}
			ports[port] = entry
		}
		entry.addresses[address] = struct{}{}
		if withOwners && socket.Inode != "" && socket.Inode != "0" {
			entry.inodes = append(entry.inodes, socket.Inode)
		}
	}
	var owners map[string]int
	var byPID map[int]secProc
	if withOwners && len(ports) != 0 && ctx.Err() == nil {
		usedProcesses = true
		procs, err := secProcesses(env)
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, "/proc"), false)
		} else {
			byPID = secCached(env, "security-listener-processes", func() map[int]secProc {
				byPID := make(map[int]secProc, len(procs))
				for _, proc := range procs {
					byPID[proc.PID] = proc
				}
				return byPID
			})
			if ctx.Err() == nil {
				owners = secSocketOwners(env)
			}
		}
	}
	for _, port := range slices.Sorted(maps.Keys(ports)) {
		entry := ports[port]
		addresses := make([]string, 0, len(entry.addresses))
		for _, address := range slices.SortedFunc(maps.Keys(entry.addresses), netip.Addr.Compare) {
			addresses = append(addresses, address.String())
		}
		key := "tcp/" + strconv.Itoa(int(port))
		attrs := map[string]string{"addresses": secSecurityText(strings.Join(addresses, ", "))}
		item := edgeproto.SecurityItem{Key: key, Summary: secSecurityText(key + " " + attrs["addresses"]), Attrs: attrs}
		if service := selected[port]; service != "" {
			attrs["service"] = service
		}
		if withOwners {
			secSecurityAddOwners(&item, entry.inodes, owners, byPID)
		}
		if selected == nil && item.Fingerprint == "" {
			item.Fingerprint = "?"
		}
		out.Items = append(out.Items, item)
		if ctx.Err() != nil {
			return out
		}
	}
	return out
}

func secSecurityAddOwners(item *edgeproto.SecurityItem, inodes []string, owners map[string]int, byPID map[int]secProc) {
	pids := make(map[int]struct{})
	for _, inode := range inodes {
		if pid := owners[inode]; pid != 0 {
			pids[pid] = struct{}{}
		}
	}
	names := make(map[string]struct{})
	for _, pid := range slices.Sorted(maps.Keys(pids)) {
		if proc, ok := byPID[pid]; ok && proc.Comm != "" {
			names[secRedact(proc.Comm)] = struct{}{}
			if len(item.Evidence) < edgeproto.MaxSecurityEvidenceLines {
				item.Evidence = append(item.Evidence, secSecurityProcLine(proc))
			}
		}
	}
	// Sort names so an owner restarting with a new PID does not change the fingerprint.
	item.Fingerprint = strings.Join(slices.Sorted(maps.Keys(names)), ", ")
	item.Attrs["process"] = secSecurityText(item.Fingerprint)
	if len(pids) != 0 {
		item.Attrs["count"] = strconv.Itoa(len(pids))
	}
}

func secSecurityProcLine(proc secProc) string {
	return secSecurityText(fmt.Sprintf("pid=%d uid=%d comm=%s", proc.PID, proc.UID, secRedact(proc.Comm)))
}

func secSecurityProcessItem(name string, procs []secProc) edgeproto.SecurityItem {
	item := edgeproto.SecurityItem{Key: name, Summary: name, Attrs: map[string]string{"count": strconv.Itoa(len(procs))}}
	for _, proc := range procs[:min(len(procs), edgeproto.MaxSecurityEvidenceLines)] {
		item.Evidence = append(item.Evidence, secSecurityProcLine(proc))
	}
	return item
}

func secTelnetListening(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) (out edgeproto.SecurityCheck) {
	out = secSecurityTCPCheck(ctx, env, map[uint16]string{23: ""}, false)
	out.Source += ", /proc"
	if ctx.Err() != nil {
		return out
	}
	procs, err := secProcesses(env)
	defer secApplyProcCoverage(&out, env)
	if err != nil {
		if out.State != edgeproto.SecurityFailed {
			secSecurityProblem(&out, secSecurityError(err, "/proc"), false)
		}
		return out
	}
	if out.State == edgeproto.SecurityFailed {
		out.State = edgeproto.SecurityDegraded
	}
	byName := make(map[string][]secProc)
	for _, proc := range procs {
		if ctx.Err() != nil {
			break
		}
		if proc.Comm == "telnetd" || proc.Comm == "in.telnetd" {
			byName[proc.Comm] = append(byName[proc.Comm], proc)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		out.Items = append(out.Items, secSecurityProcessItem(name, byName[name]))
	}
	return out
}

func secDockerAPIExposed(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) (out edgeproto.SecurityCheck) {
	const configPath = "/etc/docker/daemon.json"
	out = secSecurityTCPCheck(ctx, env, map[uint16]string{2375: ""}, false)
	out.Source += ", /proc"
	if ctx.Err() != nil {
		return out
	}
	procs, err := secProcesses(env)
	defer secApplyProcCoverage(&out, env)
	if err != nil {
		if out.State != edgeproto.SecurityFailed {
			secSecurityProblem(&out, secSecurityError(err, "/proc"), false)
		}
		return out
	}
	if out.State == edgeproto.SecurityFailed {
		out.State = edgeproto.SecurityDegraded
	}
	if !slices.ContainsFunc(procs, func(proc secProc) bool { return proc.Comm == "dockerd" }) {
		return out
	}

	out.Source += ", " + configPath
	var config struct {
		Hosts     []string `json:"hosts"`
		TLSVerify bool     `json:"tlsverify"`
	}
	data, truncated, err := secSecurityReadFile(ctx, env, configPath, 1<<20)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		secSecurityProblem(&out, secSecurityError(err, configPath), false)
		return out
	case truncated:
		secSecurityProblem(&out, secDetail("truncated", configPath), true)
		return out
	default:
		if err := json.Unmarshal(data, &config); err != nil {
			secSecurityProblem(&out, secSecurityError(err, configPath), false)
			return out
		}
	}
	configTCP := slices.ContainsFunc(config.Hosts, func(host string) bool { return strings.HasPrefix(host, "tcp://") })
	var matches []secProc
	for _, proc := range procs {
		if ctx.Err() != nil {
			break
		}
		if proc.Comm != "dockerd" {
			continue
		}
		cmdline := fmt.Sprintf("/proc/%d/cmdline", proc.PID)
		data, truncated, err := secSecurityDockerArgs(ctx, env, cmdline)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// A process can exit before its arguments are read.
		case err != nil:
			secSecurityProblem(&out, secSecurityError(err, cmdline), false)
		case truncated:
			secSecurityProblem(&out, secDetail("truncated", cmdline), true)
		case secSecurityDockerTCPFlag(strings.Split(string(data), "\x00"), configTCP, config.TLSVerify):
			matches = append(matches, proc)
		}
	}
	if len(matches) != 0 {
		item := secSecurityProcessItem("dockerd", matches)
		item.Summary = "dockerd tcp:// tlsverify=false"
		if configTCP {
			item.Attrs["config"] = configPath
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func secSecurityDockerArgs(ctx context.Context, env *secEnv, cmdline string) ([]byte, bool, error) {
	const limit = 64 << 10
	if env.proc == "" || env.proc == "/proc" {
		return secSecurityReadFile(ctx, env, cmdline, limit)
	}
	// Keep the same proc filesystem that supplied this PID in a sample scan.
	procPath := filepath.Clean(env.proc)
	filename := "/" + filepath.Base(procPath) + strings.TrimPrefix(cmdline, "/proc")
	return secSecurityReadFile(ctx, &secEnv{root: filepath.Dir(procPath)}, filename, limit)
}

func secSecurityDockerTCPFlag(args []string, tcp, tlsVerify bool) bool {
	for i := 1; i < len(args) && args[i] != "--"; i++ {
		arg := args[i]
		var host string
		switch {
		case arg == "--tlsverify":
			tlsVerify = true
		case strings.HasPrefix(arg, "--tlsverify="):
			if value, err := strconv.ParseBool(strings.TrimPrefix(arg, "--tlsverify=")); err == nil {
				tlsVerify = value
			}
		case arg == "-H" || arg == "--host":
			if i+1 < len(args) {
				i++
				host = args[i]
			}
		case strings.HasPrefix(arg, "--host="):
			host = strings.TrimPrefix(arg, "--host=")
		case strings.HasPrefix(arg, "-H"):
			host = strings.TrimPrefix(strings.TrimPrefix(arg, "-H"), "=")
		}
		tcp = tcp || strings.HasPrefix(host, "tcp://")
	}
	return tcp && !tlsVerify
}
