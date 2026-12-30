package dslcopilot

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"picus/internal/llm"
)

// DraftPolicyRequest asks the LLM to draft a policy/inhibit/silence/interval candidate and simulate it.
type DraftPolicyRequest struct {
	Prompt       string `json:"prompt"`
	Kind         string `json:"kind,omitempty"`          // "auto"|"policy"|"inhibit"|"silence"|"interval"
	LookbackDays int    `json:"lookback_days,omitempty"` // 1..30, default 7
	Language     string `json:"language,omitempty"`
}

// DraftPolicyResponse returns the AI-generated candidate along with its live historical replay simulation.
type DraftPolicyResponse struct {
	Kind        string                  `json:"kind"`
	Explanation string                  `json:"explanation"`
	Candidate   json.RawMessage         `json:"candidate"`
	Simulation  *SimulatePolicyResponse `json:"simulation"`
	Issues      []string                `json:"issues"`
}

type llmPolicyDraft struct {
	Kind        string          `json:"kind"`
	Explanation string          `json:"explanation"`
	Candidate   json.RawMessage `json:"candidate"`
}

// DraftPolicy inspects current active policies, channels, and recent alert label distributions,
// calls the LLM to produce a structured candidate, and simulates it over lookback_days real alerts
// with 1 automatic repair pass if schema or regex validation fails.
func (s *Service) DraftPolicy(ctx context.Context, req DraftPolicyRequest) (DraftPolicyResponse, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return DraftPolicyResponse{}, invalidInput("dslcopilot.prompt_required", "请提供自然语言需求描述 prompt")
	}
	kindHint := strings.ToLower(strings.TrimSpace(req.Kind))
	if kindHint == "" {
		kindHint = "auto"
	}
	switch kindHint {
	case "auto", "policy", "inhibit", "silence", "interval":
	default:
		return DraftPolicyResponse{}, invalidInput("dslcopilot.invalid_kind", "kind 必须是 auto、policy、inhibit、silence 或 interval")
	}
	lookback := req.LookbackDays
	if lookback == 0 {
		lookback = defaultLookbackDays
	}
	if lookback < 1 || lookback > maxLookbackDays {
		return DraftPolicyResponse{}, invalidInput("dslcopilot.invalid_lookback", "lookback_days 必须在 1 到 30 之间")
	}

	snapshot := currentPolicySnapshot()
	s.loadReplayData(ctx, &snapshot, lookback, nil)
	if err := ctx.Err(); err != nil {
		return DraftPolicyResponse{}, err
	}
	envCtx := buildPolicyDraftContext(snapshot)
	systemPrompt := buildPolicyDraftSystemPrompt(normalizeLanguage(req.Language))
	kindConstraint := "Choose the most appropriate kind from policy, inhibit, silence, interval."
	if kindHint != "auto" {
		kindConstraint = fmt.Sprintf("You MUST output \"kind\": %q and follow the %q candidate schema strictly.", kindHint, kindHint)
	}
	userPrompt := fmt.Sprintf("Requested kind: %s (%s)\nUser intent: %s\n\nCurrent environment context (read-only):\n%s",
		kindHint, kindConstraint, prompt, envCtx)

	messages := []llm.Message{{Role: llm.RoleUser, Text: userPrompt}}
	rawText, err := s.callModel(ctx, systemPrompt, messages, 1800)
	if err != nil {
		return DraftPolicyResponse{}, err
	}

	draft, parseErr := parsePolicyDraft(rawText, kindHint)
	var sim *SimulatePolicyResponse
	var repairReason string

	if parseErr != nil {
		repairReason = parseErr.Error()
	} else {
		simRes, simErr := s.simulatePolicy(ctx, SimulatePolicyRequest{
			Kind:         draft.Kind,
			Candidate:    draft.Candidate,
			LookbackDays: lookback,
		}, snapshot)
		if simErr != nil {
			return DraftPolicyResponse{}, simErr
		}
		sim = &simRes
		if !simRes.Valid {
			repairReason = "Simulation validation failed: " + strings.Join(simRes.Issues, "; ")
		}
	}

	// One targeted auto-repair pass if the draft failed JSON/schema/regex validation.
	if repairReason != "" {
		repairMsg := fmt.Sprintf(
			"Your previous draft failed validation:\n%s\n\nPlease fix the candidate JSON and return ONLY a single valid JSON object matching the schema.",
			repairReason,
		)
		messages = append(messages,
			llm.Message{Role: llm.RoleAssistant, Text: rawText},
			llm.Message{Role: llm.RoleUser, Text: repairMsg},
		)
		repairedText, repairErr := s.callModel(ctx, systemPrompt, messages, 1800)
		if repairErr == nil {
			if repaired, pErr := parsePolicyDraft(repairedText, kindHint); pErr == nil {
				draft = repaired
				parseErr = nil
				if simRes, sErr := s.simulatePolicy(ctx, SimulatePolicyRequest{
					Kind:         draft.Kind,
					Candidate:    draft.Candidate,
					LookbackDays: lookback,
				}, snapshot); sErr != nil {
					return DraftPolicyResponse{}, sErr
				} else {
					sim = &simRes
				}
			} else {
				parseErr = pErr
			}
		}
	}

	issues := []string{}
	if parseErr != nil {
		issues = append(issues, parseErr.Error())
	}
	if sim != nil && !sim.Valid {
		issues = append(issues, sim.Issues...)
	}
	if draft.Kind == "" && kindHint != "auto" {
		draft.Kind = kindHint
	}
	if len(draft.Candidate) == 0 {
		draft.Candidate = json.RawMessage(`{}`)
	}
	// The explanation was generated before replay. Never let it override
	// missing coverage or a risk actually identified by the simulation.
	if sim == nil || !sim.Valid || !sim.Coverage.Complete || sim.RiskLevel != "low" {
		draft.Explanation = ""
	}
	return DraftPolicyResponse{
		Kind:        draft.Kind,
		Explanation: draft.Explanation,
		Candidate:   draft.Candidate,
		Simulation:  sim,
		Issues:      issues,
	}, nil
}

