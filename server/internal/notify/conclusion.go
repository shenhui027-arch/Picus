package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/config"
	"picus/internal/investigate"
)

// Conclusion queues the conclusion of an automatic investigation to every enabled channel, in the
// transaction that stored it, when notifications.mode is conclusions_only: people then hear of alerts
// from their own Alertmanager receivers and of what Picus found from Picus. In full mode the alert's
// card already links the analysis, so nothing is sent.
func (s *Service) Conclusion(ctx context.Context, tx pgx.Tx, c investigate.Concluded) error {
	if s.cfg.Notifications.Mode != config.NotifyConclusionsOnly {
		return nil
	}
	var title, severity, service, groupKey string
	err := tx.QueryRow(ctx, `SELECT id, title, severity, service, group_key FROM incidents WHERE id = $1`, c.IncidentID).
		Scan(&c.IncidentID, &title, &severity, &service, &groupKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read incident for conclusion: %w", err)
	}
	msg := buildConclusion(c, title, severity, service, groupKey, s.cfg.Server.PublicURL)
	return s.enqueue(ctx, tx, &c.IncidentID, msg)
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
	case c.NoFault != "":
		conclusion, msg.Color = "未发现故障："+c.NoFault, "green"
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
