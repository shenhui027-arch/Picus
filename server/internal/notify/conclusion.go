package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

func redactConclusionIncident(inc *incidentPayload, obj, rule string) (string, string) {
	if inc != nil {
		inc.Title = redactText(inc.Title)
		inc.Severity = redactText(inc.Severity)
		inc.Service = redactText(inc.Service)
		inc.Description = redactText(inc.Description)
		inc.RunbookURL = redactText(incidents.SafeLink(inc.RunbookURL))
		if inc.RelatedFault != nil {
			faultCopy := *inc.RelatedFault
			faultCopy.Title = redactText(faultCopy.Title)
			inc.RelatedFault = &faultCopy
		}
	}
	return redactText(obj), redactText(rule)
}

// Conclusion queues the result in the transaction that stored it. In full mode only email needs a
// separate message; IM alert cards already link to the analysis.
func (s *Service) Conclusion(ctx context.Context, tx pgx.Tx, c investigate.Concluded) error {
	var title, severity, service, groupKey, status, description string
	var labels map[string]string
	var cycleID int64
	err := tx.QueryRow(ctx, `SELECT id, title, severity, service, group_key, status, description, labels,
		COALESCE((SELECT id FROM incident_alert_cycles WHERE incident_id = i.id ORDER BY id DESC LIMIT 1), 0)
		FROM incidents i WHERE i.id = $1 AND ($2 OR EXISTS (
			SELECT 1 FROM notify_channels WHERE enabled AND kind = $3))`,
		c.IncidentID, s.cfg.Notifications.Mode == config.NotifyConclusionsOnly, kindEmail).
		Scan(&c.IncidentID, &title, &severity, &service, &groupKey, &status, &description, &labels, &cycleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read incident for conclusion: %w", err)
	}
	msg := buildConclusion(c, title, severity, service, groupKey, s.cfg.Server.PublicURL)
	msg.Incident.Status, msg.Incident.Description = status, redactText(description)
	if cycleID != 0 {
		inc, err := incidents.CardIncident(ctx, tx, c.IncidentID, cycleID)
		if err != nil {
			return err
		}
		msg.Incident.Activity, msg.Incident.RelatedFault, msg.Incident.RunbookURL = inc.Activity, inc.RelatedFault, inc.RunbookURL
		msg.Object, msg.Rule = redactConclusionIncident(msg.Incident, inc.Object, inc.Rule)
		msg.GroupID = inc.GroupID
	}
	if c.Object != "" {
		msg.Object = redactText(c.Object)
	}
	_, err = s.enqueue(ctx, tx, &c.IncidentID, labels, msg, 0)
	return err
}

// buildConclusion words the conclusion message, with an orange review notice for a root cause
// with waived checks, green for other root causes or no fault, and grey when inconclusive.
func buildConclusion(c investigate.Concluded, title, severity, service, groupKey, publicURL string) Message {
	title = redactText(title)
	severity = redactText(severity)
	service = redactText(service)
	rootCause := redactText(c.RootCause)
	noFault := redactText(c.NoFault)
	object := redactText(c.Object)
	msg := Message{
		Event: "conclusion",
		Title: "【分析结论】" + title,
		Color: "grey",
		Incident: &incidentPayload{
			ID: c.IncidentID, Title: title, Severity: severity, Service: service, GroupKey: groupKey,
		},
	}
	conclusion := "证据不足，未能确定根因"
	switch {
	case rootCause != "":
		conclusion, msg.Color = rootCause, "green"
		msg.Conclusion, msg.ConclusionKind = rootCause, "root_cause"
		if checks := investigate.WaivedChecks(c.SystemGaps); len(checks) > 0 {
			// Keep the notification timely by sending the caveat with the conclusion before review.
			msg.Title, msg.Color, msg.Review = "【分析结论·待人工复核】"+title, "orange", true
			for _, check := range checks {
				msg.Unverified = append(msg.Unverified, unverifiedCheck{Code: check.Code, TopObject: redactText(check.TopObject)})
			}
		}
	case noFault != "":
		conclusion, msg.Color = "未发现故障："+noFault, "green"
		msg.Conclusion, msg.ConclusionKind = noFault, "no_fault"
	}

	lines := []string{"**级别**：" + severity}
	if service != "" {
		lines = append(lines, "**服务**："+service)
	}
	lines = append(lines, "**结论**："+conclusion)
	if msg.Review {
		word := func(key string) string { return emailWords[key][0] }
		lines = append(lines, "**待人工复核**："+unverifiedText(msg.Unverified, word, func(v string) string {
			return strings.TrimSpace(redactText(v))
		}))
	}
	if object != "" {
		lines = append(lines, "**对象**："+object)
	}
	if publicURL = strings.TrimRight(publicURL, "/"); publicURL != "" {
		msg.Link = fmt.Sprintf("%s/incidents/%d?report=%d#investigation", publicURL, c.IncidentID, c.ReportID)
		lines = append(lines, "[查看分析]("+msg.Link+")")
	}
	msg.Text = strings.Join(lines, "\n\n")
	return msg
}

func unverifiedText(checks []unverifiedCheck, word, clean func(string) string) string {
	var lines []string
	seen := make(map[string]bool, len(checks))
	for _, check := range checks {
		var line string
		switch check.Code {
		case "ruled_out_uncited", "earlier_top_root_cause":
			line = word("unverified_top_any")
			if top := clean(check.TopObject); top != "" {
				line = fmt.Sprintf(word("unverified_top"), top)
			}
		default:
			line = word("unverified_other")
		}
		if !seen[line] {
			seen[line] = true
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, word("unverified_separator"))
}