func parsePolicyDraft(raw, kindHint string) (llmPolicyDraft, error) {
	body, err := extractJSONObject(raw)
	if err != nil {
		return llmPolicyDraft{}, err
	}
	var draft llmPolicyDraft
	if err := json.Unmarshal(body, &draft); err != nil {
		return llmPolicyDraft{}, fmt.Errorf("JSON 解码失败：%w", err)
	}
	draft.Kind = strings.ToLower(strings.TrimSpace(draft.Kind))
	if draft.Kind == "" && kindHint != "auto" {
		draft.Kind = kindHint
	}
	switch draft.Kind {
	case "policy", "inhibit", "silence", "interval":
	default:
		return llmPolicyDraft{}, fmt.Errorf("kind %q 无效，必须是 policy、inhibit、silence 或 interval", draft.Kind)
	}
	if kindHint != "" && kindHint != "auto" && draft.Kind != kindHint {
		return llmPolicyDraft{}, fmt.Errorf("kind 不匹配：请求类型为 %q，但模型生成了 %q，请严格按 %q schema 返回", kindHint, draft.Kind, kindHint)
	}
	if len(draft.Candidate) == 0 || string(draft.Candidate) == "null" {
		return llmPolicyDraft{}, fmt.Errorf("candidate 不能为空")
	}
	return draft, nil
}

