package alertrules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/common/model"

	"picus/internal/alertmanager"
	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/textutil"
)

const (
	ProposalDomainAlertRule   = "alert_rule"
	ProposalDomainAnomalyRule = "anomaly_rule"
	ProposalDomainAlertPolicy = "alert_policy"
	ProposalDomainSilence     = "silence"
	ProposalDomainRedaction   = "redaction"

	ProposalStatusPending  = "pending"
	ProposalStatusApproved = "approved"
	ProposalStatusRejected = "rejected"
	ProposalStatusApplied  = "applied"
	ProposalStatusFailed   = "failed"

	ProposalSourceMCP     = "mcp"
	ProposalSourceCopilot = "copilot"

	AuditConfigProposalCreate  = "config.proposal.create"
	AuditConfigProposalApprove = "config.proposal.approve"
	AuditConfigProposalReject  = "config.proposal.reject"
)

// ConfigProposal is one pending/reviewed/applied configuration change proposal stored in config_proposals.
// External MCP tools and AI Copilots NEVER mutate live config directly — they file a ConfigProposal
// for human approval and audited execution.
type ConfigProposal struct {
	ID         int64           `json:"id"`
	Domain     string          `json:"domain"`
	EntryKey   string          `json:"entry_key"`
	Title      string          `json:"title"`
	Summary    string          `json:"summary"`
	Payload    json.RawMessage `json:"payload"`
	Validation json.RawMessage `json:"validation"`
	Backtest   json.RawMessage `json:"backtest"`
	Status     string          `json:"status"`
	Source     string          `json:"source"`
	ProposedBy string          `json:"proposed_by"`
	ReviewedBy *string         `json:"reviewed_by"`
	ReviewedAt *time.Time      `json:"reviewed_at"`
	ReviewNote string          `json:"review_note"`
	ApplyError string          `json:"apply_error"`
	CreatedAt  time.Time       `json:"created_at"`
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
	Source     string          `json:"source,omitempty"` // "mcp" | "copilot"
	ProposedBy string          `json:"proposed_by,omitempty"`
}

