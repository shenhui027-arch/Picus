package edge

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/edgeproto"
)

// The containers of this machine's container runtime, for the asset list and the topology map.
//
// Off unless the machine's owner starts the Edge with --collect-containers. The server cannot
// steer it: it rides on "topology.observe", which takes no parameters, and the socket comes from
// the owner's flag or the fixed list below. Only fixed read-only requests are sent: nothing is
// started, stopped or changed, and no logs are read. Of the processes' environment, only the two
// OpenTelemetry variables otelidentity.go names are looked at.
//
// Whoever can reach a runtime's socket can usually do anything that runtime can, which is why
// the owner has to opt in.

// ContainerConfig is the owner's switch for container collection; the zero value collects nothing.
type ContainerConfig struct {
	Enabled bool
	// Socket is the runtime socket's absolute path; empty looks through edgeproto.ContainerSockets.
	Socket string
}

// containersDeadline leaves the other sections their share of observeDeadline.
const containersDeadline = 8 * time.Second

// ContainerSocket returns the configured socket or the first available default socket.
func (h *Host) ContainerSocket(cfg ContainerConfig) string {
	if cfg.Socket != "" {
		return cfg.Socket
	}
	for _, path := range edgeproto.ContainerSockets {
		if st, err := os.Stat(h.env.root + path); err == nil && st.Mode()&os.ModeSocket != 0 {
			return path
		}
	}
	return ""
}

// scope also returns what it found, for the capabilities of the same facts report.
func (c ContainerConfig) scope(ctx context.Context) (*edgeproto.ContainerScope, ContainerInfo) {
	if !c.Enabled {
		return &edgeproto.ContainerScope{}, ContainerInfo{}
	}
	if runtime.GOOS != "linux" {
		return &edgeproto.ContainerScope{Enabled: true, Configured: c.Socket}, ContainerInfo{}
	}
	info := theHost().RefreshContainer(ctx, c, 3*time.Second) // topology.observe reports read failures.
	return &edgeproto.ContainerScope{Enabled: true, Socket: info.Socket, Configured: c.Socket, Runtime: info.Runtime}, info
}

