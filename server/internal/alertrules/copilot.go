package alertrules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/textutil"
)

// AIDraftRequest asks the Alert Rules AI Copilot to draft a PromQL or anomaly rule grounded in live metrics.
type AIDraftRequest struct {
	Prompt        string `json:"prompt"`
	PreferredKind string `json:"preferred_kind"` // "auto" | "custom" | "anomaly"
	Window        string `json:"window"`         // "6h" | "24h" | "7d" (default "24h")
	Language      string `json:"language"`       // optional, e.g. "zh" | "en"
}

// AIDraftResponse is the candidate rule returned by POST /api/v1/alert-rules/ai-draft.
// It is NEVER auto-saved; a human must review and confirm (or submit as a config proposal).
type AIDraftResponse struct {
	Kind              string          `json:"kind"` // "custom" | "anomaly"
	Explanation       string          `json:"explanation"`
	Recommendation    string          `json:"recommendation"`
	RecommendedMode   string          `json:"recommended_mode,omitempty"` // "shadow" | "active"
	RuleDraft         json.RawMessage `json:"rule_draft"`
	Backtest          BacktestResult  `json:"backtest"`
	DiscoveredMetrics []string        `json:"discovered_metrics"`
	Issues            []string        `json:"issues"`
}

type llmDraftPayload struct {
	Kind            string          `json:"kind"`
	Explanation     string          `json:"explanation"`
	Recommendation  string          `json:"recommendation"`
	RecommendedMode string          `json:"recommended_mode"`
	RuleDraft       json.RawMessage `json:"rule_draft"`
}

func (s *Service) aiDraftHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req AIDraftRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.prompt_required", "请填写告警需求描述")
		return
	}
	if len(req.Prompt) > 4000 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.prompt_too_long", "告警需求描述过长")
		return
	}
	if s.models == nil {
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "alertrules.model_unavailable", "未配置可用的大语言模型，请先在「设置 → 模型」配置默认对话模型")
		return
	}
	client, _, err := s.models.Default(r.Context(), llm.PurposeChat)
	if errors.Is(err, llm.ErrNoModel) {
		httpapi.WriteErrorCode(w, http.StatusServiceUnavailable, "alertrules.model_unavailable", "未配置可用的大语言模型，请先在「设置 → 模型」配置默认对话模型")
		return
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}

	res, err := s.draftRuleWithLLM(r.Context(), client, req)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadGateway, "alertrules.ai_draft_failed", "AI 生成告警规则草稿失败："+textutil.ClipRunes(err.Error(), 240))
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (s *Service) draftRuleWithLLM(ctx context.Context, client llm.Client, req AIDraftRequest) (AIDraftResponse, error) {
	preferred := strings.TrimSpace(strings.ToLower(req.PreferredKind))
	if preferred == "" {
		preferred = "auto"
	}
	winLabel, _, _, winOK := parseBacktestWindow(req.Window)
	if !winOK {
		winLabel = "24h"
	}
	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		lang = "zh"
	}

	// Ground LLM in live Prometheus metric names and labels so it never hallucinates metrics.
	discovered, _ := s.DiscoverMetrics(ctx, DiscoverMetricsRequest{
		Query:         req.Prompt,
		Limit:         30,
		IncludeLabels: true,
	})
	metricNames := make([]string, 0, len(discovered.Metrics))
	var metricContext strings.Builder
	for _, m := range discovered.Metrics {
		metricNames = append(metricNames, m.Name)
		metricContext.WriteString("- ")
		metricContext.WriteString(m.Name)
		if m.Type != "" {
			metricContext.WriteString(" (" + m.Type + ")")
		}
		if len(m.Labels) > 0 {
			keys := make([]string, 0, len(m.Labels))
			for k := range m.Labels {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if len(keys) > 8 {
				keys = keys[:8]
			}
			metricContext.WriteString(" labels=[" + strings.Join(keys, ",") + "]")
		}
		if m.Help != "" {
			metricContext.WriteString(": " + textutil.ClipRunes(m.Help, 80))
		}
		metricContext.WriteString("\n")
	}

	systemPrompt := buildDraftSystemPrompt(preferred, lang, metricContext.String(), discovered.PrometheusAvailable)
	messages := []llm.Message{
		{Role: llm.RoleUser, Text: req.Prompt},
	}

	draft, err := callDraftLLM(ctx, client, systemPrompt, messages)
	if err != nil {
		return AIDraftResponse{}, err
	}

	backtest := s.Backtest(ctx, BacktestRequest{
		Kind:   draft.Kind,
		Window: winLabel,
		Rule:   draft.RuleDraft,
	})

	// At most 1 automatic repair pass if syntax/schema validation failed.
	if !backtest.Valid && len(backtest.Issues) > 0 {
		rawDraft, _ := json.Marshal(draft)
		repairPrompt := fmt.Sprintf(
			"你刚才生成的规则草稿校验未通过，具体错误如下：\n- %s\n\n请只修复这些校验错误，保持原始监控意图不变，并严格返回合法 JSON 对象（不要包含 Markdown 代码块外多余说明）。",
			strings.Join(backtest.Issues, "\n- "),
		)
		repairMessages := []llm.Message{
			{Role: llm.RoleUser, Text: req.Prompt},
			{Role: llm.RoleAssistant, Text: string(rawDraft)},
			{Role: llm.RoleUser, Text: repairPrompt},
		}
		if repaired, rErr := callDraftLLM(ctx, client, systemPrompt, repairMessages); rErr == nil {
			repairedBT := s.Backtest(ctx, BacktestRequest{
				Kind:   repaired.Kind,
				Window: winLabel,
				Rule:   repaired.RuleDraft,
			})
			if repairedBT.Valid || len(repairedBT.Issues) < len(backtest.Issues) {
				draft = repaired
				backtest = repairedBT
			}
		}
	}

	recommendedMode := strings.TrimSpace(draft.RecommendedMode)
	if draft.Kind == "anomaly" && recommendedMode == "" {
		recommendedMode = anomaly.ModeShadow
	}
	issues := append([]string{}, backtest.Issues...)
	if issues == nil {
		issues = []string{}
	}
	return AIDraftResponse{
		Kind:              draft.Kind,
		Explanation:       draft.Explanation,
		Recommendation:    draft.Recommendation,
		RecommendedMode:   recommendedMode,
		RuleDraft:         draft.RuleDraft,
		Backtest:          backtest,
		DiscoveredMetrics: metricNames,
		Issues:            issues,
	}, nil
}