var (
	errProposalInvalid    = errors.New("invalid config proposal")
	errProposalNotFound   = errors.New("config proposal not found")
	errProposalNotPending = errors.New("config proposal is not pending")
	redactionNameRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

type proposalValidationResult struct {
	Valid    bool     `json:"valid"`
	Issues   []string `json:"issues"`
	EntryKey string   `json:"entry_key,omitempty"`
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
	const cols = `id, domain, entry_key, title, summary, payload, validation, backtest,
		status, source, proposed_by, reviewed_by, reviewed_at, review_note, apply_error, created_at`
	rows, err := s.pool.Query(r.Context(),
		`SELECT `+cols+` FROM config_proposals`+where+` ORDER BY created_at DESC, id DESC LIMIT 200`, args...)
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
	if req.Source == "" {
		req.Source = ProposalSourceCopilot
	}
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
	validationJSON := req.Validation
	if len(validationJSON) == 0 || !json.Valid(validationJSON) {
		validationJSON, _ = json.Marshal(valRes)
	}
	backtestJSON := req.Backtest
	if len(backtestJSON) == 0 || !json.Valid(backtestJSON) {
		backtestJSON = json.RawMessage(`{}`)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ConfigProposal{}, err
	}
	defer tx.Rollback(ctx)

	const insertSQL = `INSERT INTO config_proposals
		(domain, entry_key, title, summary, payload, validation, backtest, status, source, proposed_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9)
		RETURNING id, domain, entry_key, title, summary, payload, validation, backtest,
			status, source, proposed_by, reviewed_by, reviewed_at, review_note, apply_error, created_at`
	p, err := scanConfigProposal(tx.QueryRow(ctx, insertSQL,
		req.Domain, entryKey, req.Title, req.Summary, []byte(req.Payload), []byte(validationJSON), []byte(backtestJSON),
		req.Source, req.ProposedBy))
	if err != nil {
		return ConfigProposal{}, err
	}
	err = auth.AuditDetailIn(ctx, tx, req.ProposedBy, AuditConfigProposalCreate,
		fmt.Sprintf("config_proposal:%d", p.ID),
		map[string]any{"domain": p.Domain, "entry_key": p.EntryKey, "title": p.Title, "source": p.Source})
	if err != nil {
		return ConfigProposal{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ConfigProposal{}, err
	}
	return p, nil
}

func (s *Service) approveProposalHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "alertrules.proposal_not_found", "配置提案不存在")
	if !ok {
		return
	}
	var body struct {
		ReviewNote string `json:"review_note"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !httpapi.ReadJSON(w, r, &body) {
			return
		}
	}
	note := strings.TrimSpace(body.ReviewNote)
	if utf8.RuneCountInString(note) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.review_note_too_long", "审批备注不超过 500 字符")
		return
	}

	ctx := r.Context()
	// Step 1: Lock proposal row, verify permission and pending state, mark as approved.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	defer tx.Rollback(ctx)

	const selectCols = `id, domain, entry_key, title, summary, payload, validation, backtest,
		status, source, proposed_by, reviewed_by, reviewed_at, review_note, apply_error, created_at`
	p, err := scanConfigProposal(tx.QueryRow(ctx, `SELECT `+selectCols+` FROM config_proposals WHERE id = $1 FOR UPDATE`, id))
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
	if p.Status != ProposalStatusPending {
		httpapi.WriteErrorCode(w, http.StatusConflict, "alertrules.proposal_not_pending", "该配置提案已处理，无法重复审批")
		return
	}
	p, err = scanConfigProposal(tx.QueryRow(ctx,
		`UPDATE config_proposals SET status = 'approved', reviewed_by = $2, reviewed_at = now(), review_note = $3
		 WHERE id = $1 RETURNING `+selectCols, id, user.Username, note))
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}

	// Step 2: Apply the approved change through CatalogEditor or SilenceCreator.
	applyErr := s.applyApprovedProposal(ctx, p, user, note)
	finalStatus := ProposalStatusApplied
	errText := ""
	if applyErr != nil {
		finalStatus = ProposalStatusFailed
		errText = textutil.ClipRunes(applyErr.Error(), 500)
	}

	// Step 3: Persist final outcome and write audit config.proposal.approve.
	tx2, err := s.pool.Begin(ctx)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	defer tx2.Rollback(ctx)

	updated, err := scanConfigProposal(tx2.QueryRow(ctx,
		`UPDATE config_proposals SET status = $2, apply_error = $3 WHERE id = $1 RETURNING `+selectCols,
		id, finalStatus, errText))
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	detail := map[string]any{
		"domain":      updated.Domain,
		"entry_key":   updated.EntryKey,
		"status":      updated.Status,
		"review_note": note,
	}
	if errText != "" {
		detail["apply_error"] = errText
	}
	if err := auth.AuditDetailIn(ctx, tx2, user.Username, AuditConfigProposalApprove, fmt.Sprintf("config_proposal:%d", id), detail); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	if err := tx2.Commit(ctx); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, updated)
}

func (s *Service) rejectProposalHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "alertrules.proposal_not_found", "配置提案不存在")
	if !ok {
		return
	}
	var body struct {
		ReviewNote string `json:"review_note"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !httpapi.ReadJSON(w, r, &body) {
			return
		}
	}
	note := strings.TrimSpace(body.ReviewNote)
	if utf8.RuneCountInString(note) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "alertrules.review_note_too_long", "拒绝说明不超过 500 字符")
		return
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	defer tx.Rollback(ctx)

	const selectCols = `id, domain, entry_key, title, summary, payload, validation, backtest,
		status, source, proposed_by, reviewed_by, reviewed_at, review_note, apply_error, created_at`
	p, err := scanConfigProposal(tx.QueryRow(ctx, `SELECT `+selectCols+` FROM config_proposals WHERE id = $1 FOR UPDATE`, id))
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
	if p.Status != ProposalStatusPending {
		httpapi.WriteErrorCode(w, http.StatusConflict, "alertrules.proposal_not_pending", "该配置提案已处理，无法重复操作")
		return
	}
	updated, err := scanConfigProposal(tx.QueryRow(ctx,
		`UPDATE config_proposals SET status = 'rejected', reviewed_by = $2, reviewed_at = now(), review_note = $3
		 WHERE id = $1 RETURNING `+selectCols, id, user.Username, note))
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	err = auth.AuditDetailIn(ctx, tx, user.Username, AuditConfigProposalReject, fmt.Sprintf("config_proposal:%d", id),
		map[string]any{"domain": updated.Domain, "entry_key": updated.EntryKey, "review_note": note})
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, updated)
}

