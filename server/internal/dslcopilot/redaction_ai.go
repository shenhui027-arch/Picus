package dslcopilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/catalog"
	"picus/internal/llm"
	"picus/internal/redact"
)

const (
	maxRedactionInputBytes = 64 << 10
	maxRedactionSamples    = 100
	redactionRunTimeout    = 3 * time.Second
)

// TestRedactionRequest specifies a Go RE2 candidate pattern and positive/negative regression samples.
type TestRedactionRequest struct {
	Name            string   `json:"name,omitempty"`
	Pattern         string   `json:"pattern"`
	PositiveSamples []string `json:"positive_samples"`
	NegativeSamples []string `json:"negative_samples"`
	IncludeBuiltin  bool     `json:"include_builtin,omitempty"`
}

// RedactionSpan locates one matched secret slice in the original sample string.
type RedactionSpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

// PositiveSampleResult reports whether a sample containing a secret was properly matched and masked.
type PositiveSampleResult struct {
	Input   string          `json:"input"`
	Output  string          `json:"output"`
	Matched bool            `json:"matched"`
	Hits    int             `json:"hits"`
	Spans   []RedactionSpan `json:"spans"`
}

// NegativeSampleResult reports whether a benign sample suffered a false-positive redaction.
type NegativeSampleResult struct {
	Input         string          `json:"input"`
	Output        string          `json:"output"`
	FalsePositive bool            `json:"false_positive"`
	Hits          int             `json:"hits"`
	Spans         []RedactionSpan `json:"spans"`
}

// TestRedactionResponse summarizes compilation, safety checks, and sample regression results.
type TestRedactionResponse struct {
	Valid           bool                   `json:"valid"`
	Error           string                 `json:"error,omitempty"`
	Warnings        []string               `json:"warnings"`
	PositivePassed  int                    `json:"positive_passed"`
	PositiveTotal   int                    `json:"positive_total"`
	NegativePassed  int                    `json:"negative_passed"`
	NegativeTotal   int                    `json:"negative_total"`
	ReadyToSave     bool                   `json:"ready_to_save"`
	PositiveResults []PositiveSampleResult `json:"positive_results"`
	NegativeResults []NegativeSampleResult `json:"negative_results"`
}

// DraftRedactionRequest asks the LLM to synthesize a Go RE2 redaction rule from samples and intent.
type DraftRedactionRequest struct {
	Prompt          string   `json:"prompt"`
	PositiveSamples []string `json:"positive_samples"`
	NegativeSamples []string `json:"negative_samples,omitempty"`
	Language        string   `json:"language,omitempty"`
}

// DraftRedactionResponse returns the candidate rule and its immediate regression test result.
type DraftRedactionResponse struct {
	Name        string                 `json:"name"`
	Pattern     string                 `json:"pattern"`
	Explanation string                 `json:"explanation"`
	TestResult  *TestRedactionResponse `json:"test_result"`
	Issues      []string               `json:"issues"`
}

var benignSafetyProbes = []struct {
	label string
	text  string
}{
	{"normal_log", "level=info msg=\"order processed successfully\" status=200 latency_ms=14"},
	{"trace_id", "trace_id=4bf92f3577b34da6a3ce929d0e0e4736 span_id=00f067aa0ba902b7"},
	{"uuid", "request_id=550e8400-e29b-41d4-a716-446655440000"},
	{"version", "service=checkout version=v1.24.3-rc1 build=20261225"},
}

var pcreBackrefPattern = regexp.MustCompile(`\\[1-9]`)

func checkRedactionInput(text string, positives, negatives []string) error {
	if len(positives) > maxRedactionSamples || len(negatives) > maxRedactionSamples {
		return invalidInput("dslcopilot.too_many_samples", "正例或负例样例数均不能超过 100 条")
	}
	totalBytes := len(text)
	for _, sample := range positives {
		totalBytes += len(sample)
	}
	for _, sample := range negatives {
		totalBytes += len(sample)
	}
	if totalBytes > maxRedactionInputBytes {
		return invalidInput("dslcopilot.input_too_large", "输入与样例总大小不能超过 64 KiB")
	}
	return nil
}