func buildDraftSystemPrompt(preferredKind, lang, metricContext string, promAvailable bool) string {
	var b strings.Builder
	b.WriteString("你是 Picus 运维监控平台的告警规则架构师。根据用户的自然语言需求，生成严格合法的告警规则 JSON 草稿。\n")
	b.WriteString("你必须只输出一个 JSON 对象（不要附加解释文字），字段结构如下：\n")
	b.WriteString(`{
  "kind": "custom" | "anomaly",
  "explanation": "清晰说明规则原理、触发条件与适用场景",
  "recommendation": "上线建议（如先用 shadow 模式观察 24h，或调整 for 时长）",
  "recommended_mode": "shadow" | "active",
  "rule_draft": { ... }
}` + "\n\n")
	b.WriteString("规则类型选择指引：\n")
	b.WriteString("- preferred_kind = " + preferredKind + "。\n")
	b.WriteString("- 当用户需要静态阈值、存活探活、0/1 状态、固定容量水位或显式 PromQL 时，选 kind=\"custom\"。\n")
	b.WriteString("  custom 的 rule_draft 结构：{name (PascalCase [A-Za-z_][A-Za-z0-9_]*), expr (PromQL), for (如 \"5m\"), severity (critical|error|warning|info), labels (对象), summary, description}。\n")
	b.WriteString("- 当用户需要动态基线、延迟突增、错误率异常、队列积压，尤其是【异常增长率 / 内存泄漏 / 连接泄漏 / 句柄持续攀升 / 单调上涨】时，选 kind=\"anomaly\"！\n")
	b.WriteString("  anomaly 的 category 可选：latency、error_rate、saturation、backlog、growth（增长率/泄漏场景必须使用 category=\"growth\"，且强烈建议 mode=\"shadow\" 先行观察）。\n")
	b.WriteString("  anomaly 的 rule_draft 结构：{name (snake_case [a-z][a-z0-9_]*), title, category, form (service|host|container|pod|process|component), family (仅 component 必填), signal (返回瞬时向量的 PromQL 字符串，禁止顶层比较运算符或 0/1 状态), by (对象标签数组如 [\"service\"] 或 [\"instance\"]), unit (seconds|ratio|bytes|number), mode (\"shadow\"|\"active\"), severity, for (1m 的整数倍如 \"5m\"), ratio (>1), absolute_min (>0 必填), baseline_window (如 \"1d\"), growth (仅 category=\"growth\" 时可填 {window, start_window, day_window, max_gap, min_rise_ratio})}。\n")
	if promAvailable && metricContext != "" {
		b.WriteString("\n当前 Prometheus 实时发现的真实指标（请优先使用以下真实存在的指标名与标签，禁止编造不存在的指标）：\n")
		b.WriteString(metricContext)
	} else {
		b.WriteString("\n当前未连接到实时 Prometheus，请使用标准 Prometheus/OpenTelemetry/node_exporter/cAdvisor 指标名并在 explanation 中提示核对指标名。\n")
	}
	if strings.HasPrefix(strings.ToLower(lang), "en") {
		b.WriteString("\n请使用英文编写 explanation、recommendation、title、summary 和 description。")
	} else {
		b.WriteString("\n请使用简洁专业的中文编写 explanation、recommendation、title、summary 和 description。")
	}
	return b.String()
}