// containers fills obs.Containers, or says in obs.Missing["containers"] why it could not:
// not_enabled, unsupported_os, runtime_not_found, or "read_failed: <error>". What the caps
// dropped is counted in obs.Truncated["containers"].
func (c *collector) containers(ctx context.Context, cfg ContainerConfig) {
	if !cfg.Enabled {
		c.missing("containers", edgeproto.MissingNotEnabled)
		return
	}
	if runtime.GOOS != "linux" {
		c.missing("containers", edgeproto.MissingUnsupportedOS)
		return
	}
	// Loading the list negotiates the API itself, under the collection deadline.
	host := theHost()
	socket := host.ContainerSocket(cfg)
	if socket == "" {
		c.missing("containers", edgeproto.MissingRuntimeNotFound)
		c.outcomes.fail(edgeproto.CapContainers, edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到容器运行时 socket")
		return
	}
	listCtx, cancel := context.WithTimeout(ctx, containersDeadline)
	defer cancel()
	list, err := listContainers(listCtx, socket)
	if err != nil {
		c.missing("containers", edgeproto.MissingReadFailed+": "+err.Error())
		// The round running out of time or being cancelled says nothing about the runtime.
		if ctx.Err() == nil {
			reason := edgeproto.ReasonTemporaryFailure
			if strings.Contains(err.Error(), "permission denied") {
				reason = edgeproto.ReasonPermissionDenied
			}
			c.outcomes.fail(edgeproto.CapContainers, edgeproto.StateUnavailable, reason, err.Error())
		}
		return
	}
	c.outcomes.ok(edgeproto.CapContainers)
	for i := range list {
		list[i].NetScope = c.scan.scopes[list[i].ID]
		list[i].Service = c.ids.container(c.scan.members[list[i].ID])
	}
	data, _ := json.Marshal(c.obs)
	used := len(data)
	budget := min(edgeproto.MaxContainersBytes, edgeproto.MaxObservationBytes-used)
	kept, dropped := capContainers(list, budget)
	c.obs.Containers = kept
	c.truncated("containers", dropped)
	// A sample must never displace inventory: a changing counter must not change
	// which containers appear in the snapshot.
	if len(kept) > 0 && listCtx.Err() == nil {
		encoded, _ := json.Marshal(c.obs)
		// The original encoding contained "containers":null. Charge any new
		// truncation metadata to this section as well.
		spare := budget - (len(encoded) - used + len("null"))
		host.usage.sample(listCtx, c, osProc{root: host.env.root + "/sys/fs/cgroup"}, spare, time.Now())
	}
}

// listContainers reads every container (stopped ones too) from the runtime behind socket. The
// socket speaks the Docker Engine API (Docker, Podman) or CRI (containerd, CRI-O); which one is
// found by asking each for its version, CRI first unless the path names docker or podman.
func listContainers(ctx context.Context, socket string) ([]edgeproto.Container, error) {
	path := strings.ToLower(socket)
	if strings.Contains(path, "docker") || strings.Contains(path, "podman") {
		return dockerContainers(ctx, socket)
	}
	list, err := criContainers(ctx, socket)
	if err == nil {
		return list, nil
	}
	if list, dockerErr := dockerContainers(ctx, socket); dockerErr == nil {
		return list, nil
	}
	return nil, err
}

func runtimeName(ctx context.Context, root, socket string) (api, name string, err error) {
	path := strings.ToLower(socket)
	address := root + socket
	if strings.Contains(path, "docker") || strings.Contains(path, "podman") {
		name, err := dockerRuntimeName(ctx, address)
		if err != nil {
			return "", "", err
		}
		return "docker", name, nil
	}
	name, err = criRuntimeName(ctx, address)
	if err == nil {
		return "cri", name, nil
	}
	if name, dockerErr := dockerRuntimeName(ctx, address); dockerErr == nil {
		return "docker", name, nil
	}
	return "", "", err
}

// capContainers orders running containers first, then by name, and applies the caps of
// edgeproto: MaxContainers, MaxContainerPorts, MaxContainerNetworks, MaxContainerAliases and
// MaxContainerLabels per container, MaxContainerString bytes per string (cut on a UTF-8
// boundary; network names, addresses, aliases, NetworkMode, label keys and values included) and
// budget bytes for the encoded list. dropped is how many containers were left out.
func capContainers(list []edgeproto.Container, budget int) (kept []edgeproto.Container, dropped int) {
	if list == nil {
		list = []edgeproto.Container{}
	}
	if budget <= 0 {
		return list[:0], len(list)
	}
	sortContainers(list)
	for i := range list {
		c := &list[i]
		c.Name = capContainerString(c.Name)
		c.Image = capContainerString(c.Image)
		c.Pod = capContainerString(c.Pod)
		c.Namespace = capContainerString(c.Namespace)
		c.Hostname = capContainerString(c.Hostname)
		c.Runtime = capContainerString(c.Runtime)
		if len(c.Ports) > edgeproto.MaxContainerPorts {
			c.Ports = c.Ports[:edgeproto.MaxContainerPorts]
		}
		c.NetworkMode = capContainerString(c.NetworkMode)
		if len(c.Networks) > edgeproto.MaxContainerNetworks {
			c.Networks = c.Networks[:edgeproto.MaxContainerNetworks]
		}
		for j := range c.Networks {
			network := &c.Networks[j]
			network.Name = capContainerString(network.Name)
			network.IP = capContainerString(network.IP)
			network.IPv6 = capContainerString(network.IPv6)
			if len(network.Aliases) > edgeproto.MaxContainerAliases {
				network.Aliases = network.Aliases[:edgeproto.MaxContainerAliases]
			}
			for k, alias := range network.Aliases {
				network.Aliases[k] = capContainerString(alias)
			}
		}
		if len(c.Labels) > 0 {
			keys := make([]string, 0, len(c.Labels))
			for key := range c.Labels {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			keys = keys[:min(len(keys), edgeproto.MaxContainerLabels)]
			labels := make(map[string]string, len(keys))
			for _, key := range keys {
				capped := capContainerString(key)
				if _, exists := labels[capped]; !exists {
					labels[capped] = capContainerString(c.Labels[key])
				}
			}
			c.Labels = labels
		}
	}
	kept = list
	if len(kept) > edgeproto.MaxContainers {
		kept = kept[:edgeproto.MaxContainers]
	}
	if data, _ := json.Marshal(kept); len(data) > budget {
		low, high := 0, len(kept)-1
		for low < high {
			mid := (low + high + 1) / 2
			data, _ := json.Marshal(kept[:mid])
			if len(data) <= budget {
				low = mid
			} else {
				high = mid - 1
			}
		}
		kept = kept[:low]
	}
	return kept, len(list) - len(kept)
}

func sortContainers(list []edgeproto.Container) {
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if (a.State == "running") != (b.State == "running") {
			return a.State == "running"
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
}

func capContainerString(s string) string {
	if len(s) <= edgeproto.MaxContainerString {
		return s
	}
	end := edgeproto.MaxContainerString
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// keptLabels are the labels edgeproto.KeepContainerLabel keeps (picus.* and the Compose and
// Kubernetes naming conventions), nil when there are none; a later map wins. Caps are
// capContainers' job.
func keptLabels(labels ...map[string]string) map[string]string {
	var out map[string]string
	for _, source := range labels {
		for key, value := range source {
			if !edgeproto.KeepContainerLabel(key) {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[key] = value
		}
	}
	return out
}