func buildPolicyDraftContext(snapshot policySnapshot) string {
	var b strings.Builder
	policies := snapshot.policies
	if policies != nil && len(policies.Entries) > 0 {
		names := make([]string, 0, len(policies.Entries))
		for _, e := range policies.Entries {
			names = append(names, e.Name)
			if len(e.MuteTimeIntervals) > 0 || len(e.ActiveTimeIntervals) > 0 {
				fmt.Fprintf(&b, "- Policy %q interval references: mute=%q, active=%q\n", e.Name, e.MuteTimeIntervals, e.ActiveTimeIntervals)
			}
		}
		fmt.Fprintf(&b, "- Active policy nodes: %s\n", strings.Join(names, ", "))
	}
	if ivs := snapshot.intervals; ivs != nil && len(ivs.Entries) > 0 {
		names := make([]string, 0, len(ivs.Entries))
		for _, e := range ivs.Entries {
			names = append(names, e.Name)
		}
		fmt.Fprintf(&b, "- Active time intervals: %s\n", strings.Join(names, ", "))
	}
	if inhibits := snapshot.inhibits; len(inhibits) > 0 {
		names := make([]string, 0, len(inhibits))
		for _, r := range inhibits {
			if r.Enabled {
				names = append(names, r.Name)
			}
		}
		fmt.Fprintf(&b, "- Enabled inhibit rules: %q\n", names)
	}
	fmt.Fprintf(&b, "- Incident notification channel scope: %s. Delivery unverified.\n", snapshot.channels.Status())
	if snapshot.channels != nil {
		names := snapshot.channels.EnabledNames()
		listed := names[:min(len(names), 50)]
		if snapshot.channels.EnabledCount > 0 {
			fmt.Fprintf(&b, "- Enabled channel names (%d/%d listed): %q\n", len(listed), snapshot.channels.EnabledCount, listed)
		}
	}

	if coverage := snapshot.coverage; coverage.HistoryAvailable {
		alerts := snapshot.recent
		alertnames := make([]string, 0)
		services := make([]string, 0)
		severities := make([]string, 0)
		for _, a := range alerts {
			if a.Alertname != "" && !slices.Contains(alertnames, a.Alertname) && len(alertnames) < 20 {
				alertnames = append(alertnames, a.Alertname)
			}
			if a.Service != "" && !slices.Contains(services, a.Service) && len(services) < 20 {
				services = append(services, a.Service)
			}
			if a.Severity != "" && !slices.Contains(severities, a.Severity) && len(severities) < 10 {
				severities = append(severities, a.Severity)
			}
		}
		fmt.Fprintf(&b, "- Historical label examples only (%s to %s, latest %d/%d real targets, lists capped): severities=%v, alertnames=%v, services=%v\n",
			coverage.WindowStart.Format(time.RFC3339Nano), coverage.WindowEnd.Format(time.RFC3339Nano),
			len(alerts), coverage.RealAlertTotal, severities, alertnames, services)
	} else {
		b.WriteString("- Historical alerts unavailable.\n")
	}
	return b.String()
}

func buildPolicyDraftSystemPrompt(lang string) string {
	langNote := "Write explanation in Simplified Chinese (zh-CN)."
	if lang == "en" {
		langNote = "Write explanation in English."
	} else if lang == "zh-TW" {
		langNote = "Write explanation in Traditional Chinese (zh-TW)."
	}
	return strings.Join([]string{
		"You are Picus Alert Policy & DSL Compiler. Generate ONLY a single valid JSON object (no prose outside JSON).",
		langNote,
		"Output schema: {\"kind\":\"policy|inhibit|silence|interval\",\"explanation\":\"...\",\"candidate\":{...}}.",
		"All regex matchers (for policy and inhibit) MUST use Go RE2 syntax (never PCRE lookahead/lookbehind).",
		"IMPORTANT: For kind=\"silence\", Picus silences ONLY support exact \"=\" and \"!=\" matchers (NEVER \"=~\", \"!~\", or is_regex:true), MUST use unique label names (no duplicate label names), and MUST include at least one \"=\" matcher.",
		"Never silence, inhibit, or drop P1/critical alerts unless the user explicitly demands it.",
		"Explain only the draft's intent. Replay runs later. Never infer safety, P1 impact, or the absence of an alert from these limited examples.",
		"Channel scope describes current configuration only. Unknown means unavailable data, empty means no channels, disabled means none enabled, conclusions_only excludes incident alerts. Never assume a wildcard fallback or claim delivery. Unreferenced intervals are replayed as hypothetical global mutes only.",
		"Candidate schemas:",
		`- policy: {"name":"slug","parent":"default","order":10,"matchers":[{"label":"severity","op":"=","value":"warning"}],"channels":["channel-name"],"continue":false,"group_by":["alertname","service"],"group_wait":"30s","group_interval":"5m","repeat_interval":"4h","mute_time_intervals":[]}`,
		`- inhibit: {"name":"slug","source":[{"label":"severity","op":"=","value":"critical"}],"target":[{"label":"severity","op":"=","value":"warning"}],"equal":["alertname","instance"],"enabled":true}`,
		`- silence: {"comment":"reason","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"}]} (ONLY exact "=" or "!=" matchers, unique label names, no regex)`,
		`- interval: {"name":"slug","location":"Asia/Shanghai","times":[{"weekdays":["sunday"],"times":[{"start_time":"02:00","end_time":"04:00"}]}]}`,
		`Builtin default root node is "default".`,
	}, "\n")
}