const draftLLMMaxTokens = 4096

func callDraftLLM(ctx context.Context, client llm.Client, systemPrompt string, messages []llm.Message) (llmDraftPayload, error) {
	reqMessages := messages
	for attempt := 0; attempt < 2; attempt++ {
		cCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		resp, err := client.Chat(cCtx, llm.Request{
			System:    systemPrompt,
			Messages:  reqMessages,
			MaxTokens: draftLLMMaxTokens,
		}, nil)
		cancel()
		if err != nil {
			return llmDraftPayload{}, err
		}
		raw := extractJSONBlock(resp.Text)
		var out llmDraftPayload
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			if attempt == 0 && isTruncatedOrEmptyJSON(raw, resp.StopReason, err) {
				reqMessages = appendTruncatedJSONRetry(messages, resp.Text)
				continue
			}
			return llmDraftPayload{}, fmt.Errorf("模型未返回合法 JSON：%w", err)
		}
		out.Kind = strings.TrimSpace(strings.ToLower(out.Kind))
		if out.Kind != "custom" && out.Kind != "anomaly" {
			out.Kind = "custom"
		}
		if len(out.RuleDraft) == 0 {
			return llmDraftPayload{}, errors.New("模型返回的 rule_draft 为空")
		}
		return out, nil
	}
	return llmDraftPayload{}, errors.New("模型未返回合法 JSON")
}

func isTruncatedOrEmptyJSON(raw, stopReason string, err error) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	if stopReason == llm.StopMaxTokens {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "unexpected end of JSON input")
}

func appendTruncatedJSONRetry(messages []llm.Message, partial string) []llm.Message {
	const reminder = "你刚才的输出为空或被截断，不是完整 JSON。请只输出一个完整、紧凑的单 JSON 对象，不要包含 Markdown 代码块标记或任何多余说明。"
	retryMessages := append([]llm.Message(nil), messages...)
	if strings.TrimSpace(partial) != "" {
		retryMessages = append(retryMessages,
			llm.Message{Role: llm.RoleAssistant, Text: partial},
			llm.Message{Role: llm.RoleUser, Text: reminder},
		)
		return retryMessages
	}
	if n := len(retryMessages); n > 0 && retryMessages[n-1].Role == llm.RoleUser {
		retryMessages[n-1].Text = retryMessages[n-1].Text + "\n\n" + reminder
		return retryMessages
	}
	return append(retryMessages, llm.Message{Role: llm.RoleUser, Text: reminder})
}

func extractJSONBlock(text string) string {
	s := strings.TrimSpace(text)
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		} else {
			s = strings.TrimSpace(rest)
		}
	}
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			return s[start : end+1]
		}
		return s[start:]
	}
	return s
}
