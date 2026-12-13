package home

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/terminal"
	"picus/internal/workflows"
)

const (
	changesWindow = 7 * 24 * time.Hour
	maxChanges    = 30
)

// The kinds of change, which are also the names of their sources.
const (
	ChangeAction   = "action"   // an action that ran on a machine or a managed delivery decision
	ChangeWorkflow = "workflow" // a workflow run
	ChangeConfig   = "config"   // a change to the platform's own configuration, from the audit log
	ChangeTerminal = "terminal" // a terminal access window, only in a device's feed
	ChangeEdge     = "edge"     // an Edge came online, went offline or changed its grants, only in a device's feed
)

// Change is one entry of the recent-changes feed.
type Change struct {
	Kind string `json:"kind"`
	// At is when the change occurred; for terminal, the window's start time.
	At time.Time `json:"at"`
	// Action is what was done. action: the catalog action id. workflow: the trigger kind (manual,
	// incident, schedule). config: the audit action (datasource.update, workflow.enable, …).
	// terminal: "terminal.window". edge: "edge.online", "edge.offline" or "edge.scope".
	Action string `json:"action"`
	// Status is how it ended. action: succeeded, failed, unknown. workflow: the run's status. config: "".
	// terminal: the window's status (active or ended). edge: "".
	Status string `json:"status"`
	// Subject names what it was done to. action and terminal: the device name. workflow: the workflow
	// name. config: the name of the object when the audit entry has one, else "" (the page then shows the id).
	// edge: "" (the device is already known).
	Subject string `json:"subject"`
	// Actor is the username behind it and ActorName the display name when the user still exists. Empty
	// for a schedule, the system or an Edge event. For terminal, the window's requester.
	Actor     string `json:"actor"`
	ActorName string `json:"actor_name"`
	// ID opens the source. action: the request id. workflow: the run id. config: the numeric id of the
	// audit target when it has one, else 0. For a postmortem, ID is its incident's id.
	// terminal: the window id. edge: 0.
	ID int64 `json:"id"`
	// PostmortemID selects the exact postmortem on its incident's page.
	PostmortemID int64 `json:"postmortem_id,omitempty"`
	// ParentID is the workflow id of a workflow run, else 0.
	ParentID int64 `json:"parent_id"`
	// edge scope changes: which grants changed (actions, terminal, containers).
	Changed []string `json:"changed,omitempty"`
}

// ChangeFeed is the recent-changes feed and the state of each source it read.
type ChangeFeed struct {
	Items   []Change `json:"items"`   // newest first, at most maxChanges
	Sources []Source `json:"sources"` // action, workflow, config at home; action, config, terminal, edge per device
}

// configChange describes one audit action that counts as a configuration change.
type configChange struct {
	// minRole is the least role that may see it: the role the owning module asks for on the GET
	// route that shows the same object. The audit log itself is admin-only, so nothing reaches a
	// caller that the module's own pages would not show them.
	minRole string
}

// configChanges is the audit actions the feed takes in. Anything not listed stays out: logins,
// conversations, runs, approvals (those reach the feed through their own modules), failed attempts.
var configChanges = map[string]configChange{
	"datasource.update":            {"admin"},
	"datasource.reset":             {"admin"},
	"llm.provider.create":          {"admin"},
	"llm.provider.update":          {"admin"},
	"llm.provider.delete":          {"admin"},
	"llm.model.create":             {"admin"},
	"llm.model.update":             {"admin"},
	"llm.model.delete":             {"admin"},
	"llm.defaults.set":             {"viewer"},
	"user.create":                  {"admin"},
	"user.role":                    {"admin"},
	"user.enable":                  {"admin"},
	"user.disable":                 {"admin"},
	"notify.channel.create":        {"admin"},
	"notify.channel.update":        {"admin"},
	"notify.channel.delete":        {"admin"},
	"mcp.server.create":            {"admin"},
	"mcp.server.update":            {"admin"},
	"mcp.server.delete":            {"admin"},
	"kube.cluster.create":          {"viewer"},
	"kube.cluster.update":          {"viewer"},
	"kube.cluster.delete":          {"viewer"},
	"topology.snmp_profile.create": {"admin"},
	"topology.snmp_profile.update": {"admin"},
	"topology.snmp_profile.delete": {"admin"},
	"investigation.settings":       {"viewer"},
	"imbot.platform.update":        {"admin"},
	"skills.create":                {"viewer"},
	"skills.update":                {"viewer"},
	"skills.delete":                {"viewer"},
	"skills.enable":                {"viewer"},
	"skills.disable":               {"viewer"},
	"skills.copy":                  {"viewer"},
	"skills.import":                {"viewer"},
	"workflow.create":              {"viewer"},
	"workflow.update":              {"viewer"},
	"workflow.enable":              {"viewer"},
	"workflow.disable":             {"viewer"},
	"workflow.delete":              {"viewer"},
	"inspection.task.create":       {"viewer"},
	"inspection.task.update":       {"viewer"},
	"inspection.task.delete":       {"viewer"},
	"alertrule.create":             {"viewer"},
	"alertrule.update":             {"viewer"},
	"alertrule.delete":             {"viewer"},
	"device.enroll":                {"viewer"},
	"device.remove":                {"viewer"},
	"topology.node.create":         {"viewer"},
	"topology.node.delete":         {"viewer"},
	"topology.edge.create":         {"viewer"},
	"topology.edge.delete":         {"viewer"},
	"postmortem.create":            {"viewer"},
	"postmortem.confirm":           {"viewer"},
}

