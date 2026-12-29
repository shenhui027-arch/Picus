package alertrules

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"picus/internal/alertmanager"
	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/catalogedit"
	"picus/internal/httpapi"
	"picus/internal/silences"
)

const (
	ProposalDomainAlertRule   = "alert_rule"
	ProposalDomainAnomalyRule = "anomaly_rule"
	ProposalDomainAlertPolicy = "alert_policy"
	ProposalDomainSilence     = "silence"
	ProposalDomainRedaction   = "redaction"

	ProposalStatusPending   = "pending"
	ProposalStatusApproved  = "approved"
	ProposalStatusRejected  = "rejected"
	ProposalStatusApplied   = "applied"
	ProposalStatusFailed    = "failed"
	ProposalStatusUncertain = "uncertain"

	ProposalSourceMCP     = "mcp"
	ProposalSourceCopilot = "copilot"

	AuditConfigProposalCreate    = "config.proposal.create"
	AuditConfigProposalApprove   = "config.proposal.approve"
	AuditConfigProposalReject    = "config.proposal.reject"
	AuditConfigProposalClaim     = "config.proposal.claim"
	AuditConfigProposalExecute   = "config.proposal.execute"
	AuditConfigProposalReconcile = "config.proposal.reconcile"
)

// ConfigProposal is one pending/reviewed/applied configuration change proposal stored in config_proposals.
// External MCP tools and AI Copilots NEVER mutate live config directly — they file a ConfigProposal
// for human approval and audited execution.
type ConfigProposal struct {
	ID                 int64             `json:"id"`
	Domain             string            `json:"domain"`
	EntryKey           string            `json:"entry_key"`
	Title              string            `json:"title"`
	Summary            string            `json:"summary"`
	Payload            json.RawMessage   `json:"payload"`
	BaseVersion        *int              `json:"base_version,omitempty"`
	PayloadSHA256      string            `json:"payload_sha256,omitempty"`
	SubmitterEvidence  json.RawMessage   `json:"submitter_evidence,omitempty"`
	Validation         json.RawMessage   `json:"validation"`
	Backtest           json.RawMessage   `json:"backtest"`
	Status             string            `json:"status"`
	Source             string            `json:"source"`
	ProposedBy         string            `json:"proposed_by"`
	ReviewedBy         *string           `json:"reviewed_by"`
	ReviewedAt         *time.Time        `json:"reviewed_at"`
	ReviewNote         string            `json:"review_note"`
	ApplyError         string            `json:"apply_error"`
	ExecutionID        string            `json:"execution_id,omitempty"`
	ExecutionStartedAt *time.Time        `json:"execution_started_at,omitempty"`
	CanConfirmMissing  bool              `json:"can_confirm_missing,omitempty"` // Only the current reconciliation response.
	Receipt            string            `json:"receipt,omitempty"`
	Conflict           *proposalConflict `json:"conflict,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
	dependency         *catalogedit.EntryDependency
}

const proposalCols = `id, domain, entry_key, title, summary, payload, validation, backtest,
	status, source, proposed_by, reviewed_by, reviewed_at, review_note, apply_error, created_at,
	base_version, NULLIF(submitter_evidence, '{}'::jsonb), COALESCE(execution_id::text, ''),
	execution_started_at, receipt, conflict`

type proposalConflict struct {
	BaseVersion    int      `json:"base_version"`
	LatestVersion  int      `json:"latest_version"`
	ChangedFields  []string `json:"changed_fields,omitempty"`
	ReloadRequired bool     `json:"reload_required,omitempty"`
}

// ProposeConfigRequest creates a new pending ConfigProposal.
type ProposeConfigRequest struct {
	Domain     string          `json:"domain"`
	EntryKey   string          `json:"entry_key"`
	Title      string          `json:"title"`
	Summary    string          `json:"summary"`
	Payload    json.RawMessage `json:"payload"`
	Validation json.RawMessage `json:"validation,omitempty"`
	Backtest   json.RawMessage `json:"backtest,omitempty"`
	Window     string          `json:"window,omitempty"`
	Source     string          `json:"source,omitempty"` // "mcp" | "copilot"
	ProposedBy string          `json:"proposed_by,omitempty"`
}

var (
	errProposalInvalid = errors.New("invalid config proposal")
	redactionNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

type proposalStamp struct {
	Domain        string                       `json:"domain"`
	EntryKey      string                       `json:"entry_key"`
	PayloadSHA256 string                       `json:"payload_sha256"`
	BaseVersion   *int                         `json:"base_version,omitempty"`
	CheckedAt     time.Time                    `json:"checked_at"`
	Dependency    *catalogedit.EntryDependency `json:"dependency,omitempty"`
}

type proposalValidationResult struct {
	proposalStamp
	Valid      bool     `json:"valid"`
	Issues     []string `json:"issues"`
	Window     string   `json:"window,omitempty"`
	normalized json.RawMessage
}

func validProposalDomain(d string) bool {
	switch d {
	case ProposalDomainAlertRule, ProposalDomainAnomalyRule, ProposalDomainAlertPolicy, ProposalDomainSilence, ProposalDomainRedaction:
		return true
	default:
		return false
	}
}

func (s *Service) listProposalsHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if s.pool == nil {
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": []ConfigProposal{}, "total": 0, "pending_count": 0})
		return
	}
	q := r.URL.Query()
	status := strings.TrimSpace(q.Get("status"))
	domain := strings.TrimSpace(q.Get("domain"))

	var clauses []string
	var args []any
	if status != "" {
		args = append(args, status)
		clauses = append(clauses, fmt.Sprintf("status = $%d", len(args)))
	}
	if domain != "" {
		args = append(args, domain)
		clauses = append(clauses, fmt.Sprintf("domain = $%d", len(args)))
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	rows, err := s.pool.Query(r.Context(),
		`SELECT `+proposalCols+` FROM config_proposals`+where+` ORDER BY created_at DESC, id DESC LIMIT 200`, args...)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ConfigProposal, error) { return scanConfigProposal(row) })
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	if items == nil {
		items = []ConfigProposal{}
	}
	var pendingCount int
	if err := s.pool.QueryRow(r.Context(), `SELECT count(*) FROM config_proposals WHERE status = 'pending'`).Scan(&pendingCount); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"items":         items,
		"total":         len(items),
		"pending_count": pendingCount,
	})
}

func (s *Service) createProposalHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	var req ProposeConfigRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	req.Source = ProposalSourceCopilot
	req.ProposedBy = user.Username
	p, err := s.ProposeConfig(r.Context(), req)
	if errors.Is(err, errProposalInvalid) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.proposal_invalid", err.Error())
		return
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, p)
}

// ProposeConfig validates and persists a new pending config_proposals entry and writes audit config.proposal.create.
// It is shared by the HTTP API and external MCP proposal tools.
func (s *Service) ProposeConfig(ctx context.Context, req ProposeConfigRequest) (ConfigProposal, error) {
	if s.pool == nil {
		return ConfigProposal{}, errors.New("database pool not configured")
	}
	req.Domain = strings.TrimSpace(req.Domain)
	if !validProposalDomain(req.Domain) {
		return ConfigProposal{}, fmt.Errorf("%w: 不支持的提案域 %q", errProposalInvalid, req.Domain)
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || utf8.RuneCountInString(req.Title) > 120 {
		return ConfigProposal{}, fmt.Errorf("%w: title 不能为空且不超过 120 字符", errProposalInvalid)
	}
	req.Summary = strings.TrimSpace(req.Summary)
	if utf8.RuneCountInString(req.Summary) > 1000 {
		return ConfigProposal{}, fmt.Errorf("%w: summary 不超过 1000 字符", errProposalInvalid)
	}
	if len(req.Payload) == 0 || !json.Valid(req.Payload) {
		return ConfigProposal{}, fmt.Errorf("%w: payload 必须是合法 JSON", errProposalInvalid)
	}
	req.Source = strings.TrimSpace(req.Source)
	if req.Source == "" {
		req.Source = ProposalSourceMCP
	}
	if req.Source != ProposalSourceMCP && req.Source != ProposalSourceCopilot {
		return ConfigProposal{}, fmt.Errorf("%w: source 必须是 mcp 或 copilot", errProposalInvalid)
	}
	req.ProposedBy = strings.TrimSpace(req.ProposedBy)
	if req.ProposedBy == "" {
		req.ProposedBy = "system"
	}

	entryKey, valRes := validateProposalPayload(req.Domain, strings.TrimSpace(req.EntryKey), req.Payload)
	if !valRes.Valid {
		return ConfigProposal{}, fmt.Errorf("%w: %s", errProposalInvalid, strings.Join(valRes.Issues, "；"))
	}
	// Verify exactly the value that will be applied. HTTP and MCP share this
	// boundary. Never promote previously supplied reports into these fields.
	if valRes.normalized != nil {
		req.Payload = valRes.normalized
	}
	var payload json.RawMessage
	// Hash the same canonical jsonb representation the database will return,
	// including its key order and number formatting, without float conversion.
	if err := s.pool.QueryRow(ctx, `SELECT $1::jsonb`, req.Payload).Scan(&payload); err != nil {
		return ConfigProposal{}, err
	}
	valRes.Domain = req.Domain
	valRes.PayloadSHA256 = fmt.Sprintf("%x", sha256.Sum256(payload))
	if req.Domain != ProposalDomainSilence {
		dir, _, _, err := catalogTargetForProposal(ConfigProposal{Domain: req.Domain, EntryKey: entryKey, Payload: payload})
		if err != nil {
			return ConfigProposal{}, fmt.Errorf("%w: %s", errProposalInvalid, err)
		}
		version, err := catalogedit.EntryVersion(ctx, s.pool, dir, entryKey)
		if err != nil {
			return ConfigProposal{}, err
		}
		valRes.BaseVersion = &version.Version
	}
	valRes.CheckedAt = time.Now().UTC()
	var backtest any = struct{}{}
	if req.Domain == ProposalDomainAlertRule || req.Domain == ProposalDomainAnomalyRule {
		kind := "custom"
		if req.Domain == ProposalDomainAnomalyRule {
			kind = "anomaly"
			profile, err := proposalProfile(payload)
			if err != nil {
				return ConfigProposal{}, fmt.Errorf("%w: %s", errProposalInvalid, err)
			}
			valRes.Dependency = profile
		}
		bt := s.Backtest(ctx, BacktestRequest{Kind: kind, Window: req.Window, Rule: payload})
		if !bt.Valid {
			return ConfigProposal{}, fmt.Errorf("%w: %s", errProposalInvalid, strings.Join(bt.Issues, "；"))
		}
		if valRes.Dependency != nil {
			current, err := proposalProfile(payload)
			if err != nil || *current != *valRes.Dependency {
				return ConfigProposal{}, fmt.Errorf("%w: 回测期间异常检测参数已变更，请重新提交", errProposalInvalid)
			}
		}
		valRes.Window = bt.Window
		backtest = struct {
			proposalStamp
			BacktestResult
		}{valRes.proposalStamp, bt}
	}
	unverified := make(map[string]json.RawMessage)
	for name, raw := range map[string]json.RawMessage{"validation": req.Validation, "backtest": req.Backtest} {
		if json.Valid(raw) && string(raw) != "null" {
			unverified[name] = raw
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ConfigProposal{}, err
	}
	defer tx.Rollback(ctx)

	const insertSQL = `INSERT INTO config_proposals
		(domain, entry_key, title, summary, payload, validation, backtest, status, source, proposed_by,
		 base_version, submitter_evidence)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9, $10, $11)
		RETURNING ` + proposalCols
	p, err := scanConfigProposal(tx.QueryRow(ctx, insertSQL,
		req.Domain, entryKey, req.Title, req.Summary, payload, valRes, backtest,
		req.Source, req.ProposedBy, valRes.BaseVersion, unverified))
	if err != nil {
		return ConfigProposal{}, err
	}
	err = auth.AuditDetailIn(ctx, tx, req.ProposedBy, AuditConfigProposalCreate,
		fmt.Sprintf("config_proposal:%d", p.ID),
		map[string]any{"domain": p.Domain, "entry_key": p.EntryKey, "title": p.Title, "source": p.Source,
			"payload_sha256": p.PayloadSHA256, "base_version": p.BaseVersion})
	if err != nil {
		return ConfigProposal{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ConfigProposal{}, err
	}
	return p, nil
}

func (s *Service) approveProposalHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	p, ok := s.reviewProposal(w, r, user, ProposalStatusApproved)
	if !ok {
		return
	}
	// The approval and its audit have committed. Client disconnects must not
	// cancel execution or the separate transaction recording its outcome.
	updated, err := s.executeProposal(context.WithoutCancel(r.Context()), p, user.Username)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, updated)
}

func (s *Service) rejectProposalHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	if p, ok := s.reviewProposal(w, r, user, ProposalStatusRejected); ok {
		httpapi.WriteJSON(w, http.StatusOK, p)
	}
}

// Reconciliation can observe an existing receipt or record a reviewer's
// independent evidence of non-delivery. It never starts or retries a write.
func (s *Service) reconcileProposalHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "alertrules.proposal_not_found", "配置提案不存在")
	if !ok {
		return
	}
	var body struct {
		ExecutionID *string `json:"execution_id"`
		Resolution  string  `json:"resolution"`
		Note        string  `json:"note"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	body.Note = strings.TrimSpace(body.Note)
	manualFailure := body.Resolution == ProposalStatusFailed
	if body.ExecutionID == nil || (body.Resolution != "" && !manualFailure) ||
		manualFailure != (body.Note != "") || utf8.RuneCountInString(body.Note) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.proposal_reconcile_invalid", "请提供执行编号，人工确认未执行时须填写不超过 500 字的核对依据")
		return
	}
	ctx := r.Context()
	p, err := s.readProposal(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "alertrules.proposal_not_found", "配置提案不存在")
		return
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	if code, msg := authorizeProposalReview(p.Domain, user); code != "" {
		httpapi.WriteErrorCode(w, http.StatusForbidden, code, msg)
		return
	}
	if p.ExecutionID == "" && !user.Can("admin") {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "alertrules.forbidden", "旧版提案缺少执行编号，需要管理员核对")
		return
	}
	if p.ExecutionID != *body.ExecutionID || p.Status != ProposalStatusUncertain {
		httpapi.WriteErrorCode(w, http.StatusConflict, "alertrules.proposal_reconcile_stale", "该提案的执行编号或状态已变化，请刷新后核对")
		return
	}
	check, cancel := context.WithTimeout(ctx, 12*time.Second)
	out := s.checkProposalReceipt(check, p, s.silenceReceipts(check))
	cancel()
	out.resolution, out.note = body.Resolution, body.Note
	if out.status == ProposalStatusUncertain {
		// Absence alone proves nothing. Errors, conflicting markers and old
		// approvals without a verifiable identity stay open even after review.
		if out.check == "missing" && manualFailure {
			out.status = ProposalStatusFailed
			out.problem = "人工核对确认未执行，核对依据已记入审计日志"
		} else {
			out.problem, out.receipt, out.conflict = p.ApplyError, p.Receipt, p.Conflict
		}
	}
	updated, err := s.finishProposal(ctx, p, out, user.Username)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	updated.CanConfirmMissing = updated.Status == ProposalStatusUncertain && out.check == "missing" &&
		updated.ExecutionID != "" && updated.ExecutionID == p.ExecutionID
	httpapi.WriteJSON(w, http.StatusOK, updated)
}

