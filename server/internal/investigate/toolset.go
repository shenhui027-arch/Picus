package investigate

import (
	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/investigate/toolsets"
)

// residentTools names the tools of tools an investigation of inc has in full from the start
// (agent.Request.Resident), in the order of tools, as the toolset catalog has them: the built-in
// rules under toolsets/ plus the site's catalog.d/toolsets.
func residentTools(inc incidents.Incident, tools []agent.Tool) []string {
	return toolsets.Active().Resident(inc, tools)
}