func (m *Module) changes(w http.ResponseWriter, r *http.Request, user auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, m.feed(r.Context(), user, 0))
}

// DeviceChanges returns the overview's recent-changes feed narrowed to one device, with the same
// visibility rules, terminal windows in place of workflow runs and the Edge's events.
func (m *Module) DeviceChanges(ctx context.Context, user auth.User, deviceID int64) ChangeFeed {
	return m.feed(ctx, user, deviceID)
}

// feed merges the sources, each read under sourceTimeout at the same time, newest first.
// A source that fails is marked in Sources and the others still fill the feed. Config changes are
// read with one audit query (AuditFilter.Actions holds the actions this caller may see) and the
// display names with one Users query; audit details are never passed on.
func (m *Module) feed(ctx context.Context, user auth.User, deviceID int64) ChangeFeed {
	since := time.Now().Add(-changesWindow)
	var executed []actions.Request
	var runs []workflows.Run
	var entries []auth.AuditEntry
	var windows []terminal.Window
	var events []devices.Event
	names := map[string]string{}
	var actionsOK, workflowsOK, configOK, terminalOK, edgeOK bool
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		actionsOK = m.read(ctx, ChangeAction, func(ctx context.Context) error {
			var err error
			if deviceID == 0 {
				executed, err = m.deps.Actions.Executed(ctx, since, maxChanges)
			} else {
				executed, err = m.deps.Actions.ExecutedOn(ctx, deviceID, since, maxChanges)
			}
			return err
		})
	}()
	go func() {
		defer wg.Done()
		if deviceID == 0 {
			workflowsOK = m.read(ctx, ChangeWorkflow, func(ctx context.Context) error {
				var err error
				runs, err = m.deps.Workflows.RecentRuns(ctx, since, maxChanges)
				return err
			})
		} else {
			terminalOK = m.read(ctx, ChangeTerminal, func(ctx context.Context) error {
				var err error
				windows, err = m.deps.Terminal.WindowsOn(ctx, user, deviceID, since, maxChanges)
				return err
			})
		}
	}()
	go func() {
		defer wg.Done()
		configOK = m.read(ctx, ChangeConfig, func(ctx context.Context) error {
			allowed := []string{}
			for action, change := range configChanges {
				if user.Can(change.minRole) && (deviceID == 0 || strings.HasPrefix(action, "device.")) {
					allowed = append(allowed, action)
				}
			}
			sort.Strings(allowed)
			filter := auth.AuditFilter{Actions: allowed, From: since, Limit: maxChanges, NoTotal: true}
			if deviceID != 0 {
				filter.TargetPrefix = fmt.Sprintf("device/%d ", deviceID)
			}
			var err error
			if len(allowed) > 0 {
				entries, _, err = m.deps.Audit.AuditLog(ctx, filter)
			}
			return err
		})
	}()
	go func() {
		defer wg.Done()
		var users []auth.UserRow
		if m.read(ctx, "users", func(ctx context.Context) error {
			var err error
			users, err = m.deps.Audit.Users(ctx)
			return err
		}) {
			for _, user := range users {
				names[user.Username] = user.DisplayName
			}
		}
	}()
	if deviceID != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			edgeOK = m.read(ctx, ChangeEdge, func(ctx context.Context) error {
				var err error
				events, err = m.deps.Devices.Events(ctx, deviceID, since, maxChanges)
				return err
			})
		}()
	}
	wg.Wait()
	body := ChangeFeed{Items: []Change{}, Sources: []Source{
		sourceState(ChangeAction, actionsOK), sourceState(ChangeWorkflow, workflowsOK), sourceState(ChangeConfig, configOK),
	}}
	if deviceID != 0 {
		body.Sources = []Source{
			sourceState(ChangeAction, actionsOK), sourceState(ChangeConfig, configOK), sourceState(ChangeTerminal, terminalOK),
			sourceState(ChangeEdge, edgeOK),
		}
	}
	if actionsOK {
		for _, a := range executed {
			if a.Source == actions.SourceManaged {
				status := actions.StatusApproved
				if a.Status == actions.StatusRejected {
					status = actions.StatusRejected
				}
				body.Items = append(body.Items, Change{Kind: ChangeAction, At: *a.DecidedAt, Action: a.Action,
					Status: status, Subject: a.DeviceName, Actor: a.DecidedBy, ID: a.ID})
				continue
			}
			body.Items = append(body.Items, Change{Kind: ChangeAction, At: *a.FinishedAt, Action: a.Action,
				Status: a.Status, Subject: a.DeviceName, Actor: a.RequestedBy, ID: a.ID})
		}
	}
	if workflowsOK {
		for _, run := range runs {
			at := run.CreatedAt
			if run.StartedAt != nil {
				at = *run.StartedAt
			}
			body.Items = append(body.Items, Change{Kind: ChangeWorkflow, At: at, Action: run.TriggerKind,
				Status: run.Status, Subject: run.WorkflowName, Actor: run.TriggeredBy, ID: run.ID, ParentID: run.WorkflowID})
		}
	}
	if configOK {
		for _, entry := range entries {
			subject, id, postmortemID := configSubject(entry)
			body.Items = append(body.Items, Change{Kind: ChangeConfig, At: entry.At, Action: entry.Action,
				Subject: subject, Actor: entry.Actor, ID: id, PostmortemID: postmortemID})
		}
	}
	if terminalOK {
		for _, window := range windows {
			body.Items = append(body.Items, Change{Kind: ChangeTerminal, At: window.StartsAt, Action: "terminal.window",
				Status: window.Status, Subject: window.DeviceName, Actor: window.Username, ID: window.ID})
		}
	}
	if edgeOK {
		for _, e := range events {
			body.Items = append(body.Items, Change{Kind: ChangeEdge, At: e.At, Action: "edge." + e.Kind, Changed: e.Changed})
		}
	}
	for i := range body.Items {
		item := &body.Items[i]
		if !systemActor(item.Actor) {
			item.ActorName = names[item.Actor]
		}
	}
	sort.SliceStable(body.Items, func(i, j int) bool { return body.Items[i].At.After(body.Items[j].At) })
	if len(body.Items) > maxChanges {
		body.Items = body.Items[:maxChanges]
	}
	return body
}