// reviewProposal serializes both decisions. The reviewer, execution intent and
// approval audit are durable together, before a worker can issue any write.
func (s *Service) reviewProposal(w http.ResponseWriter, r *http.Request, user auth.User, decision string) (ConfigProposal, bool) {
	id, ok := httpapi.PathID(w, r, "id", "alertrules.proposal_not_found", "配置提案不存在")
	if !ok {
		return ConfigProposal{}, false
	}
	var body struct {
		ReviewNote string `json:"review_note"`
	}
	if r.Body != nil && r.ContentLength != 0 && !httpapi.ReadJSON(w, r, &body) {
		return ConfigProposal{}, false
	}
	note := strings.TrimSpace(body.ReviewNote)
	if utf8.RuneCountInString(note) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.review_note_too_long", "审批备注不超过 500 字符")
		return ConfigProposal{}, false
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return ConfigProposal{}, false
	}
	defer tx.Rollback(ctx)

	p, err := scanConfigProposal(tx.QueryRow(ctx, `SELECT `+proposalCols+` FROM config_proposals WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "alertrules.proposal_not_found", "配置提案不存在")
		return ConfigProposal{}, false
	}
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return ConfigProposal{}, false
	}
	if code, msg := authorizeProposalReview(p.Domain, user); code != "" {
		httpapi.WriteErrorCode(w, http.StatusForbidden, code, msg)
		return ConfigProposal{}, false
	}
	if p.Status != ProposalStatusPending {
		httpapi.WriteErrorCode(w, http.StatusConflict, "alertrules.proposal_not_pending", "该配置提案已处理，无法重复操作")
		return ConfigProposal{}, false
	}
	action := AuditConfigProposalReject
	if decision == ProposalStatusApproved {
		if p.PayloadSHA256 == "" {
			httpapi.WriteErrorCode(w, http.StatusConflict, "alertrules.proposal_unverified", "缺少匹配的服务端校验或版本，请驳回后重新提交")
			return ConfigProposal{}, false
		}
		action = AuditConfigProposalApprove
	}
	p, err = scanConfigProposal(tx.QueryRow(ctx,
		`UPDATE config_proposals SET status = $2, reviewed_by = $3, reviewed_at = now(), review_note = $4,
		 execution_id = CASE WHEN $2 = 'approved' THEN gen_random_uuid() END
		 WHERE id = $1 RETURNING `+proposalCols, id, decision, user.Username, note))
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return ConfigProposal{}, false
	}
	detail := map[string]any{"domain": p.Domain, "entry_key": p.EntryKey, "review_note": note, "status": decision}
	if decision == ProposalStatusApproved {
		detail["execution_id"] = p.ExecutionID
		detail["base_version"] = p.BaseVersion
		detail["payload_sha256"] = p.PayloadSHA256
	}
	if err := auth.AuditDetailIn(ctx, tx, user.Username, action, fmt.Sprintf("config_proposal:%d", id), detail); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return ConfigProposal{}, false
	}
	if err := tx.Commit(ctx); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return ConfigProposal{}, false
	}
	return p, true
}

func proposalRequiresAdmin(domain string) bool {
	switch domain {
	case ProposalDomainAlertRule, ProposalDomainAnomalyRule, ProposalDomainRedaction:
		return true
	default:
		return false
	}
}

func authorizeProposalReview(domain string, user auth.User) (code, message string) {
	if proposalRequiresAdmin(domain) && !user.Can("admin") {
		return "alertrules.forbidden", proposalAdminForbiddenMessage(domain)
	}
	if !user.Can("operator") {
		return "alertrules.forbidden", "审批或拒绝配置提案需要运维或管理员权限"
	}
	return "", ""
}

func proposalAdminForbiddenMessage(domain string) string {
	switch domain {
	case ProposalDomainAlertRule:
		return "审批或拒绝告警规则提案需要管理员权限"
	case ProposalDomainAnomalyRule:
		return "审批或拒绝异常检测规则提案需要管理员权限"
	case ProposalDomainRedaction:
		return "审批或拒绝脱敏规则提案需要管理员权限"
	default:
		return "操作该配置提案需要管理员权限"
	}
}

// A proposal is a complete, verified candidate. Omitting a normalized zero or
// empty map would inherit the site's lower layer instead of clearing it.
type alertRuleCatalogPayload struct {
	Name        string            `json:"name"`
	Expr        string            `json:"expr"`
	For         string            `json:"for"`
	Severity    string            `json:"severity"`
	Labels      map[string]string `json:"labels"`
	Summary     string            `json:"summary"`
	Description string            `json:"description"`
	Enabled     bool              `json:"enabled"`
}

func normalizeAlertRulePayload(raw json.RawMessage) (string, json.RawMessage, []string) {
	var draft customRuleDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return "", nil, []string{"告警规则 payload 解析失败：" + err.Error()}
	}
	if draft.Severity == "" {
		draft.Severity = "warning"
	}
	summary := draft.Summary
	if summary == "" && draft.Annotations != nil {
		summary = draft.Annotations["summary"]
	}
	description := draft.Description
	if description == "" && draft.Annotations != nil {
		description = draft.Annotations["description"]
	}
	spec, problem := validate(Input{
		Name:        strings.TrimSpace(draft.Name),
		Expr:        strings.TrimSpace(draft.Expr),
		For:         strings.TrimSpace(draft.For),
		Severity:    strings.TrimSpace(draft.Severity),
		Labels:      draft.Labels,
		Summary:     summary,
		Description: description,
		Enabled:     draft.Enabled,
	})
	if problem != nil {
		return "", nil, []string{problem.Message}
	}
	out := alertRuleCatalogPayload{
		Name:        spec.Name,
		Expr:        spec.Expr,
		For:         spec.For,
		Severity:    spec.Severity,
		Labels:      spec.Labels,
		Summary:     spec.Summary,
		Description: spec.Description,
		Enabled:     spec.Enabled,
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", nil, []string{"告警规则 payload 序列化失败：" + err.Error()}
	}
	return spec.Name, encoded, nil
}

// Rule payloads were normalized before verification. Never regenerate them
// from mutable defaults after the reviewer has seen the exact stored value.
func catalogTargetForProposal(p ConfigProposal) (dir, key string, value json.RawMessage, err error) {
	key = p.EntryKey
	value = p.Payload
	switch p.Domain {
	case ProposalDomainAlertRule:
		return Dir, key, value, nil
	case ProposalDomainAnomalyRule:
		return anomaly.RulesDir, key, value, nil
	case ProposalDomainRedaction:
		return "redaction", key, value, nil
	case ProposalDomainAlertPolicy:
		return policyProposalTarget(p.EntryKey, p.Payload)
	default:
		return "", "", nil, fmt.Errorf("不支持的目录域 %q", p.Domain)
	}
}

// An explicit routing hint must never silently fall back to a different
// catalog. Only the policy entry itself belongs in the strict catalog YAML.
func policyProposalTarget(key string, raw json.RawMessage) (string, string, json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) == 0 {
		return "", "", nil, errors.New("策略 payload 必须是非空 JSON 对象")
	}
	var dir, kind string
	if v, ok := fields["catalog_dir"]; ok {
		if json.Unmarshal(v, &dir) != nil {
			return "", "", nil, errors.New("策略 catalog_dir 必须为字符串")
		}
		dir = strings.ToLower(strings.TrimSpace(dir))
		switch dir {
		case "notification-policies", "inhibit-rules", "time-intervals":
		default:
			return "", "", nil, errors.New("不支持的策略 catalog_dir")
		}
		delete(fields, "catalog_dir")
	}
	if v, ok := fields["kind"]; ok {
		if json.Unmarshal(v, &kind) != nil {
			return "", "", nil, errors.New("策略 kind 必须为字符串")
		}
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "policy", "notification-policies":
			kind = "notification-policies"
		case "inhibit", "inhibit-rules":
			kind = "inhibit-rules"
		case "interval", "time-intervals":
			kind = "time-intervals"
		default:
			return "", "", nil, errors.New("不支持的策略 kind")
		}
		if dir != "" && dir != kind {
			return "", "", nil, errors.New("策略 kind 与 catalog_dir 不一致")
		}
		dir = kind
		delete(fields, "kind")
	}
	if dir == "" {
		dir = "notification-policies"
	}
	var outerName, name string
	if entry, ok := fields["entry"]; ok {
		delete(fields, "entry")
		if v, ok := fields["name"]; ok {
			if json.Unmarshal(v, &outerName) != nil {
				return "", "", nil, errors.New("策略 name 必须为字符串")
			}
			delete(fields, "name")
		}
		if len(fields) != 0 || json.Unmarshal(entry, &fields) != nil {
			return "", "", nil, errors.New("策略条目必须集中填写在 entry 对象中")
		}
	}
	if json.Unmarshal(fields["name"], &name) != nil || strings.TrimSpace(name) == "" {
		return "", "", nil, errors.New("策略提案缺少条目名称 name")
	}
	if (key != "" && key != name) || (outerName != "" && outerName != name) {
		return "", "", nil, errors.New("策略名称与提案条目键不一致")
	}
	value, err := json.Marshal(fields)
	return dir, name, value, err
}

func validateProposalPayload(domain, entryKey string, payload json.RawMessage) (string, proposalValidationResult) {
	res := proposalValidationResult{Valid: true, Issues: []string{}}
	switch domain {
	case ProposalDomainAlertRule, ProposalDomainAnomalyRule:
		normalize := normalizeAlertRulePayload
		if domain == ProposalDomainAnomalyRule {
			normalize = normalizeAnomalyRulePayload
		}
		normKey, value, issues := normalize(payload)
		if len(issues) != 0 {
			res.Valid = false
			res.Issues = issues
			return entryKey, res
		}
		if entryKey != "" && entryKey != normKey {
			res.Valid = false
			res.Issues = []string{"规则名称与提案条目键不一致"}
			return entryKey, res
		}
		res.EntryKey, res.normalized = normKey, value
		return normKey, res

	case ProposalDomainAlertPolicy:
		_, name, _, err := policyProposalTarget(entryKey, payload)
		if err != nil {
			res.Valid = false
			res.Issues = []string{err.Error()}
			return entryKey, res
		}
		res.EntryKey = name
		return name, res

	case ProposalDomainSilence:
		if _, err := buildAlertmanagerSilence(payload, "preview", time.Now().UTC()); err != nil {
			res.Valid = false
			res.Issues = append(res.Issues, err.Error())
			return entryKey, res
		}
		if entryKey == "" {
			entryKey = "silence"
		}
		res.EntryKey = entryKey
		return entryKey, res

	case ProposalDomainRedaction:
		var r struct {
			Name    string `json:"name"`
			Pattern string `json:"pattern"`
		}
		if err := json.Unmarshal(payload, &r); err != nil {
			res.Valid = false
			res.Issues = append(res.Issues, "脱敏规则 payload 解析失败："+err.Error())
			return entryKey, res
		}
		name := r.Name
		if entryKey != "" && name != entryKey {
			res.Valid = false
			res.Issues = append(res.Issues, "脱敏规则名称与提案条目键不一致")
		}
		if !redactionNameRe.MatchString(name) || name == "_settings" {
			res.Valid = false
			res.Issues = append(res.Issues, "脱敏规则 name 不合法（需字母数字下划线连字符，且不能为 _settings）")
		}
		pattern := strings.TrimSpace(r.Pattern)
		if pattern == "" {
			res.Valid = false
			res.Issues = append(res.Issues, "脱敏正则 pattern 不能为空")
		} else if compiled, err := regexp.Compile(pattern); err != nil {
			res.Valid = false
			res.Issues = append(res.Issues, "脱敏正则不符合 Go RE2 语法："+err.Error())
		} else if compiled.MatchString("") {
			res.Valid = false
			res.Issues = append(res.Issues, "脱敏正则过于宽泛（匹配空字符串），请收紧匹配模式")
		}
		entryKey = name
		res.EntryKey = entryKey
		return entryKey, res
	}
	res.Valid = false
	res.Issues = append(res.Issues, "不支持的提案域")
	return entryKey, res
}

func buildAlertmanagerSilence(payload json.RawMessage, actor string, now time.Time) (alertmanager.NewSilence, error) {
	var in struct {
		Matchers []silences.MatcherSpec `json:"matchers"`
		StartsAt string                 `json:"starts_at"`
		EndsAt   string                 `json:"ends_at"`
		Duration string                 `json:"duration"`
		Comment  string                 `json:"comment"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return alertmanager.NewSilence{}, fmt.Errorf("静默 payload 解析失败：%w", err)
	}
	matchers, err := silences.ParseMatchers(in.Matchers)
	if err != nil {
		return alertmanager.NewSilence{}, err
	}
	start, end, duration, err := silences.ParseWindow(in.StartsAt, in.EndsAt, in.Duration)
	if err != nil {
		return alertmanager.NewSilence{}, err
	}
	if end.IsZero() {
		if duration == 0 {
			return alertmanager.NewSilence{}, errors.New("静默规则必须指定 ends_at 或 duration")
		}
		end = now.Add(duration)
	}
	ns := alertmanager.NewSilence{Matchers: matchers, StartsAt: start, EndsAt: end, CreatedBy: actor, Comment: in.Comment}
	if _, err := silences.PrepareCreate(&ns, now); err != nil {
		return alertmanager.NewSilence{}, err
	}
	return ns, nil
}