// TestRedaction validates a Go RE2 redaction pattern and tests it against positive and negative samples
// within bounded input size and execution timeout. Never modifies active redaction rules.
func (s *Service) TestRedaction(ctx context.Context, req TestRedactionRequest) (TestRedactionResponse, error) {
	if err := checkRedactionInput(req.Pattern, req.PositiveSamples, req.NegativeSamples); err != nil {
		return TestRedactionResponse{}, err
	}

	res := TestRedactionResponse{
		Warnings:        []string{},
		PositiveTotal:   len(req.PositiveSamples),
		NegativeTotal:   len(req.NegativeSamples),
		PositiveResults: make([]PositiveSampleResult, 0, len(req.PositiveSamples)),
		NegativeResults: make([]NegativeSampleResult, 0, len(req.NegativeSamples)),
	}

	pattern := strings.TrimSpace(req.Pattern)
	if pattern == "" {
		res.Error = "正则表达式不能为空"
		return res, nil
	}

	re, err := regexp.Compile(pattern)
	if err != nil {
		res.Error = formatRE2CompileError(pattern, err)
		return res, nil
	}

	if degenerateErr, probeWarnings := checkPatternSafety(re); degenerateErr != "" {
		res.Error = degenerateErr
		res.Warnings = append(res.Warnings, degenerateErr)
		res.Warnings = append(res.Warnings, probeWarnings...)
		return res, nil
	} else if len(probeWarnings) > 0 {
		res.Warnings = append(res.Warnings, probeWarnings...)
	}

	ruleName := strings.TrimSpace(req.Name)
	if ruleName == "" {
		ruleName = "candidate_rule"
	}
	cfg := redact.Config{Patterns: []string{pattern}, Names: []string{ruleName}}
	candidate, err := redact.New(cfg)
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	redactor := candidate
	if req.IncludeBuiltin {
		cfg.Builtin = true
		redactor, err = redact.New(cfg)
		if err != nil {
			res.Error = err.Error()
			return res, nil
		}
	}

	raw, err := catalog.RunTry(redactionRunTimeout, func() (any, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out := res
		out.Valid = true
		targetGroups := patternSecretGroups(re)

		for _, sample := range req.PositiveSamples {
			// Only the candidate can prove a positive sample. Preserve the
			// combined output for the site's save-time regression check.
			masked, hits := candidate.Redact(sample)
			if req.IncludeBuiltin {
				masked, _ = redactor.Redact(sample)
			}
			matched := hits > 0
			spans := []RedactionSpan{}
			if matched {
				spans = extractRegexSpans(re, sample, targetGroups)
				out.PositivePassed++
			}
			out.PositiveResults = append(out.PositiveResults, PositiveSampleResult{
				Input:   sample,
				Output:  masked,
				Matched: matched,
				Hits:    hits,
				Spans:   spans,
			})
		}

		for _, sample := range req.NegativeSamples {
			masked, hits := redactor.Redact(sample)
			spans := extractRegexSpans(re, sample, targetGroups)
			if hits == 0 && len(spans) > 0 && !req.IncludeBuiltin {
				spans = []RedactionSpan{}
			}
			fp := hits > 0
			if !fp {
				out.NegativePassed++
			}
			out.NegativeResults = append(out.NegativeResults, NegativeSampleResult{
				Input:         sample,
				Output:        masked,
				FalsePositive: fp,
				Hits:          hits,
				Spans:         spans,
			})
		}

		out.ReadyToSave = out.Valid &&
			len(out.Warnings) == 0 &&
			out.PositiveTotal > 0 &&
			out.PositivePassed == out.PositiveTotal &&
			out.NegativePassed == out.NegativeTotal
		return out, nil
	})
	if err != nil {
		if err == catalog.ErrTryTimeout {
			res.Error = "脱敏正则试运行超时（超过 3 秒），请简化表达式"
			return res, nil
		}
		if ctx.Err() != nil {
			return TestRedactionResponse{}, ctx.Err()
		}
		return TestRedactionResponse{}, errors.New("脱敏正则试运行异常")
	}
	return raw.(TestRedactionResponse), nil
}

func formatRE2CompileError(pattern string, err error) string {
	if strings.Contains(pattern, "(?=") || strings.Contains(pattern, "(?!") ||
		strings.Contains(pattern, "(?<=") || strings.Contains(pattern, "(?<!") {
		return fmt.Sprintf("Go RE2 不支持零宽断言（lookahead/lookbehind，如 (?=...), (?<=...)），请改用捕获组 (?P<s>...) 或前缀分组：%v", err)
	}
	if pcreBackrefPattern.MatchString(pattern) {
		return fmt.Sprintf("Go RE2 不支持反向引用（\\1..\\9）：%v", err)
	}
	return fmt.Sprintf("Go RE2 正则编译失败：%v", err)
}