// configSubject returns the subject name, the source id, and the postmortem id when present.
// Audit targets can contain private details, such as the address an Edge enrolled from.
func configSubject(entry auth.AuditEntry) (string, int64, int64) {
	head, rest, _ := strings.Cut(entry.Target, " ")
	cut := strings.IndexAny(head, ":/")
	if cut < 0 {
		if entry.Action == "llm.defaults.set" || entry.Action == "investigation.settings" {
			return "", 0, 0 // there is only one of these, and the action already names it
		}
		return entry.Target, 0, 0 // a bare name: a data source, a user, a cluster
	}
	kind, ref := head[:cut], head[cut+1:]
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return ref, 0, 0 // imbot_platform:feishu
	}
	var detail struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(entry.Detail, &detail) // workflows put their name there; most entries have none
	name := detail.Name
	switch kind {
	case "device": // device/1 host from 10.0.0.1
		name, _, _ = strings.Cut(rest, " ")
	case "topology_snmp_profile": // topology_snmp_profile/1 name
		name = rest
	case "topology_node": // topology_node/1 kind name
		_, name, _ = strings.Cut(rest, " ")
	case "postmortem": // postmortem:1 incident:7
		_, incident, _ := strings.Cut(rest, ":")
		incidentID, _ := strconv.ParseInt(incident, 10, 64)
		return name, incidentID, id
	}
	return name, id, 0
}

func systemActor(actor string) bool {
	switch actor {
	case "", "system", "ai", "picus-workflow", "picus-investigator":
		return true
	}
	return strings.HasPrefix(actor, "edge")
}
