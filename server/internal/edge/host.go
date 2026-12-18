package edge

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Host is what this machine lets the Edge do. Static capabilities are probed at start after
// switching to the service user inside the unit's sandbox. Programs, the container runtime,
// journal access and PTY availability are refreshed when features need them;
// what only an operation can tell (a filesystem refusing renameat2, a permission
// denied on one file) is still handled where it happens, from the actual error.
//
// The decisions are by what the probes find, never by distribution name: a new Linux with the
// same mechanisms needs no code, only a sample under testdata/hosts.
type Host struct {
	env hostEnv

	// Init is the service manager. Systemd is true when /run/systemd/system is a directory (the
	// test systemd itself documents); Version is `systemctl --version`'s first number, 0 when
	// unknown.
	Init InitInfo `json:"init"`
	// Programs holds the last lookup of every program in programDirs, with an empty path when
	// it was not found. Read the map directly only before sharing the Host.
	Programs map[string]string `json:"programs"`
	EUID     int               `json:"euid"`
	// Caps are the thread's capability sets (threadCaps).
	Caps CapInfo `json:"caps"`
	// ProcHidden is true when /proc is mounted with hidepid=1 or 2 (or invisible): other users'
	// processes cannot be listed without CAP_SYS_PTRACE.
	ProcHidden bool `json:"proc_hidden"`
	// PTY holds the last terminal check. Read it directly only before sharing the Host.
	PTY    PTYInfo    `json:"pty"`
	Cgroup CgroupInfo `json:"cgroup"`
	LSM    LSMInfo    `json:"lsm"`
	// Locale is the UTF-8 LANG found at startup, empty when none is installed.
	Locale string `json:"locale"`
	// BTF reports whether the kernel exposes vmlinux BTF, nil when the probe cannot tell.
	BTF *bool `json:"btf,omitempty"`

	mu        sync.Mutex
	container ContainerInfo
	usage     containerSampler
}

type InitInfo struct {
	Systemd bool `json:"systemd"`
	Version int  `json:"version,omitempty"`
}

type CapInfo struct {
	Effective, Permitted, Bounding, Ambient uint64
	Err                                     string `json:",omitempty"` // threadCaps failed
}

type PTYInfo struct {
	// OK is a pty pair opened and closed as the terminal user (probePty); Err is why not. Only
	// probed when the terminal is on.
	Probed bool   `json:"probed"`
	OK     bool   `json:"ok"`
	Err    string `json:"err,omitempty"`
}

type CgroupInfo struct {
	// Version is 2 when /sys/fs/cgroup/cgroup.controllers exists (unified), 1 otherwise when
	// /proc/self/cgroup has a named hierarchy, 0 when neither can be read.
	Version     int      `json:"version"`
	Controllers []string `json:"controllers,omitempty"` // v2: cgroup.controllers; v1: the hierarchies of /proc/self/cgroup
}

type LSMInfo struct {
	// SELinux is "enforcing", "permissive" or "" (not active), from /sys/fs/selinux/enforce.
	SELinux string `json:"selinux,omitempty"`
	// AppArmor is true when /sys/module/apparmor/parameters/enabled reads Y.
	AppArmor bool `json:"apparmor,omitempty"`
}

// ContainerInfo is the runtime socket in use and how it answers.
type ContainerInfo struct {
	Socket string `json:"socket,omitempty"` // the owner's, else the first of edgeproto.ContainerSockets that is a socket
	// API is "docker" for a path naming docker or podman, else "cri" (tried first) or "docker"
	// by what answered; empty when nothing answered.
	API     string `json:"api,omitempty"`
	Runtime string `json:"runtime,omitempty"`
	Err     error  `json:"-"`
}

