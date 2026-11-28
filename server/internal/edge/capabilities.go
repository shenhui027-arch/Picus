package edge

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"picus/internal/edgeproto"
)

// outcomes holds the latest actual result of each capability, noted where the work is done.
type outcomes struct {
	mu           sync.Mutex
	m            map[string]outcome
	factsChanged chan struct{}
}

type outcome struct{ state, reason, detail string }

func (o *outcomes) ok(name string) {
	// Keep an entry for a completed first observation, with no failure to overlay.
	o.fail(name, "", "", "")
}

func (o *outcomes) fail(name, state, reason, detail string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = make(map[string]outcome)
	}
	prev, observed := o.m[name]
	o.m[name] = outcome{state, reason, firstLine(detail)}
	if (name == edgeproto.CapRestartsContainers || name == edgeproto.CapRestartsSystemd) && (observed && prev.state == "") != (state == "") {
		select {
		case o.factsChanged <- struct{}{}:
		default:
		}
	}
}

// capabilities overlays actual failures on the owner's grants and existing host checks.
// info is the container runtime as this facts report found it, so both say the same.
func (a *Agent) capabilities(info ContainerInfo, scopes ...*edgeproto.SkillToolScope) []edgeproto.Capability {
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
	terminalRoot := capability(edgeproto.CapTerminalRoot, a.Terminal.Enabled && a.Terminal.Root)
	if terminalRoot.Granted {
		if why := rootHelperProblem(); why != "" {
			terminalRoot.State, terminalRoot.Reason, terminalRoot.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, why
		}
	}
	upload := capability(edgeproto.CapFileUpload, a.Terminal.Enabled && a.Terminal.AllowUpload)
	download := capability(edgeproto.CapFileDownload, a.Terminal.Enabled && a.Terminal.AllowDownload)

	action := capability(edgeproto.CapAction, a.Scope.Actions)
	if action.Granted && h.Program("systemctl") == "" {
		action.State, action.Reason, action.Detail = edgeproto.StateDegraded, edgeproto.ReasonMissingDependency, "找不到 systemctl，服务重启和等待就绪不可用，其他已授权动作可用"
	}
	change := capability(edgeproto.CapChange, hasChangeGrants(a.Scope))
	if change.Granted {
		switch {
		case a.ChangeHelperCheckFailure != "":
			change.State, change.Reason, change.Detail = edgeproto.StateDegraded, edgeproto.ReasonMissingDependency, a.ChangeHelperCheckFailure
		case len(a.Scope.Units) > 0 && (!h.Init.Systemd || h.Program("systemctl") == ""):
			change.State, change.Reason, change.Detail = edgeproto.StateDegraded, edgeproto.ReasonMissingDependency, "没有可用的 systemd 或 systemctl，服务变更不可用"
		case len(a.Scope.Units) > 0 && a.RestartHelperCheckFailure != "":
			change.State, change.Reason, change.Detail = edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied, a.RestartHelperCheckFailure
		}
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
	if container.Granted {
		switch {
		case errors.Is(info.Err, os.ErrPermission):
			container.State, container.Reason, container.Detail = edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied, info.Err.Error()
		case info.Socket == "":
			container.State, container.Reason, container.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到容器运行时 socket"
		case info.Err != nil:
			container.State, container.Reason, container.Detail = edgeproto.StateDegraded, edgeproto.ReasonTemporaryFailure, info.Err.Error()
		}
	}
	var skillScope *edgeproto.SkillToolScope
	if len(scopes) != 0 {
		skillScope = scopes[0]
	} else {
		skillScope = a.skillToolScope()
	}
	tools := capability(edgeproto.CapSkillTool, skillScope.Enabled)
	scripts := capability(edgeproto.CapSkillScripts, skillScope.Enabled && skillScope.Scripts)
	for _, c := range []*edgeproto.Capability{&tools, &scripts} {
		if !c.Granted {
			continue
		}
		switch {
		case runtime.GOOS != "linux":
			c.State, c.Reason, c.Detail = edgeproto.StateUnavailable, edgeproto.ReasonNotApplicable, "unsupported_platform"
		case c == &scripts && !skillCanIsolateTool():
			c.State, c.Reason, c.Detail = edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied, "Edge 缺少 CAP_SETUID、CAP_SETGID、CAP_KILL，不能以独立用户执行脚本类工具"
		}
	}
	if tools.State == edgeproto.StateOK && skillScope.ConnectionsError != "" {
		tools.State, tools.Reason, tools.Detail = edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied, skillScope.ConnectionsError
		tools.Detail += "。本机 Docker 和 Keepalived 工具仍可按主机可用状态执行。"
	}
	if scripts.State == edgeproto.StateOK {
		if _, _, err := lookSkillProgram([]string{"sh"}); errors.Is(err, exec.ErrNotFound) {
			scripts.State, scripts.Reason, scripts.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "interpreter_not_found: sh"
		} else if err != nil {
			scripts.State, scripts.Reason, scripts.Detail = edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, err.Error()
		}
	}

	restartSystemd := capability(edgeproto.CapRestartsSystemd, true)
	restartContainer := capability(edgeproto.CapRestartsContainers, a.Containers.Enabled)

	// Linux capability bit positions, also used when interpreting a host snapshot off Linux.
	const (
		capSysPtrace     = 1 << 19
		capDACReadSearch = 1 << 2
	)
	var missing []string
	if h.Caps.Effective&capSysPtrace == 0 {
		missing = append(missing, "CAP_SYS_PTRACE")
	}
	if h.Caps.Effective&capDACReadSearch == 0 {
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

	rules := capability(edgeproto.CapManagedPrometheusRules, a.Managed.RulesDir != "")
	alertmanager := capability(edgeproto.CapManagedAlertmanager, a.Managed.AMFile != "")
	for _, target := range a.Managed.paths() {
		c := &rules
		reason, detail := managedState(target.Path)
		if target.Target == edgeproto.ManagedAlertmanager {
			c = &alertmanager
			if reason == "" && detail != "" {
				reason = edgeproto.ReasonMissingDependency // the configured file has the rules basename
			}
		}
		if reason != "" {
			c.State, c.Reason, c.Detail = edgeproto.StateUnavailable, reason, detail
		}
	}

	all := []edgeproto.Capability{
		terminal, terminalRoot, upload, download, action, change, inspect, kube, container,
		restartSystemd, restartContainer, restartProcess, lldp, topologyProcess, tools, scripts,
		rules, alertmanager,
	}
	a.outcomes.mu.Lock()
	defer a.outcomes.mu.Unlock()
	report := all[:0]
	for _, c := range all {
		result, observed := a.outcomes.m[c.Name]
		if c.Granted {
			if !observed && (c.Name == edgeproto.CapRestartsSystemd || c.Name == edgeproto.CapRestartsContainers) {
				c.State, c.Reason = edgeproto.StateUnavailable, edgeproto.ReasonTemporaryFailure
			} else if result.state != "" {
				c.State, c.Reason, c.Detail = result.state, result.reason, result.detail
			}
		}
		report = append(report, c)
	}
	return report
}

func hostSummary(h *Host) *edgeproto.HostSummary {
	return &edgeproto.HostSummary{
		SystemdVersion:      h.Init.Version,
		Cgroup:              h.Cgroup.Version,
		SELinux:             h.LSM.SELinux,
		AppArmor:            h.LSM.AppArmor,
		BTF:                 h.BTF,
		EBPFInstrumentation: h.ebpfInstrumentation(),
	}
}
