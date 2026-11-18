package edge

import (
	"context"
	"encoding/json"
	"errors"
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
// started, stopped or changed, and neither logs nor environment variables are read.
//
// Whoever can reach a runtime's socket can usually do anything that runtime can, which is why
// the owner has to opt in.

// ContainerConfig is the owner's switch for container collection; the zero value collects nothing.
type ContainerConfig struct {
	Enabled bool
	// Socket is the runtime socket's absolute path; empty looks through containerSockets.
	Socket string
}

// containersDeadline leaves the other sections their share of observeDeadline.
const containersDeadline = 8 * time.Second

// containerSockets are the only places a runtime socket is looked for when the owner names none.
var containerSockets = []string{
	"/var/run/docker.sock",
	"/run/podman/podman.sock",
	"/run/containerd/containerd.sock",
	"/run/k3s/containerd/containerd.sock",
	"/run/crio/crio.sock",
}

// ContainerSocket returns the configured socket or the first available default socket.
func (h *Host) ContainerSocket(cfg ContainerConfig) (string, error) {
	if cfg.Socket != "" {
		return cfg.Socket, nil
	}
	var denied error
	for _, path := range containerSockets {
		st, err := os.Stat(h.env.root + path)
		if err == nil && st.Mode()&os.ModeSocket != 0 {
			return path, nil
		}
		if denied == nil && errors.Is(err, os.ErrPermission) {
			denied = err
		}
	}
	return "", denied
}

func (c ContainerConfig) scope(ctx context.Context) *edgeproto.ContainerScope {
	if !c.Enabled {
		return &edgeproto.ContainerScope{}
	}
	if runtime.GOOS != "linux" {
		return &edgeproto.ContainerScope{Enabled: true, Configured: c.Socket}
	}
	info := theHost().RefreshContainer(ctx, c, 3*time.Second) // topology.observe reports read failures.
	return &edgeproto.ContainerScope{Enabled: true, Socket: info.Socket, Configured: c.Socket, Runtime: info.Runtime}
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
	socket, err := theHost().ContainerSocket(cfg)
	if err != nil {
		c.missing("containers", edgeproto.MissingReadFailed+": "+err.Error())
		c.outcomes.fail(edgeproto.CapContainers, edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied, err.Error())
		return
	}
	if socket == "" {
		c.missing("containers", edgeproto.MissingRuntimeNotFound)
		c.outcomes.fail(edgeproto.CapContainers, edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到容器运行时 socket")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, containersDeadline)
	defer cancel()
	list, err := listContainers(ctx, socket)
	if err != nil {
		c.missing("containers", edgeproto.MissingReadFailed+": "+err.Error())
		reason := edgeproto.ReasonTemporaryFailure
		if errors.Is(err, os.ErrPermission) {
			reason = edgeproto.ReasonPermissionDenied
		}
		if ctx.Err() != context.Canceled {
			c.outcomes.fail(edgeproto.CapContainers, edgeproto.StateUnavailable, reason, err.Error())
		}
		return
	}
	c.outcomes.ok(edgeproto.CapContainers)
	data, _ := json.Marshal(c.obs)
	used := len(data)
	budget := min(edgeproto.MaxContainersBytes, edgeproto.MaxObservationBytes-used)
	kept, dropped := capContainers(list, budget)
	c.obs.Containers = kept
	c.truncated("containers", dropped)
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
	} else if errors.Is(dockerErr, os.ErrPermission) {
		// gRPC converts dial errors to a status; the Docker dial keeps the socket error.
		return nil, dockerErr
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
	} else if errors.Is(dockerErr, os.ErrPermission) {
		return "", "", dockerErr
	}
	return "", "", err
}

// capContainers orders running containers first, then by name, and applies the caps of
// edgeproto: MaxContainers, MaxContainerPorts per container, MaxContainerString bytes per string
// (cut on a UTF-8 boundary) and budget bytes for the encoded list. dropped is how many
// containers were left out.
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
