package home

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/inspections"
	"picus/internal/terminal"
)

const (
	// turnedWindow is how long a rejected or expired request of mine stays on the page.
	turnedWindow = 3 * 24 * time.Hour
	// maxTodoPerKind caps each kind; Source.Total still counts all of them where the module knows.
	maxTodoPerKind = 5
)

// The kinds of thing that wait for the caller, in the order the page lists them. The first five are
// also the names of the sources (unclaimed and mine both come from "incidents").
const (
	TodoApproval   = "approval"   // a request waiting for my decision (never my own)
	TodoUnclaimed  = "unclaimed"  // a firing P1 or P2 incident nobody has taken
	TodoMine       = "mine"       // an incident I acknowledged that is not resolved yet
	TodoTerminal   = "terminal"   // a terminal window of mine that is still open
	TodoRejected   = "rejected"   // a request of mine that was rejected
	TodoExpired    = "expired"    // a request of mine that expired
	TodoInspection = "inspection" // an inspection task whose latest run failed or found failures
)

// TodoItem is one thing waiting for the caller. Which fields are set depends on Kind.
type TodoItem struct {
	Kind string `json:"kind"`
	// ID opens it: the request id (approval, rejected, expired, terminal), the incident id, or the
	// inspection task id.
	ID int64     `json:"id"`
	At time.Time `json:"at"` // created (requests), started (incidents, windows), the run's time (inspection)
	// Title is the incident title, the inspection task name; empty for requests and windows, which
	// are named by Action and Device.
	Title string `json:"title"`
	incidents.TitleTranslation
	Action   string `json:"action"`   // the catalog action id of a request ("terminal.open" for a terminal request)
	Device   string `json:"device"`   // the device a request or window is for
	Severity string `json:"severity"` // incidents
	Risk     string `json:"risk"`     // approval: low, medium, high
	// Who: the requester of an approval, the decider of a rejection (display name, else username).
	Who string `json:"who"`
	// Until is when it lapses: an approval's expiry, a terminal window's end.
	Until *time.Time `json:"until"`
	Note  string     `json:"note"`  // rejected: the decider's note
	Count int        `json:"count"` // inspection: failing checks of the latest run (0 when the run itself failed)
}

// TodoSource is Source plus how many there are in all, which can exceed the items listed.
type TodoSource struct {
	Source
	Total int `json:"total"`
}

type todoResponse struct {
	Items             []TodoItem   `json:"items"`
	Sources           []TodoSource `json:"sources"`
	ActionableTotal   int          `json:"actionable_total"`
	NotificationTotal int          `json:"notification_total"`
}