// JournalInfo is the systemd restart observer's view of the journal (systemdObserver).
type JournalInfo struct {
	Observable bool   `json:"observable"`
	Mode       string `json:"mode,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Hooks      bool   `json:"hooks,omitempty"`
}

// hostEnv is where the probes look: the machine itself, or a sample directory in tests.
type hostEnv struct {
	// root prefixes absolute paths read by the filesystem probes ("" on the machine).
	root string
	// run runs a program with fixed arguments and returns its standard output; on the machine it
	// is exec with PATH=/usr/sbin:/usr/bin:/sbin:/bin and LANG=C, as the probes do now.
	run func(ctx context.Context, argv []string) ([]byte, error)
	// caps reads the thread's capability sets; hostThreadCaps on the machine.
	caps func() (CapInfo, error)
	euid func() int
	pty  func(TerminalConfig) error
}

// programDirs preserves the journal and LLDP lookup order. Action steps still use actionPath.
var programDirs = map[string][]string{
	"systemctl":  {"/usr/bin", "/bin", "/usr/sbin", "/sbin"},
	"journalctl": {"/usr/bin", "/bin", "/usr/sbin", "/sbin"},
	"lldpcli":    {"/usr/sbin", "/usr/bin", "/sbin", "/bin", "/usr/local/sbin", "/usr/local/bin"},
}

// HostConfig supplies the terminal settings for a sample probe.
type HostConfig struct {
	Terminal TerminalConfig
}

// ProbeHost probes the machine's static capabilities. Unreadable values are recorded as unknown
// or missing.
func ProbeHost(ctx context.Context) *Host {
	return probeHost(ctx, HostConfig{}, machineEnv())
}

func probeHost(ctx context.Context, cfg HostConfig, env hostEnv) *Host {
	h := &Host{env: env, Programs: make(map[string]string, len(programDirs)), EUID: -1}
	if env.euid != nil {
		h.EUID = env.euid()
	}
	if env.caps != nil {
		caps, err := env.caps()
		h.Caps = caps
		if err != nil {
			h.Caps.Err = err.Error()
		}
	}
	for name := range programDirs {
		h.Program(name)
	}
	if st, err := os.Stat(env.root + "/run/systemd/system"); err == nil {
		h.Init.Systemd = st.IsDir()
	}
	if data, err := os.ReadFile(env.root + "/proc/mounts"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[1] != "/proc" || fields[2] != "proc" {
				continue
			}
			options := strings.Split(fields[3], ",")
			h.ProcHidden = slices.Contains(options, "hidepid=1") || slices.Contains(options, "hidepid=2") ||
				slices.Contains(options, "hidepid=invisible")
		}
	}
	controllers := env.root + "/sys/fs/cgroup/cgroup.controllers"
	if _, err := os.Stat(controllers); err == nil {
		data, _ := os.ReadFile(controllers)
		h.Cgroup = CgroupInfo{Version: 2, Controllers: strings.Fields(string(data))}
	} else if data, err := os.ReadFile(env.root + "/proc/self/cgroup"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.SplitN(line, ":", 3)
			if len(fields) == 3 && fields[1] != "" {
				h.Cgroup.Version = 1
				// name=systemd is a named hierarchy, not a controller.
				if !strings.HasPrefix(fields[1], "name=") {
					h.Cgroup.Controllers = append(h.Cgroup.Controllers, strings.Split(fields[1], ",")...)
				}
			}
		}
	}
	if data, err := os.ReadFile(env.root + "/sys/fs/selinux/enforce"); err == nil {
		switch strings.TrimSpace(string(data)) {
		case "1":
			h.LSM.SELinux = "enforcing"
		case "0":
			h.LSM.SELinux = "permissive"
		}
	}
	if data, err := os.ReadFile(env.root + "/sys/module/apparmor/parameters/enabled"); err == nil {
		h.LSM.AppArmor = strings.TrimSpace(string(data)) == "Y"
	}
	_, err := os.Stat(env.root + "/sys/kernel/btf/vmlinux")
	if present := err == nil; present || os.IsNotExist(err) {
		h.BTF = &present
	}
	h.Locale = shellLang(env.root)

	if path := h.Programs["systemctl"]; h.Init.Systemd && path != "" && env.run != nil {
		versionCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		if data, err := env.run(versionCtx, []string{env.root + path, "--version"}); err == nil {
			line, _, _ := strings.Cut(string(data), "\n")
			for _, field := range strings.Fields(line) {
				if n, err := strconv.Atoi(field); err == nil {
					h.Init.Version = n
					break
				}
			}
		}
	}
	// Sample roots exercise the PTY probe alongside static capabilities.
	if env.root != "" {
		h.RefreshPTY(cfg.Terminal)
	}
	return h
}

// ebpfInstrumentation checks visible processes on each facts report. Processes can exit during
// the scan or be hidden by hidepid, so unreadable entries are skipped.
func (h *Host) ebpfInstrumentation() string {
	proc := osProc{root: h.env.root + "/proc"}
	entries, _ := proc.ReadDir("")
	running := ""
	for _, name := range entries {
		pid, err := strconv.ParseUint(name, 10, 31)
		if err != nil || pid == 0 {
			continue
		}
		data, err := proc.ReadFile(pidPath(int32(pid), "comm"), 64)
		if err != nil {
			continue
		}
		comm := strings.TrimSuffix(string(data), "\n")
		if comm == "obi" {
			return "obi"
		}
		if strings.HasPrefix(comm, "beyla") {
			running = "beyla"
		}
	}
	return running
}

// machineEnv is the real machine.
func machineEnv() hostEnv {
	return hostEnv{
		run: func(ctx context.Context, argv []string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
			// A descendant that keeps the output open must not hold the Edge's start past ctx.
			cmd.WaitDelay = time.Second
			return cmd.Output()
		},
		caps: hostThreadCaps,
		euid: os.Geteuid,
		pty:  func(cfg TerminalConfig) error { return probeTerminal(cfg) },
	}
}

// Program looks up name in its fixed directories and records the path, or "" when it is missing.
func (h *Host) Program(name string) string {
	dirs, ok := programDirs[name]
	if !ok {
		return ""
	}
	path := ""
	for _, dir := range dirs {
		candidate := dir + "/" + name
		st, err := os.Stat(h.env.root + candidate)
		if err != nil || st.IsDir() || st.Mode().Perm()&0o111 == 0 {
			continue
		}
		if name == "lldpcli" && !st.Mode().IsRegular() {
			continue
		}
		path = candidate
		break
	}
	h.mu.Lock()
	h.Programs[name] = path
	h.mu.Unlock()
	return path
}

// Container is the runtime socket's state as of the last RefreshContainer.
func (h *Host) Container() ContainerInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.container
}

// RefreshJournal probes journal access independently of ctx; a probe that ends after ctx is done reports nothing.
func (h *Host) RefreshJournal(ctx context.Context) JournalInfo {
	info := h.systemdObserver()
	if ctx.Err() != nil {
		return JournalInfo{}
	}
	return info
}

// RefreshContainer probes the runtime with the caller's timeout and records the result.
func (h *Host) RefreshContainer(ctx context.Context, cfg ContainerConfig, timeout time.Duration) ContainerInfo {
	var info ContainerInfo
	if runtime.GOOS == "linux" {
		info.Socket = h.ContainerSocket(cfg)
		if info.Socket != "" {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			info.API, info.Runtime, info.Err = runtimeName(ctx, h.env.root, info.Socket)
		}
	}
	h.mu.Lock()
	h.container = info
	h.mu.Unlock()
	return info
}

// RefreshPTY checks current PTY availability for an enabled terminal and records the result.
func (h *Host) RefreshPTY(cfg TerminalConfig) PTYInfo {
	var info PTYInfo
	if cfg.Enabled && h.env.pty != nil {
		info.Probed = true
		if err := h.env.pty(cfg); err != nil {
			info.Err = err.Error()
		} else {
			info.OK = true
		}
	}
	h.mu.Lock()
	h.PTY = info
	h.mu.Unlock()
	return info
}

// currentHost is the process's Host: set once by the command after the privilege switch
// (UseHost), probed on first use otherwise (tests that do not care).
var currentHost atomic.Pointer[Host]

var fallbackHost = sync.OnceValue(func() *Host {
	return ProbeHost(context.Background())
})

// UseHost makes h the Host every module asks.
func UseHost(h *Host) { currentHost.Store(h) }

func theHost() *Host {
	if h := currentHost.Load(); h != nil {
		return h
	}
	currentHost.CompareAndSwap(nil, fallbackHost())
	return currentHost.Load()
}