func scanConfigProposal(row pgx.Row) (ConfigProposal, error) {
	var p ConfigProposal
	err := row.Scan(
		&p.ID, &p.Domain, &p.EntryKey, &p.Title, &p.Summary,
		&p.Payload, &p.Validation, &p.Backtest,
		&p.Status, &p.Source, &p.ProposedBy,
		&p.ReviewedBy, &p.ReviewedAt, &p.ReviewNote, &p.ApplyError, &p.CreatedAt,
		&p.BaseVersion, &p.SubmitterEvidence, &p.ExecutionID, &p.ExecutionStartedAt, &p.Receipt, &p.Conflict,
	)
	if err != nil {
		return ConfigProposal{}, err
	}
	// This also hides old or mismatched reports from readers before approval.
	if !p.verified() {
		p.Validation = json.RawMessage(`{}`)
		p.Backtest = json.RawMessage(`{}`)
	}
	return p, nil
}

// Bind only the effective category used by the rule, in the same typed YAML
// shape returned by the profile catalog. Other categories may change freely.
func proposalProfile(payload json.RawMessage) (*catalogedit.EntryDependency, error) {
	var rule anomaly.Rule
	if err := yaml.Unmarshal(payload, &rule); err != nil {
		return nil, err
	}
	profile, ok := anomaly.Active().Profiles[rule.Category]
	if !ok {
		return nil, fmt.Errorf("缺少异常检测类别 %s 的参数", rule.Category)
	}
	data, err := yaml.Marshal(profile)
	if err != nil {
		return nil, err
	}
	// Typed YAML matches the catalog's Effective output, including default
	// zero values for nested detect fields. Never trust a client projection.
	candidate, err := yaml.Marshal(rule)
	if err != nil {
		return nil, err
	}
	return &catalogedit.EntryDependency{
		Dir: anomaly.ProfilesDir, Key: string(rule.Category),
		SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), CandidateYAML: string(candidate),
	}, nil
}