func checkPatternSafety(re *regexp.Regexp) (degenerateErr string, warnings []string) {
	if re.MatchString("") {
		return "安全拦截：该正则可匹配空字符串（例如 .* 或全可选模式），会导致异常替换，已拒绝", nil
	}
	matchedProbes := 0
	for _, probe := range benignSafetyProbes {
		if re.MatchString(probe.text) {
			matchedProbes++
			warnings = append(warnings, fmt.Sprintf("误伤风险：正则命中了常见安全样本 %s（%q）", probe.label, probe.text))
		}
	}
	if matchedProbes == len(benignSafetyProbes) {
		return "安全拦截：该正则过于宽泛，命中了所有常规日志/trace_id/UUID/版本号探针，禁止保存", warnings
	}
	return "", warnings
}

func patternSecretGroups(re *regexp.Regexp) []int {
	var groups []int
	for idx, name := range re.SubexpNames() {
		if name == "s" {
			groups = append(groups, idx)
		}
	}
	if len(groups) == 0 && re.NumSubexp() > 0 {
		groups = []int{1}
	}
	return groups
}

func extractRegexSpans(re *regexp.Regexp, text string, secretGroups []int) []RedactionSpan {
	matches := re.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return []RedactionSpan{}
	}
	spans := make([]RedactionSpan, 0, len(matches))
	for _, m := range matches {
		if len(secretGroups) == 0 {
			if m[0] >= 0 && m[1] > m[0] {
				spans = append(spans, RedactionSpan{Start: m[0], End: m[1], Text: text[m[0]:m[1]]})
			}
			continue
		}
		for _, g := range secretGroups {
			if 2*g+1 < len(m) && m[2*g] >= 0 && m[2*g+1] > m[2*g] {
				start, end := m[2*g], m[2*g+1]
				spans = append(spans, RedactionSpan{Start: start, End: end, Text: text[start:end]})
			}
		}
	}
	return spans
}

type llmRedactionDraft struct {
	Name        string `json:"name"`
	Pattern     string `json:"pattern"`
	Explanation string `json:"explanation"`
}

