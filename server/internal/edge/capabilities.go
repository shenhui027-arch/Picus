package edge

import (
	"runtime"
	"strings"

	"picus/internal/edgeproto"
)

// capabilities describes the last host probe and the owner's grants without probing again.
// Container restart observers map as follows:
//
//	not_applicable (collection off) -> unavailable / not_granted
//	unsupported_os                 -> unavailable / not_applicable
//	runtime_not_found               -> unavailable / missing_dependency
//	stream_failed (runtime probe)   -> degraded / temporary_failure
//	events_unsupported              -> degraded / missing_dependency
//	observable                      -> ok
func (a *Agent) capabilities() []edgeproto.Capability {
	h := theHost()
	capability := func(name string, granted bool) edgeproto.Capability {
		if !granted {
			return edgeproto.Capability{Name: name, State: edgeproto.StateUnavailable, Reason: edgeproto.ReasonNotGranted}
		}
		return edgeproto.Capability{Name: name, Granted: true, State: edgeproto.StateOK}
	}

	terminal := capability(edgeproto.CapTerminal, a.Terminal.Enabled)
	pty := a.factsPTY
	if !pty.Probed {
		pty = h.PTY
	}
	if terminal.Granted && pty.Probed && !pty.OK {
		terminal.State, terminal.Reason, terminal.Detail = edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied, pty.Err
	}
	upload := capability(edgeproto.CapFileUpload, a.Terminal.Enabled && a.Terminal.AllowUpload)
	download := capability(edgeproto.CapFileDownload, a.Terminal.Enabled && a.Terminal.AllowDownload)

	action := capability(edgeproto.CapAction, a.Scope.Actions)
	if action.Granted && a.RestartHelper == "" && h.Program("systemctl") == "" {
		action.State, action.Reason, action.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到 systemctl，且未配置重启助手"
	}

	inspect := capability(edgeproto.CapInspect, true)
	if !h.Init.Systemd {
		inspect.State, inspect.Reason, inspect.Detail = edgeproto.StateDegraded, edgeproto.ReasonNotApplicable, "没有 systemd，无法巡检服务状态"
	}

	kube := capability(edgeproto.CapKube, a.Kube != nil && a.Kube.APIURL != "")
	if !kube.Granted {
		kube.Reason = edgeproto.ReasonNotApplicable
	}

	container := capability(edgeproto.CapContainers, a.Containers.Enabled)
	info := h.Container()
	if container.Granted {
		switch {
		case info.Socket == "":
			container.State, container.Reason, container.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到容器运行时 socket"
		case info.Err != nil:
			container.State, container.Reason, container.Detail = edgeproto.StateDegraded, edgeproto.ReasonTemporaryFailure, info.Err.Error()
		}
	}
	restartContainer := container
	restartContainer.Name = edgeproto.CapRestartsContainers
	switch {
	case restartContainer.Granted && runtime.GOOS != "linux":
		restartContainer.State, restartContainer.Reason, restartContainer.Detail = edgeproto.StateUnavailable, edgeproto.ReasonNotApplicable, "仅在 Linux 上观察容器重启"
	case restartContainer.State == edgeproto.StateOK && info.Runtime != "docker" && info.Runtime != "podman":
		restartContainer.State, restartContainer.Reason, restartContainer.Detail = edgeproto.StateDegraded, edgeproto.ReasonMissingDependency, "运行时不提供容器事件流"
	}

	journal := h.Journal()
	restartSystemd := capability(edgeproto.CapRestartsSystemd, true)
	switch {
	case journal.Observable:
	case journal.Reason == edgeproto.ObserverJournalDenied:
		restartSystemd.State, restartSystemd.Reason, restartSystemd.Detail = edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied, journal.Detail
	case journal.Reason == edgeproto.ObserverJournalMissing:
		restartSystemd.State, restartSystemd.Reason, restartSystemd.Detail = edgeproto.StateDegraded, edgeproto.ReasonMissingDependency, journal.Detail
	default:
		restartSystemd.State, restartSystemd.Reason = edgeproto.StateUnavailable, edgeproto.ReasonNotApplicable
	}

	// Linux capability bit positions, also used when interpreting a host snapshot off Linux.
	const (
		capSysPtrace     = 1 << 19
		capDACReadSearch = 1 << 2
	)
	var missing []string
	if (h.EUID != 0 || h.ProcHidden) && h.Caps.Effective&capSysPtrace == 0 {
		missing = append(missing, "CAP_SYS_PTRACE")
	}
	if h.EUID != 0 && h.Caps.Effective&capDACReadSearch == 0 {
		missing = append(missing, "CAP_DAC_READ_SEARCH")
	}
	restartProcess := capability(edgeproto.CapRestartsProcesses, true)
	if len(missing) > 0 {
		restartProcess.State, restartProcess.Reason, restartProcess.Detail = edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied, "缺少 "+strings.Join(missing, "、")
	}
	topologyProcess := restartProcess
	topologyProcess.Name = edgeproto.CapTopologyProcesses

	lldp := capability(edgeproto.CapTopologyLLDP, true)
	if h.Program("lldpcli") == "" {
		lldp.State, lldp.Reason, lldp.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到 lldpcli"
	}

	return []edgeproto.Capability{
		terminal, upload, download, action, inspect, kube, container,
		restartSystemd, restartContainer, restartProcess, lldp, topologyProcess,
	}
}

func hostSummary(h *Host) *edgeproto.HostSummary {
	return &edgeproto.HostSummary{
		SystemdVersion: h.Init.Version,
		Cgroup:         h.Cgroup.Version,
		SELinux:        h.LSM.SELinux,
		AppArmor:       h.LSM.AppArmor,
	}
}