// todo answers what waits for the caller. A viewer can act on nothing, so they get empty lists and
// no source is read. For operators and admins the five sources are read at the same time, each under
// sourceTimeout, and a failed one is marked in Sources.
//
//	approvals    Actions.Awaiting
//	incidents    Incidents.Search: firing P1/P2 without assignee → unclaimed; acknowledged with
//	             assignee == user.Username → mine
//	terminal     Terminal.OpenWindows
//	requests     Actions.Turned since now-turnedWindow → rejected / expired
//	inspections  Inspections.Failing
func (m *Module) todo(w http.ResponseWriter, r *http.Request, user auth.User) {
	body := todoResponse{Items: []TodoItem{}, Sources: []TodoSource{}}
	if !user.Can("operator") {
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	var approvals, requests []actions.Request
	var unclaimed, mine []incidents.Incident
	var windows []terminal.Window
	var tasks []inspections.Task
	var approvalTotal, incidentTotal, inspectionTotal int
	var approvalsOK, incidentsOK, terminalOK, requestsOK, inspectionsOK bool
	since := time.Now().Add(-turnedWindow)
	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		approvalsOK = m.read(r.Context(), "approvals", func(ctx context.Context) error {
			var err error
			approvals, approvalTotal, err = m.deps.Actions.Awaiting(ctx, user, maxTodoPerKind)
			return err
		})
	}()
	go func() {
		defer wg.Done()
		incidentsOK = m.read(r.Context(), "incidents", func(ctx context.Context) error {
			unassigned := ""
			username := user.Username
			var unclaimedTotal, mineTotal int
			g, gctx := errgroup.WithContext(ctx)
			g.Go(func() error {
				var err error
				unclaimed, unclaimedTotal, err = m.deps.Incidents.Search(gctx, incidents.Query{
					Statuses: []string{"firing"}, Severities: []string{"P1", "P2"}, Assignee: &unassigned,
				}, maxTodoPerKind)
				return err
			})
			g.Go(func() error {
				var err error
				mine, mineTotal, err = m.deps.Incidents.Search(gctx, incidents.Query{
					Statuses: []string{"acknowledged"}, Assignee: &username,
				}, maxTodoPerKind)
				return err
			})
			if err := g.Wait(); err != nil {
				return err
			}
			incidentTotal = unclaimedTotal + mineTotal
			return nil
		})
	}()
	go func() {
		defer wg.Done()
		terminalOK = m.read(r.Context(), "terminal", func(ctx context.Context) error {
			var err error
			windows, err = m.deps.Terminal.OpenWindows(ctx, user)
			return err
		})
	}()
	go func() {
		defer wg.Done()
		requestsOK = m.read(r.Context(), "requests", func(ctx context.Context) error {
			var err error
			requests, err = m.deps.Actions.Turned(ctx, user, since, 0)
			return err
		})
	}()
	go func() {
		defer wg.Done()
		inspectionsOK = m.read(r.Context(), "inspections", func(ctx context.Context) error {
			var err error
			tasks, inspectionTotal, err = m.deps.Inspections.Failing(ctx, maxTodoPerKind)
			return err
		})
	}()
	wg.Wait()
	groups := map[string][]TodoItem{}
	if approvalsOK {
		for _, a := range approvals {
			var until *time.Time
			if !a.ExpiresAt.IsZero() {
				until = &a.ExpiresAt
			}
			groups[TodoApproval] = append(groups[TodoApproval], TodoItem{
				Kind: TodoApproval, ID: a.ID, At: a.CreatedAt, Action: a.Action, Device: a.DeviceName,
				Risk: a.Risk, Who: displayName(a.RequestedByName, a.RequestedBy), Until: until,
			})
		}
	} else {
		approvalTotal = 0
	}
	if incidentsOK {
		for kind, items := range map[string][]incidents.Incident{TodoUnclaimed: unclaimed, TodoMine: mine} {
			for _, i := range items {
				groups[kind] = append(groups[kind], TodoItem{Kind: kind, ID: i.ID, At: i.StartedAt, Title: i.Title, TitleTranslation: i.TitleTranslation, Severity: i.Severity})
			}
		}
	} else {
		incidentTotal = 0
	}
	if terminalOK {
		for _, window := range windows {
			groups[TodoTerminal] = append(groups[TodoTerminal], TodoItem{
				Kind: TodoTerminal, ID: window.ID, At: window.StartsAt, Action: "terminal.open", Device: window.DeviceName, Until: &window.ExpiresAt,
			})
		}
	}
	if requestsOK {
		for _, a := range requests {
			item := TodoItem{Kind: a.Status, ID: a.ID, At: a.CreatedAt, Action: a.Action, Device: a.DeviceName}
			if a.Status == TodoRejected {
				item.Who, item.Note = displayName(a.DecidedByName, a.DecidedBy), a.DecisionNote
			}
			groups[item.Kind] = append(groups[item.Kind], item)
		}
	}
	if inspectionsOK {
		for _, task := range tasks {
			run := task.LastRun
			at := run.CreatedAt
			if run.StartedAt != nil {
				at = *run.StartedAt
			}
			count := 0
			if run.Status == "done" {
				count = run.Counts.Fail
			}
			groups[TodoInspection] = append(groups[TodoInspection], TodoItem{
				Kind: TodoInspection, ID: task.ID, At: at, Title: task.Name, Count: count,
			})
		}
	} else {
		inspectionTotal = 0
	}
	terminalTotal := len(groups[TodoTerminal])
	body.ActionableTotal = approvalTotal + incidentTotal + terminalTotal + inspectionTotal
	body.NotificationTotal = len(groups[TodoRejected]) + len(groups[TodoExpired])
	body.Sources = []TodoSource{
		{Source: sourceState("approvals", approvalsOK), Total: approvalTotal},
		{Source: sourceState("incidents", incidentsOK), Total: incidentTotal},
		{Source: sourceState("terminal", terminalOK), Total: terminalTotal},
		{Source: sourceState("requests", requestsOK), Total: body.NotificationTotal},
		{Source: sourceState("inspections", inspectionsOK), Total: inspectionTotal},
	}
	for _, kind := range []string{TodoApproval, TodoUnclaimed, TodoMine, TodoTerminal, TodoRejected, TodoExpired, TodoInspection} {
		items := groups[kind]
		sort.SliceStable(items, func(i, j int) bool {
			if kind == TodoApproval {
				return items[i].At.Before(items[j].At)
			}
			return items[i].At.After(items[j].At)
		})
		if len(items) > maxTodoPerKind {
			items = items[:maxTodoPerKind]
		}
		body.Items = append(body.Items, items...)
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func sourceState(name string, ok bool) Source {
	state := StateOK
	if !ok {
		state = StateError
	}
	return Source{Name: name, State: state}
}

func displayName(name, username string) string {
	if name != "" {
		return name
	}
	return username
}
