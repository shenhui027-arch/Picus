package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/hostrules"
)

const hostSecuritySchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "host": {"type": "string", "description": "设备名或主机名，不区分大小写精确匹配；省略时查询全部主机。"},
    "status": {"type": "string", "enum": ["open", "accepted", "ignored", "fixed", "all"], "description": "隐患的处理状态，默认 open（待处理）。"},
    "level": {"type": "string", "enum": ["critical", "high", "medium", "low"], "description": "按级别筛选，可省略。"},
    "rule": {"type": "string", "description": "按规则 ID 筛选，可省略。"},
    "category": {"type": "string", "enum": ["security", "fault", "anomaly", "malware"], "description": "按规则类别筛选，可省略。"}
  }
}`

func (t *toolset) getHostSecurity() agent.Tool {
	return tool("get_host_security", "主机", []string{"安全状态", "主机审计", "security"},
		brief("调查主机的安全、故障、异常或恶意程序隐患时用，可查看证据和修复建议。"),
		"查询主机安全规则的扫描结果，隐患按 critical、high、medium、low 从重到轻排列。"+
			"change 为 found 表示检测到了异常，new 表示基线没有这一项，changed 表示指纹与基线不同。"+
			"清点类规则在首次完整扫描时建立基线。指定主机时，coverage 给出设备扫描状态、最近扫描时间和未完整覆盖的规则。"+
			"最多返回 50 条隐患，前 20 条附证据。",
		hostSecuritySchema, t.runHostSecurity)
}

func (t *toolset) runHostSecurity(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Host     string `json:"host"`
		Status   string `json:"status"`
		Level    string `json:"level"`
		Rule     string `json:"rule"`
		Category string `json:"category"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if a.Status == "" {
		a.Status = "open"
	}
	q := url.Values{"status": {a.Status}, "limit": {"50"}}
	if a.Level != "" {
		q.Set("level", a.Level)
	}
	if a.Rule != "" {
		q.Set("rule", a.Rule)
	}
	if a.Category != "" {
		q.Set("category", a.Category)
	}
	deviceID, subject := "", "全部主机"
	if host := strings.TrimSpace(a.Host); host != "" {
		var devices struct {
			Items []deviceView `json:"items"`
		}
		if err := t.get(ctx, user, "/api/v1/devices", nil, &devices); err != nil {
			return agent.ToolResult{}, err
		}
		for _, d := range devices.Items {
			if strings.EqualFold(host, d.Name) || strings.EqualFold(host, d.Facts.Hostname) {
				deviceID, subject = strconv.FormatInt(d.ID, 10), "主机「"+d.Name+"」"
				break
			}
		}
		if deviceID == "" {
			return agent.ToolResult{}, userError("没有名为「%s」的设备", host)
		}
		q.Set("device_id", deviceID)
	}

	const base = "/api/v1/host-security"
	type ruleView struct {
		ID        string `json:"id"`
		Category  string `json:"category"`
		CoveredBy string `json:"covered_by,omitempty"`
		State     string `json:"state"`
		Detail    string `json:"detail"`
		Truncated bool   `json:"truncated,omitempty"`
	}
	matches := func(rule ruleView) bool {
		return (a.Rule == "" || rule.ID == a.Rule) && (a.Category == "" || rule.Category == a.Category)
	}
	var list struct {
		Items []map[string]json.RawMessage `json:"items"`
		Total int                          `json:"total"`
	}
	if err := t.get(ctx, user, base+"/findings", q, &list); err != nil {
		return agent.ToolResult{}, err
	}
	var catalog struct {
		Enabled bool       `json:"enabled"`
		Items   []ruleView `json:"items"`
	}
	if err := t.get(ctx, user, base+"/rules", nil, &catalog); err != nil {
		return agent.ToolResult{}, err
	}
	var selected, covered int
	for _, rule := range catalog.Items {
		if matches(rule) {
			selected++
			if rule.CoveredBy != "" {
				covered++
			}
		}
	}
	for i, item := range list.Items {
		var ruleID string
		_ = json.Unmarshal(item["rule_id"], &ruleID)
		rule, _ := hostrules.Lookup(ruleID)
		item["rule_title"], _ = json.Marshal(rule.Title)
		item["fix"], _ = json.Marshal(rule.Fix)
		for _, key := range []string{"first_seen_at", "last_seen_at", "closed_at"} {
			var at *time.Time
			if json.Unmarshal(item[key], &at) == nil && at != nil {
				item[key] = json.RawMessage(strconv.Quote(t.formatTime(*at)))
			}
		}
		if i < 20 {
			var detail struct {
				Evidence json.RawMessage `json:"evidence"`
			}
			if err := t.get(ctx, user, base+"/findings/"+string(item["id"]), nil, &detail); err != nil {
				return agent.ToolResult{}, err
			}
			item["evidence"] = detail.Evidence
		}
	}
	out := map[string]any{"items": list.Items, "total": list.Total, "truncated": list.Total > len(list.Items)}
	summary := fmt.Sprintf("%s共有 %d 条主机安全隐患", subject, list.Total)
	var coverageNote string
	switch {
	case !catalog.Enabled:
		coverageNote = "主机安全扫描已关闭"
	case selected > 0 && covered == selected:
		coverageNote = "这些规则由告警规则承担，请看告警"
	}
	var scannedAt string
	var missing []string
	if deviceID != "" {
		var d struct {
			Status    string     `json:"status"`
			Detail    string     `json:"detail"`
			ScannedAt *time.Time `json:"scanned_at"`
			Rules     []ruleView `json:"rules"`
		}
		if err := t.get(ctx, user, base+"/devices/"+deviceID, nil, &d); err != nil {
			return agent.ToolResult{}, err
		}
		var scanned any
		if d.ScannedAt != nil {
			scannedAt = t.formatTime(*d.ScannedAt)
			scanned = scannedAt
		}
		switch d.Status {
		case "ok":
			if scannedAt == "" {
				missing = append(missing, "还没有扫描过")
			}
		case "edge_outdated":
			missing = append(missing, "Edge 版本过旧，不支持主机安全扫描")
		case "offline":
			missing = append(missing, "设备离线")
		case "pending":
			missing = append(missing, "还没有扫描过")
		case "failed":
			reason := "设备扫描失败"
			if d.Detail != "" {
				reason += "（" + d.Detail + "）"
			}
			missing = append(missing, reason)
		}

		rules := []ruleView{}
		var notApplicable []string
		for _, rule := range d.Rules {
			if rule.CoveredBy != "" || !matches(rule) {
				continue
			}
			if rule.State != "ok" || rule.Truncated {
				rules = append(rules, rule)
			}
			var reason string
			switch {
			case rule.State == "disabled":
				reason = "规则已停用"
			case rule.State == "degraded":
				reason = "只完成了部分检测"
			case rule.State == "failed":
				reason = "检测失败"
			case rule.State == "not_applicable":
				reason = "这台主机不适用"
				why := rule.ID
				if rule.Detail != "" {
					why += "：" + rule.Detail
				}
				notApplicable = append(notApplicable, why)
			case rule.State == "unsupported":
				reason = "Edge 版本不支持这项检测"
			case rule.State == "pending":
				reason = "还没有扫描过"
			case rule.State == "ok" && rule.Truncated:
				reason = "条目过多，只看了一部分"
			}
			if reason != "" {
				if rule.Detail != "" {
					reason += "（" + rule.Detail + "）"
				}
				missing = append(missing, rule.ID+" "+reason)
			}
		}
		out["coverage"] = map[string]any{"status": d.Status, "detail": d.Detail, "scanned_at": scanned, "rules": rules}
		if coverageNote == "" && len(notApplicable) > 0 && len(notApplicable) == selected-covered {
			coverageNote = "这台主机不适用（" + strings.Join(notApplicable, "、") + "）"
		}
	} else {
		missing = append(missing, "本次查询未指定主机，无法确认各设备的扫描覆盖")
	}
	if coverageNote != "" {
		out["coverage_note"] = coverageNote
		if list.Total > 0 {
			return result(out, summary+"。"+coverageNote)
		}
		if t.verdicts.Off {
			return result(out, coverageNote)
		}
		return concluded(out, coverageNote, coverageNote+"。")
	}
	if len(list.Items) != 0 || t.verdicts.Off {
		return result(out, summary)
	}
	if len(missing) > 0 {
		return concluded(out, summary, subject+"未查到匹配的主机安全隐患。扫描覆盖有限，"+strings.Join(missing, "、")+"。")
	}
	empty := "没有符合筛选条件的主机安全隐患"
	if a.Status == "open" && a.Level == "" && a.Rule == "" && a.Category == "" {
		empty = "当前没有待处理的主机安全隐患"
	}
	return concluded(out, summary, subject+empty+"（最近扫描于 "+scannedAt+"）")
}
