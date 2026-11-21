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
	msg.Incident.Status, msg.Incident.Description = status, description
	if cycleID != 0 {
		inc, err := incidents.CardIncident(ctx, tx, c.IncidentID, cycleID)
		if err != nil {
			return err
		}
		msg.Incident.Activity, msg.Incident.RelatedFault, msg.Incident.RunbookURL = inc.Activity, inc.RelatedFault, inc.RunbookURL
		msg.Object, msg.Rule, msg.GroupID = inc.Object, inc.Rule, inc.GroupID
	}
	if c.Object != "" {
		msg.Object = c.Object
	}
	_, err = s.enqueue(ctx, tx, &c.IncidentID, labels, msg, 0)
	return err
}

// buildConclusion words the conclusion message (Event "conclusion"; Color "green" for a root cause or
// no fault, "grey" when inconclusive). Title "【分析结论】<incident title>". Text lines, joined by a blank
// line as buildMessage does: **级别**, **服务** (when set), **结论**: the root cause, else "未发现故障：" +
// no-fault reason, else "证据不足，未能确定根因"; **对象** (when set); "[查看分析](<publicURL>/incidents/<id>?report=<report>#investigation)"
// when publicURL is set (msg.Link the same address). Incident carries id, title, severity, service,
// group key.
func buildConclusion(c investigate.Concluded, title, severity, service, groupKey, publicURL string) Message {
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
	case c.RootCause != "":
		conclusion, msg.Color = c.RootCause, "green"
		msg.Conclusion, msg.ConclusionKind = c.RootCause, "root_cause"
	case c.NoFault != "":
		conclusion, msg.Color = "未发现故障："+c.NoFault, "green"
		msg.Conclusion, msg.ConclusionKind = c.NoFault, "no_fault"
	}

	lines := []string{"**级别**：" + severity}
	if service != "" {
		lines = append(lines, "**服务**："+service)
	}
	lines = append(lines, "**结论**："+conclusion)
	if c.Object != "" {
		lines = append(lines, "**对象**："+c.Object)
	}
	if publicURL = strings.TrimRight(publicURL, "/"); publicURL != "" {
		msg.Link = fmt.Sprintf("%s/incidents/%d?report=%d#investigation", publicURL, c.IncidentID, c.ReportID)
		lines = append(lines, "[查看分析]("+msg.Link+")")
	}
	msg.Text = strings.Join(lines, "\n\n")
	return msg
}
