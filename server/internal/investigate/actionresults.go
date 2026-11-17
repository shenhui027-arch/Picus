package investigate

import (
	"context"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/redact"
)

// ActionReader lists the requests an investigation filed; *actions.Module satisfies it.
type ActionReader interface {
	ForOrigin(ctx context.Context, kind string, id int64, limit int) ([]actions.Request, error)
}

// maxActionResults bounds the requests a report shows; maxActionOutput the output of each.
const (
	maxActionResults = 20
	maxActionOutput  = 2 << 10
)

// SetActionReader lets reports show what became of the actions they proposed. Call it at startup.
func (m *Module) SetActionReader(r ActionReader) { m.actionReader = r }

// withActions adds to a report the requests its investigation filed, with their outcomes, as user may
// see them: below operator without the output, as on the approvals page. A report whose requests
// cannot be read is shown without them; the failure is logged.
func (m *Module) withActions(ctx context.Context, r *Report, user auth.User) {
	if m.actionReader == nil || r == nil {
		return
	}
	items, err := m.actionReader.ForOrigin(ctx, actions.OriginInvestigation, r.ID, maxActionResults)
	if err != nil {
		m.log.Warn("read actions of investigation", "report", r.ID, "error", err)
		return
	}
	for _, item := range items {
		o := actions.OutcomeOf(item, maxActionOutput)
		// Stored output is masked already; requests from before that are masked here.
		o.Output, _ = redact.String(o.Output)
		o.ErrorText, _ = redact.String(o.ErrorText)
		if !user.Can("operator") {
			o.Output, o.OutputCut, o.ErrorText = "", false, ""
		}
		r.ActionResults = append(r.ActionResults, o)
	}
}
