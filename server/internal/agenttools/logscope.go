package agenttools

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"picus/internal/auth"
	"picus/internal/telemetry"
)

func (t *toolset) logEnvironment(ctx context.Context, user auth.User, w window, env string) (label string, note string, conflict bool) {
	_, labels := telemetry.ServiceScopeLabels()
	q := url.Values{}
	w.values(q)
	var lookupErr error
	var searches telemetry.LogEvidence
	for _, name := range labels {
		q.Set("label", name)
		var resp struct {
			telemetry.LogEvidence
			Items []struct {
				Values []string `json:"values"`
			} `json:"items"`
		}
		if err := t.get(ctx, user, "/api/v1/telemetry/logs/labels", q, &resp); err != nil {
			lookupErr = err
			continue
		}
		searches.Include(resp.LogEvidence)
		for _, item := range resp.Items {
			if slices.Contains(item.Values, env) {
				return name, "", false
			}
			conflict = conflict || slices.ContainsFunc(item.Values, func(value string) bool { return value != "" })
		}
	}
	if searches.Partial() {
		return "", fmt.Sprintf("日志标签没有读全，无法确认环境 %s，日志没有按环境过滤", env), conflict
	}
	if lookupErr != nil {
		return "", fmt.Sprintf("没能确认环境 %s 的 %s 标签，日志没有按环境过滤（%s）", env, strings.Join(labels, "、"), lookupErr), conflict
	}
	return "", fmt.Sprintf("日志里没有带环境 %s 的 %s 标签，日志没有按环境过滤", env, strings.Join(labels, "、")), conflict
}