func (s *Service) applyApprovedProposal(ctx context.Context, p ConfigProposal, user auth.User, reviewNote string) error {
	auditNote := strings.TrimSpace(reviewNote)
	if auditNote == "" {
		auditNote = fmt.Sprintf("审批通过配置提案 #%d（%s）", p.ID, p.Title)
	}
	if p.Domain == ProposalDomainSilence {
		if s.silences != nil {
			_, err := s.silences.CreateFromProposal(ctx, user, p.Payload)
			return err
		}
		// Fallback to direct Alertmanager client if available.
		if creator, ok := s.am.(interface {
			CreateSilence(context.Context, alertmanager.NewSilence) (string, error)
		}); ok {
			ns, err := buildAlertmanagerSilence(p.Payload, user)
			if err != nil {
				return err
			}
			_, err = creator.CreateSilence(ctx, ns)
			return err
		}
		return errors.New("未挂载静默执行器（SilenceCreator），无法创建静默规则")
	}

	if s.catalog == nil {
		return errors.New("未挂载目录编辑器（CatalogEditor），无法下发配置")
	}
	dir, key, value, err := catalogTargetForProposal(p)
	if err != nil {
		return err
	}
	return s.catalog.ApplyEntry(ctx, dir, key, value, user.Username, auditNote)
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

type alertRuleCatalogPayload struct {
	Name        string            `json:"name"`
	Expr        string            `json:"expr"`
	For         string            `json:"for,omitempty"`
	Severity    string            `json:"severity"`
	Labels      map[string]string `json:"labels,omitempty"`
	Summary     string            `json:"summary,omitempty"`
	Description string            `json:"description,omitempty"`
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
		Summary:     spec.Summary,
		Description: spec.Description,
		Enabled:     spec.Enabled,
	}
	if len(spec.Labels) > 0 {
		out.Labels = spec.Labels
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", nil, []string{"告警规则 payload 序列化失败：" + err.Error()}
	}
	return spec.Name, encoded, nil
}

func catalogTargetForProposal(p ConfigProposal) (dir, key string, value json.RawMessage, err error) {
	key = p.EntryKey
	value = p.Payload
	switch p.Domain {
	case ProposalDomainAlertRule:
		normKey, normVal, issues := normalizeAlertRulePayload(p.Payload)
		if len(issues) > 0 {
			return "", "", nil, fmt.Errorf("告警规则提案标准化失败：%s", strings.Join(issues, "；"))
		}
		if key == "" {
			key = normKey
		}
		return Dir, key, normVal, nil
	case ProposalDomainAnomalyRule:
		normKey, normVal, issues := normalizeAnomalyRulePayload(p.Payload)
		if len(issues) > 0 {
			return "", "", nil, fmt.Errorf("异常检测规则提案标准化失败：%s", strings.Join(issues, "；"))
		}
		if key == "" {
			key = normKey
		}
		return anomaly.RulesDir, key, normVal, nil
	case ProposalDomainRedaction:
		return "redaction", key, value, nil
	case ProposalDomainAlertPolicy:
		dir = "notification-policies"
		var meta struct {
			CatalogDir string          `json:"catalog_dir"`
			Kind       string          `json:"kind"`
			Entry      json.RawMessage `json:"entry"`
		}
		if json.Unmarshal(p.Payload, &meta) == nil {
			switch strings.ToLower(strings.TrimSpace(meta.CatalogDir)) {
			case "notification-policies", "inhibit-rules", "time-intervals":
				dir = strings.ToLower(strings.TrimSpace(meta.CatalogDir))
			default:
				switch strings.ToLower(strings.TrimSpace(meta.Kind)) {
				case "inhibit", "inhibit-rules":
					dir = "inhibit-rules"
				case "interval", "time-intervals":
					dir = "time-intervals"
				}
			}
			if len(meta.Entry) > 0 && json.Valid(meta.Entry) {
				value = meta.Entry
			}
		}
		return dir, key, value, nil
	default:
		return "", "", nil, fmt.Errorf("不支持的目录域 %q", p.Domain)
	}
}