// DraftRedaction generates a candidate Go RE2 redaction pattern using the default LLM,
// verifies it immediately against all provided positive and negative samples, and performs
// 1 targeted repair pass if any sample fails or compilation fails.
func (s *Service) DraftRedaction(ctx context.Context, req DraftRedactionRequest) (DraftRedactionResponse, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return DraftRedactionResponse{}, invalidInput("dslcopilot.prompt_required", "请提供脱敏规则需求描述 prompt")
	}
	if len(req.PositiveSamples) == 0 {
		return DraftRedactionResponse{}, invalidInput("dslcopilot.positive_samples_required", "请至少提供 1 条需要脱敏的正例样本 positive_samples")
	}
	if err := checkRedactionInput(prompt, req.PositiveSamples, req.NegativeSamples); err != nil {
		return DraftRedactionResponse{}, err
	}

	systemPrompt := buildRedactionDraftSystemPrompt(normalizeLanguage(req.Language))
	// Site rules can disable built-ins. Apply both to the free-form requirement.
	builtin, err := redact.New(redact.Config{Builtin: true})
	if err != nil {
		return DraftRedactionResponse{}, err
	}
	prompt, _ = builtin.Redact(prompt)
	prompt = redact.EvidenceText(prompt)
	userPrompt := buildRedactionDraftUserPrompt(prompt, req.PositiveSamples, req.NegativeSamples)
	messages := []llm.Message{{Role: llm.RoleUser, Text: userPrompt}}

	rawText, err := s.callModel(ctx, systemPrompt, messages, 1200)
	if err != nil {
		if errors.Is(err, llm.ErrNoModel) {
			return DraftRedactionResponse{}, llm.ErrNoModel
		}
		if ctx.Err() != nil {
			return DraftRedactionResponse{}, ctx.Err()
		}
		// Provider diagnostics can echo the request and are logged by the HTTP layer.
		return DraftRedactionResponse{}, fmt.Errorf("redaction draft model call failed: %s", llm.Classify(err).Kind)
	}

	draft, parseErr := parseRedactionDraft(rawText)
	var testRes *TestRedactionResponse
	var repairReason string

	if parseErr != nil {
		repairReason = "Invalid JSON or missing pattern."
	} else {
		tested, testErr := s.TestRedaction(ctx, TestRedactionRequest{
			Name:            draft.Name,
			Pattern:         draft.Pattern,
			PositiveSamples: req.PositiveSamples,
			NegativeSamples: req.NegativeSamples,
		})
		if testErr != nil {
			return DraftRedactionResponse{}, testErr
		}
		testRes = &tested
		repairReason = redactionFailureFeedback(tested)
	}

	if repairReason != "" {
		repairMsg := fmt.Sprintf(
			"Your previous Go RE2 pattern failed verification:\n%s\n\nPlease output a fixed JSON object {\"name\",\"pattern\",\"explanation\"} using valid Go RE2 syntax (NO lookahead/lookbehind) that matches ALL positive samples and ZERO negative samples.",
			repairReason,
		)
		// Never replay untrusted provider text or local sample previews.
		messages = []llm.Message{{Role: llm.RoleUser, Text: userPrompt + "\n\n" + repairMsg}}
		if repairedText, repairErr := s.callModel(ctx, systemPrompt, messages, 1200); repairErr == nil {
			if repaired, pErr := parseRedactionDraft(repairedText); pErr == nil {
				draft = repaired
				parseErr = nil
				tested, tErr := s.TestRedaction(ctx, TestRedactionRequest{
					Name:            draft.Name,
					Pattern:         draft.Pattern,
					PositiveSamples: req.PositiveSamples,
					NegativeSamples: req.NegativeSamples,
				})
				if tErr != nil {
					return DraftRedactionResponse{}, tErr
				}
				testRes = &tested
			} else {
				parseErr = pErr
			}
		}
	}

	issues := []string{}
	if parseErr != nil {
		issues = append(issues, parseErr.Error())
	}
	if testRes != nil {
		if testRes.Error != "" {
			issues = append(issues, testRes.Error)
		}
		if testRes.PositivePassed < testRes.PositiveTotal {
			issues = append(issues, fmt.Sprintf("仍有 %d 条正例样本未命中", testRes.PositiveTotal-testRes.PositivePassed))
		}
		if testRes.NegativePassed < testRes.NegativeTotal {
			issues = append(issues, fmt.Sprintf("仍有 %d 条负例样本存在误杀", testRes.NegativeTotal-testRes.NegativePassed))
		}
	}

	return DraftRedactionResponse{
		Name:        draft.Name,
		Pattern:     draft.Pattern,
		Explanation: draft.Explanation,
		TestResult:  testRes,
		Issues:      issues,
	}, nil
}

func parseRedactionDraft(raw string) (llmRedactionDraft, error) {
	body, err := extractJSONObject(raw)
	if err != nil {
		return llmRedactionDraft{}, err
	}
	var d llmRedactionDraft
	if err := json.Unmarshal(body, &d); err != nil {
		return llmRedactionDraft{}, fmt.Errorf("JSON 解码失败：%w", err)
	}
	d.Name = strings.TrimSpace(d.Name)
	d.Pattern = strings.TrimSpace(d.Pattern)
	if d.Name == "" {
		d.Name = "custom_redaction_rule"
	}
	if d.Pattern == "" {
		return llmRedactionDraft{}, fmt.Errorf("pattern 不能为空")
	}
	return d, nil
}

func redactionFailureFeedback(res TestRedactionResponse) string {
	var parts []string
	if !res.Valid {
		return "Pattern failed Go RE2 compilation or safety checks."
	}
	if len(res.Warnings) != 0 {
		parts = append(parts, "Pattern also matched benign safety probes.")
	}
	for i, p := range res.PositiveResults {
		if !p.Matched {
			parts = append(parts, fmt.Sprintf("Missed positive sample %d.", i+1))
		}
	}
	for i, n := range res.NegativeResults {
		if n.FalsePositive {
			parts = append(parts, fmt.Sprintf("False-positive on negative sample %d.", i+1))
		}
	}
	return strings.Join(parts, "\n")
}

