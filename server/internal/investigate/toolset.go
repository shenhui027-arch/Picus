package investigate

import (
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/incidents"
)

// The tools an investigation has in full from its first turn (agent.Request.Resident). Every
// investigation of one kind of alert gets the same set, so a service's prompt cache serves its
// turns; what is left out is declared in one line and loaded when the model needs it. Left out are
// the tools few investigations use, unless the alert is of the kind they are for:
//   - the code repository tools: wanted only once a code defect is suspected;
//   - query_kube: unless the alert is about something on Kubernetes (onKubernetes);
//   - get_host_security: unless the alert comes from host security (hostSecuritySource);
//   - the tools of MCP servers, which people add per site.
// Every other tool is resident, a tool added later among them.

// codeTools are the tools that read code repositories and their history.
var codeTools = []string{"find_definition", "find_references", "read_code", "search_code", "code_calls", "code_imports",
	"compare_versions", "repo_versions", "version_commits", "commit_detail", "trace_versions"}

const (
	kubeTool         = "query_kube"
	hostSecurityTool = "get_host_security"
	// hostSecuritySource is the "source" label of the alerts host security raises.
	hostSecuritySource = "host_security"
)

// kubeLabels are labels only an alert about something on Kubernetes carries.
var kubeLabels = []string{"pod", "pod_name", "deployment", "statefulset", "daemonset", "namespace"}

// residentTools names the tools of tools an investigation of inc has in full from the start, in
// the order of tools.
func residentTools(inc incidents.Incident, tools []agent.Tool) []string {
	names := []string{}
	for _, t := range tools {
		if !onDemand(inc, t) {
			names = append(names, t.Name)
		}
	}
	return names
}

// onDemand tells whether t starts declared only in an investigation of inc.
func onDemand(inc incidents.Incident, t agent.Tool) bool {
	switch {
	case strings.HasPrefix(t.Source, "mcp:"), slices.Contains(codeTools, t.Name):
		return true
	case t.Name == kubeTool:
		return !onKubernetes(inc)
	case t.Name == hostSecurityTool:
		return inc.Labels["source"] != hostSecuritySource
	}
	return false
}

// onKubernetes tells whether inc is about something on Kubernetes: its object is a pod or a
// workload, or it carries one of kubeLabels.
func onKubernetes(inc incidents.Incident) bool {
	if inc.ObjectKind == incidents.ObjectPod || inc.ObjectKind == incidents.ObjectWorkload {
		return true
	}
	return slices.ContainsFunc(kubeLabels, func(label string) bool { return strings.TrimSpace(inc.Labels[label]) != "" })
}