func validateProposalPayload(domain, entryKey string, payload json.RawMessage) (string, proposalValidationResult) {
	res := proposalValidationResult{Valid: true, Issues: []string{}}
	switch domain {
	case ProposalDomainAlertRule:
		normKey, _, issues := normalizeAlertRulePayload(payload)
		if len(issues) > 0 {
			res.Valid = false
			res.Issues = issues
			return entryKey, res
		}
		if entryKey == "" {
			entryKey = normKey
		}
		res.EntryKey = entryKey
		return entryKey, res

	case ProposalDomainAnomalyRule:
		normKey, _, issues := normalizeAnomalyRulePayload(payload)
		if len(issues) > 0 {
			res.Valid = false
			res.Issues = issues
			return entryKey, res
		}
		if entryKey == "" {
			entryKey = normKey
		}
		res.EntryKey = entryKey
		return entryKey, res

	case ProposalDomainAlertPolicy:
		var obj map[string]any
		if err := json.Unmarshal(payload, &obj); err != nil || len(obj) == 0 {
			res.Valid = false
			res.Issues = append(res.Issues, "策略 payload 必须是非空 JSON 对象")
			return entryKey, res
		}
		if entryKey == "" {
			if n, ok := obj["name"].(string); ok {
				entryKey = strings.TrimSpace(n)
			} else if nested, ok := obj["entry"].(map[string]any); ok {
				if n, ok := nested["name"].(string); ok {
					entryKey = strings.TrimSpace(n)
				}
			}
		}
		if entryKey == "" {
			res.Valid = false
			res.Issues = append(res.Issues, "策略提案缺少条目名称 name")
			return entryKey, res
		}
		res.EntryKey = entryKey
		return entryKey, res

	case ProposalDomainSilence:
		if _, err := buildAlertmanagerSilence(payload, auth.User{Username: "preview"}); err != nil {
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
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = entryKey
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

func buildAlertmanagerSilence(payload json.RawMessage, actor auth.User) (alertmanager.NewSilence, error) {
	var in struct {
		Matchers []struct {
			Name    string `json:"name"`
			Value   string `json:"value"`
			IsRegex bool   `json:"is_regex"`
			IsEqual *bool  `json:"is_equal"`
		} `json:"matchers"`
		StartsAt *time.Time `json:"starts_at"`
		EndsAt   *time.Time `json:"ends_at"`
		Duration string     `json:"duration"`
		Comment  string     `json:"comment"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return alertmanager.NewSilence{}, fmt.Errorf("静默 payload 解析失败：%w", err)
	}
	if len(in.Matchers) == 0 || len(in.Matchers) > 10 {
		return alertmanager.NewSilence{}, errors.New("静默规则必须包含 1 到 10 个匹配条件")
	}
	matchers := make([]alertmanager.Matcher, 0, len(in.Matchers))
	hasEqual := false
	for _, m := range in.Matchers {
		if !model.LabelName(m.Name).IsValidLegacy() || strings.TrimSpace(m.Value) == "" {
			return alertmanager.NewSilence{}, fmt.Errorf("静默匹配条件 %q 无效", m.Name)
		}
		isEqual := true
		if m.IsEqual != nil {
			isEqual = *m.IsEqual
		}
		if m.IsRegex {
			if _, err := regexp.Compile(m.Value); err != nil {
				return alertmanager.NewSilence{}, fmt.Errorf("静默正则 %q 无效：%v", m.Value, err)
			}
		}
		hasEqual = hasEqual || isEqual
		matchers = append(matchers, alertmanager.Matcher{Name: m.Name, Value: m.Value, IsRegex: m.IsRegex, IsEqual: isEqual})
	}
	if !hasEqual {
		return alertmanager.NewSilence{}, errors.New("静默规则至少需要一个正向匹配条件")
	}
	now := time.Now().UTC()
	startsAt := now
	if in.StartsAt != nil && !in.StartsAt.IsZero() {
		startsAt = in.StartsAt.UTC()
	}
	var endsAt time.Time
	if in.EndsAt != nil && !in.EndsAt.IsZero() {
		endsAt = in.EndsAt.UTC()
	} else if dStr := strings.TrimSpace(in.Duration); dStr != "" {
		d, err := model.ParseDuration(dStr)
		if err != nil || time.Duration(d) <= 0 || time.Duration(d) > 90*24*time.Hour {
			return alertmanager.NewSilence{}, errors.New("静默 duration 无效（例如 2h、24h，最长 90 天）")
		}
		endsAt = startsAt.Add(time.Duration(d))
	} else {
		return alertmanager.NewSilence{}, errors.New("静默规则必须指定 ends_at 或 duration")
	}
	if !endsAt.After(startsAt) || endsAt.Sub(startsAt) > 90*24*time.Hour {
		return alertmanager.NewSilence{}, errors.New("静默结束时间必须晚于开始时间且不超过 90 天")
	}
	comment := strings.TrimSpace(in.Comment)
	if comment == "" {
		return alertmanager.NewSilence{}, errors.New("请填写静默说明 comment")
	}
	createdBy := actor.DisplayName
	if createdBy == "" {
		createdBy = actor.Username
	}
	return alertmanager.NewSilence{
		Matchers:  matchers,
		StartsAt:  startsAt,
		EndsAt:    endsAt,
		CreatedBy: createdBy,
		Comment:   comment,
	}, nil
}

func scanConfigProposal(row pgx.Row) (ConfigProposal, error) {
	var p ConfigProposal
	err := row.Scan(
		&p.ID, &p.Domain, &p.EntryKey, &p.Title, &p.Summary,
		&p.Payload, &p.Validation, &p.Backtest,
		&p.Status, &p.Source, &p.ProposedBy,
		&p.ReviewedBy, &p.ReviewedAt, &p.ReviewNote, &p.ApplyError, &p.CreatedAt,
	)
	if len(p.Validation) == 0 {
		p.Validation = json.RawMessage(`{}`)
	}
	if len(p.Backtest) == 0 {
		p.Backtest = json.RawMessage(`{}`)
	}
	return p, err
}