func (p *ConfigProposal) verified() bool {
	var v proposalValidationResult
	if json.Unmarshal(p.Validation, &v) != nil || !v.Valid || v.CheckedAt.IsZero() ||
		v.Domain != p.Domain || v.EntryKey != p.EntryKey || v.PayloadSHA256 != fmt.Sprintf("%x", sha256.Sum256(p.Payload)) {
		return false
	}
	if p.Domain != ProposalDomainSilence && (p.BaseVersion == nil || v.BaseVersion == nil || *v.BaseVersion != *p.BaseVersion) {
		return false
	}
	if p.Domain == ProposalDomainAlertRule || p.Domain == ProposalDomainAnomalyRule {
		var bt proposalValidationResult
		if json.Unmarshal(p.Backtest, &bt) != nil || !bt.Valid || bt.PayloadSHA256 != v.PayloadSHA256 ||
			bt.Domain != v.Domain || bt.EntryKey != v.EntryKey || bt.BaseVersion == nil || *bt.BaseVersion != *p.BaseVersion ||
			!bt.CheckedAt.Equal(v.CheckedAt) || v.Window == "" || bt.Window != v.Window {
			return false
		}
		if p.Domain == ProposalDomainAnomalyRule {
			if v.Dependency == nil || bt.Dependency == nil || *bt.Dependency != *v.Dependency ||
				v.Dependency.Dir != anomaly.ProfilesDir || v.Dependency.Key == "" || v.Dependency.SHA256 == "" {
				return false
			}
			p.dependency = v.Dependency
		}
	}
	p.PayloadSHA256 = v.PayloadSHA256
	return true
}