func buildRedactionDraftSystemPrompt(lang string) string {
	langNote := "Write explanation in Simplified Chinese (zh-CN)."
	if lang == "en" {
		langNote = "Write explanation in English."
	} else if lang == "zh-TW" {
		langNote = "Write explanation in Traditional Chinese (zh-TW)."
	}
	return strings.Join([]string{
		"You are Picus Redaction Regex Compiler. Return ONLY a single valid JSON object.",
		langNote,
		`Output schema: {"name":"snake_case_name","pattern":"go_re2_regex","explanation":"..."}`,
		"STRICT Go RE2 rules:",
		"- Samples are synthetic shapes: A/a/0 stand for uppercase/lowercase/digit and ? for other characters. Infer character classes and lengths, never match these placeholders literally. Use the requirement for literal keys or prefixes.",
		"- NEVER use PCRE lookahead (?=...), negative lookahead (?!...), lookbehind (?<=...), (?<!...), or backreferences (\\1).",
		"- To preserve a key prefix while masking only the secret value, put the secret inside a named capture group (?P<s>...) or the first capturing group (...). Picus replaces only the (?P<s>...) group (or group 1) with [REDACTED].",
		"- Never produce degenerate patterns like .*, .+, \\w+, or patterns matching empty string, UUIDs, trace_ids, or normal version strings.",
	}, "\n")
}

// The rule being drafted may be the site's first means of recognizing a secret.
// Expose character classes and separators only, even if no active rule matched.
func redactionSampleShape(sample string) string {
	shape := strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return 'A'
		case r >= 'a' && r <= 'z':
			return 'a'
		case r >= '0' && r <= '9':
			return '0'
		case strings.ContainsRune(" \t\n_-.=:/@,{}[]()\"'+", r):
			return r
		default:
			return '?'
		}
	}, sample)
	if shape == sample {
		return fmt.Sprintf("<%d characters>", utf8.RuneCountInString(sample))
	}
	return shape
}

var (
	redactionIntentTerm   = regexp.MustCompile(`[A-Za-z0-9_-]+[=:]?|[\p{L}\p{N}]+`)
	redactionFormatAnchor = regexp.MustCompile(`^[A-Za-z]+(?:[_-][A-Za-z]+)*[=:_-]$`)
)

func buildRedactionDraftUserPrompt(prompt string, positives, negatives []string) string {
	// Users also paste samples or individual values into the requirement. Keep
	// explicit format anchors (e.g. phone= or CORP-) but strip overlapping data.
	var originals, fragments []string
	for _, group := range [][]string{positives, negatives} {
		for _, sample := range group {
			if sample == "" {
				continue
			}
			originals = append(originals, sample, redact.Placeholder)
			for _, part := range strings.FieldsFunc(sample, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsNumber(r)
			}) {
				fragments = append(fragments, part, redact.Placeholder)
			}
		}
	}
	prompt = strings.NewReplacer(originals...).Replace(prompt)
	values := strings.NewReplacer(fragments...)
	samples := strings.Join(positives, "\n") + "\n" + strings.Join(negatives, "\n")
	prompt = redactionIntentTerm.ReplaceAllStringFunc(prompt, func(term string) string {
		if before, after, found := strings.Cut(samples, term); found {
			// A value ending in '=' (for example base64) isn't a field name.
			boundaries := " \t\r\n,{\"'"
			if strings.HasSuffix(term, "-") || strings.HasSuffix(term, "_") {
				boundaries += "=:"
			}
			if redactionFormatAnchor.MatchString(term) && after != "" && strings.IndexByte("= \t\r\n", after[0]) < 0 &&
				(before == "" || strings.IndexByte(boundaries, before[len(before)-1]) >= 0) {
				return term
			}
			return redact.Placeholder
		}
		return values.Replace(term)
	})
	var b strings.Builder
	fmt.Fprintf(&b, "Requirement: %s\n\nPositive samples (MUST match and redact the secret part):\n", prompt)
	for i, p := range positives {
		fmt.Fprintf(&b, "%d. %q\n", i+1, redactionSampleShape(p))
	}
	if len(negatives) > 0 {
		b.WriteString("\nNegative samples (MUST NOT match):\n")
		for i, n := range negatives {
			fmt.Fprintf(&b, "%d. %q\n", i+1, redactionSampleShape(n))
		}
	}
	return b.String()
}
