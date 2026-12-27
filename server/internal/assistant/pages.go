package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/pages"
	"picus/internal/textutil"
)

func (m *Module) UsePages(service *pages.Service) { m.pages = service }

const conversationPublishedPages = `FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
	WHERE p.kind = 'conversation' AND p.source_type = 'conversation' AND p.source_id = $1
	  AND p.owner_id = $2 AND p.deleted_at IS NULL
	  AND EXISTS (SELECT FROM page_publications r WHERE r.page_id = p.id
	    AND r.source_type = p.source_type AND r.source_id = p.source_id AND starts_with(r.publish_key, 'publish_page:'))`

func (m *Module) pageTool(t turn, tools []agent.Tool, language, templateKey string) agent.Tool {
	readers := pageReadTools(tools)
	return agenttools.PublishPage(func(ctx context.Context, user auth.User, d pages.Draft, steps []agent.Step) (pages.Receipt, []pages.Issue, error) {
		// A report follow-up can only suggest edits. Omitting page_id must not
		// let a tool create a separate report and bypass the reader's review.
		if t.user.Selection != nil && t.user.Selection.Report != nil || slices.ContainsFunc(t.user.references, func(item selectionEvidence) bool {
			return item.Ref.Report != nil
		}) {
			return pages.Receipt{}, []pages.Issue{{At: "$", Code: "schema_invalid", Hint: "报告追问仅提供修改建议，不能新建或改写报告。请在对话中给出建议，由用户预览并确认。"}}, nil
		}
		if templateKey != "" && pages.MigrateTemplateKey(d.TemplateKey) != templateKey {
			return pages.Receipt{}, []pages.Issue{{At: "template_key", Code: "template_slot_mismatch", Hint: "use the template selected for this turn: " + templateKey}}, nil
		}
		d.TemplatePinned = templateKey != ""
		tx, err := m.pool.Begin(ctx)
		if err != nil {
			return pages.Receipt{}, nil, err
		}
		defer tx.Rollback(ctx)
		if err := lockOwned(ctx, tx, user.ID, t.conversation.ID); err != nil {
			return pages.Receipt{}, nil, err
		}
		key := fmt.Sprintf("publish_page:%d", t.assistant.ID)
		if d.PageID != 0 {
			var editable bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 `+conversationPublishedPages+` AND p.id = $3)`,
				t.conversation.ID, user.ID, d.PageID).Scan(&editable); err != nil {
				return pages.Receipt{}, nil, err
			}
			if !editable {
				return pages.Receipt{}, []pages.Issue{{At: "page_id", Code: "page_not_found", Hint: "请选择本会话中已发布且可编辑的页面"}}, nil
			}
			key = fmt.Sprintf("%s:revision:%d", key, d.PageID)
		}
		runID, _ := agent.RunID(ctx)
		p := pageRefs{db: tx, user: user, conversation: t.conversation.ID, before: t.assistant.ID, tools: readers, current: citableSteps(steps)}
		template, ok, err := pages.LoadTemplate(ctx, tx, user.ID, d.TemplateKey)
		if err != nil {
			return pages.Receipt{}, nil, err
		}
		if !ok || !template.AssistantEligible {
			return pages.Receipt{}, []pages.Issue{{At: "template_key", Code: "template_not_found", Hint: "请选择可访问的报告模板"}}, nil
		}
		out, issues, err := m.publishPage(ctx, tx, p, d, template, language, key, &runID, nil, nil)
		if err != nil || len(issues) > 0 {
			return out, issues, err
		}
		var saved pages.Receipt
		err = tx.QueryRow(ctx, `SELECT receipt FROM assistant_messages m,
			LATERAL jsonb_array_elements(m.page_receipts) AS receipts(receipt)
			WHERE m.id = $1 AND receipt @> jsonb_build_object('page_id', $2::bigint, 'version', $3::integer)`,
			t.assistant.ID, out.PageID, out.Version).Scan(&saved)
		if err == nil {
			return saved, nil, tx.Commit(ctx)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, nil, err
		}
		wire, err := json.Marshal(out)
		if err != nil {
			return out, nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE assistant_messages SET page_receipts = page_receipts || jsonb_build_array($2::jsonb)
			WHERE id = $1`, t.assistant.ID, wire); err != nil {
			return out, nil, err
		}
		return out, nil, tx.Commit(ctx)
	})
}

func (m *Module) publishPage(ctx context.Context, tx pgx.Tx, p pageRefs, d pages.Draft, template pages.PageTemplate, language, key string, runID *int64, excerpts []Message, whatIfOverrides map[whatIfTarget]map[string]float64) (pages.Receipt, []pages.Issue, error) {
	var out pages.Receipt
	var issues []pages.Issue
	refs := make([]string, 0, len(d.Refs)+len(d.Bindings))
	locations := map[string]string{}
	for i, ref := range d.Refs {
		refs = append(refs, ref)
		locations[ref] = fmt.Sprintf("refs[%d]", i)
	}
	keys := make([]string, 0, len(d.Bindings))
	for slot := range d.Bindings {
		keys = append(keys, slot)
	}
	slices.Sort(keys)
	for _, slot := range keys {
		ref := d.Bindings[slot].Ref
		refs = append(refs, ref)
		locations[ref] = "bindings." + slot
	}
	sources := map[string]pages.Source{}
	for _, ref := range refs {
		if _, loaded := sources[ref]; loaded {
			continue
		}
		source, err := p.lookup(ctx, ref)
		if err != nil {
			var issue pages.Issue
			if !errors.As(err, &issue) {
				return out, nil, err
			}
			if at := locations[ref]; at != "" {
				issue.At = at
			}
			issues = append(issues, issue)
			if len(issues) == 5 {
				break
			}
		}
		sources[ref] = source
	}
	if len(issues) > 0 {
		return out, issues, nil
	}
	// Only figures read from the selected, authorized turn can fill a Studio
	// slot. Client-supplied references have already gone through lookup above.
	var figures pages.Document
	if len(p.panels) > 0 {
		if issue := p.appendFiguresWithOptions(&figures, sources, language, whatIfOverrides); issue != nil {
			return out, []pages.Issue{*issue}, nil
		}
		if pages.IsCustomTemplate(template.Key) {
			if d.Bindings == nil {
				d.Bindings = make(map[string]pages.TemplateBinding)
			}
			bindStudioFigures(template, d.Bindings, figures.Blocks)
		}
	}
	templateKey, doc, bindings, dropped, warnings, issues := pages.ExpandTemplateDraft(template, d, sources, runID == nil)
	if len(issues) > 0 {
		return out, issues, nil
	}
	if runID != nil {
		key = pagePublicationKey(key, templateKey, bindings, pages.References(doc))
	}
	if templateKey != template.Key {
		template, _ = pages.Template(templateKey)
	}
	for _, figure := range figures.Blocks {
		if slices.ContainsFunc(doc.Blocks, func(b pages.Block) bool { return b.Ref == figure.Ref }) {
			continue // already placed by the template
		}
		if len(doc.Blocks) >= pages.MaxPageBlocks {
			return out, []pages.Issue{reportFigureLimit()}, nil
		}
		figure.Key = pages.UniqueBlockKey(doc.Blocks, figure.Key)
		doc.Blocks = append(doc.Blocks, figure)
	}
	p.appendExcerpts(&doc, sources, excerpts)
	if len(doc.Blocks) == 0 {
		return out, []pages.Issue{{At: "refs", Code: "template_data_missing", Hint: "这条回复没有可写入报告的正文或数据，请补充取数后重试"}}, nil
	}
	doc, err := pages.Validate(doc, language)
	if err != nil {
		return publicationError(out, err)
	}
	snapshot, err := pages.ResolveValidated(doc, sources, d)
	if err != nil {
		return publicationError(out, err)
	}
	snapshot.Warnings = append(warnings, snapshot.Warnings...)
	if excerpts != nil && len(dropped) > 0 {
		snapshot.Warnings = append(snapshot.Warnings, pages.Issue{At: "bindings", Code: "template_data_missing", Hint: "部分模板区块缺少对应资料，请补充取数后再生成"})
	}
	out, err = m.pages.PublishWithReceipt(ctx, tx, pages.Publication{
		PageID: d.PageID, Kind: "conversation", SourceType: "conversation", SourceID: p.conversation,
		Language: language, PublishKey: key, Actor: p.user.Username, TemplateKey: templateKey, TemplateVersion: template.Version,
		OwnerID: &p.user.ID, CreatedBy: &p.user.ID, RunID: runID, Snapshot: snapshot, Document: doc,
		LayoutBindings: pages.LayoutBindings(template, bindings, sources),
	})
	out.Dropped = dropped
	return publicationError(out, err)
}

// Excerpts are optional. They must share the document's text budget with
// template content and must never displace a user-selected figure.
func (p pageRefs) appendExcerpts(doc *pages.Document, sources map[string]pages.Source, excerpts []Message) {
	remaining := pages.MaxPageTextBlocks
	for _, b := range doc.Blocks {
		if b.Type == "text" {
			remaining--
		}
	}
	for _, msg := range excerpts {
		if remaining <= 0 || len(doc.Blocks) >= pages.MaxPageBlocks {
			break
		}
		body := literalPageText(msg.Content, 200)
		if body == "" {
			continue
		}
		ref := fmt.Sprintf("conversation_message:%d", msg.ID)
		sources[ref] = pages.Source{Ref: ref, Kind: "conversation_message", MinRole: p.user.Role,
			SourceType: "conversation", SourceID: p.conversation, OwnerID: &p.user.ID}
		remaining--
		key := pages.UniqueBlockKey(doc.Blocks, fmt.Sprintf("excerpt-%d", msg.ID))
		doc.Blocks = append(doc.Blocks, pages.Block{
			Key: key, Type: "text", TitleKey: "blocks.originalReplyExcerpt", Body: body, Refs: []string{ref},
		})
	}
}

func pagePublicationKey(turn, template string, bindings map[string]pages.TemplateBinding, refs []string) string {
	refs = slices.Clone(refs)
	slices.Sort(refs)
	wire, _ := json.Marshal(struct {
		Bindings map[string]pages.TemplateBinding
		Refs     []string
	}{bindings, refs})
	return fmt.Sprintf("%s:%s:%x", turn, template, sha256.Sum256(wire))
}

func publicationError(out pages.Receipt, err error) (pages.Receipt, []pages.Issue, error) {
	var issue pages.Issue
	if errors.As(err, &issue) {
		return out, []pages.Issue{issue}, nil
	}
	return out, nil, err
}

var reportEditFence = regexp.MustCompile("(?m)^[ \\t]*```picus-edit[ \\t]*\\r?$")

func literalPageText(text string, limit int) string {
	// The proposal is a reserved trailing section. Strip it before generic
	// protocol detection and clipping, even if the reply ended mid-proposal.
	if fence := reportEditFence.FindStringIndex(text); fence != nil {
		text = text[:fence[0]]
	}
	if pages.IsProtocolText(text) {
		return ""
	}
	literal := strings.NewReplacer("{{", "｛｛", "}}", "｝｝")
	return textutil.CutRunes(strings.TrimSpace(literal.Replace(pages.SafeText(text))), limit)
}

func (m *Module) convertPage(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := httpapi.PathID(w, r, "id", "assistant.not_found", "会话不存在")
	if !ok {
		return
	}
	var req struct {
		MessageID       int64                            `json:"message_id"`
		TemplateKey     string                           `json:"template_key"`
		Language        string                           `json:"language"`
		Bindings        map[string]pages.TemplateBinding `json:"bindings"`
		WhatIfMode      string                           `json:"what_if_mode,omitempty"`
		WhatIfOverrides []WhatIfOverride                 `json:"what_if_overrides,omitempty"`
	}
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	if req.Language == "" {
		req.Language = m.language
	}
	if req.MessageID < 0 || len(req.Bindings) > 24 || len(req.WhatIfOverrides) > 12 || !agent.KnownLanguage(req.Language) {
		writePageIssues(w, http.StatusBadRequest, []pages.Issue{{At: "$", Code: "schema_invalid", Hint: "请检查语言、消息 ID 和模板绑定"}})
		return
	}
	ctx := r.Context()
	tools, _, _ := m.toolbox.Collect(ctx)
	tx, err := m.pool.Begin(ctx)
	if m.failed(w, r, err) {
		return
	}
	defer tx.Rollback(ctx)
	if m.failed(w, r, lockOwned(ctx, tx, user.ID, id)) {
		return
	}
	c, err := conversation(ctx, tx, user.ID, id)
	if m.failed(w, r, err) {
		return
	}
	user = capped(user, c)
	template, ok, err := pages.LoadTemplate(ctx, tx, user.ID, req.TemplateKey)
	if m.failed(w, r, err) {
		return
	}
	if !ok || !template.AssistantEligible {
		writePageIssues(w, http.StatusBadRequest, []pages.Issue{{At: "template_key", Code: "template_not_found", Hint: "请选择模板库中的模板"}})
		return
	}
	rows, err := tx.Query(ctx, `SELECT id, content FROM assistant_messages
		WHERE conversation_id = $1 AND role = 'assistant' AND status <> 'streaming'
		  AND model_name <> '' AND ($2::bigint = 0 OR id = $2)
		ORDER BY id DESC LIMIT 2`, id, req.MessageID)
	if m.failed(w, r, err) {
		return
	}
	replies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Message, error) {
		var msg Message
		err := row.Scan(&msg.ID, &msg.Content)
		return msg, err
	})
	if m.failed(w, r, err) {
		return
	}
	if len(replies) == 0 {
		writePageIssues(w, http.StatusNotFound, []pages.Issue{{At: "message_id", Code: "ref_not_found", Hint: "请选择本会话已结束的助手消息"}})
		return
	}
	newest := replies[0].ID
	p := pageRefs{db: tx, user: user, conversation: id, onlyMessage: req.MessageID, tools: pageReadTools(tools)}
	title := clipReportTitle(literalPageText(c.Title, maxTitleLength))
	d := pages.Draft{TemplateKey: req.TemplateKey, Title: title, Bindings: req.Bindings}
	isPersonalTemplate := pages.IsPersonalTemplate(req.TemplateKey)
	isCustomTemplate := pages.IsCustomTemplate(req.TemplateKey)
	isSavedTemplate := isPersonalTemplate || isCustomTemplate
	// Legacy locked personal:<id> templates and explicit bindings remain authoritative
	// and never acquire extra UI panels. Studio custom:<id> templates still read UI panels
	// so #836 what_if_overrides and native VisualCanvas/CompareCard/WhatIf figures freeze cleanly.
	if req.Bindings == nil && !isPersonalTemplate {
		p.panels, err = readUIPanels(ctx, tx, id, newest)
		if m.failed(w, r, err) {
			return
		}
	}
	validatedOverrides, overrideIssue := validateWhatIfOverrides(p.panels, req.WhatIfMode, req.WhatIfOverrides)
	if overrideIssue != nil {
		writeWhatIfOverrideIssue(w, *overrideIssue)
		return
	}
	if req.Bindings == nil && !(template.Key == pages.GeneralAnalysisKey && hasFrozenFigures(p.panels)) {
		refs, err := p.history(ctx, req.MessageID)
		if m.failed(w, r, err) {
			return
		}
		if !isSavedTemplate || template.ObservationLayout || len(template.Slots) == 0 {
			for _, ref := range refs {
				d.Refs = append(d.Refs, ref.Ref)
			}
		} else {
			req.Bindings = inferPageBindings(template, refs, isSavedTemplate)
			d.Bindings = req.Bindings
		}
	}
	excerpts := slices.DeleteFunc(replies, func(msg Message) bool { return strings.TrimSpace(msg.Content) == "" })
	slices.Reverse(excerpts)
	if isPersonalTemplate || (isCustomTemplate && len(template.Slots) > 0) {
		excerpts = nil
	}
	// Studio edits keep the base preset version. Use the same resolved layout for
	// binding, deduplication and publication, while retaining legacy preset keys.
	var identity any = req
	if pages.IsCustomTemplate(template.Key) {
		identity = struct {
			Request  any
			Template pages.PageTemplate
		}{req, template}
	}
	wire, err := json.Marshal(identity)
	if m.failed(w, r, err) {
		return
	}
	key := fmt.Sprintf("convert_page:%d:%d:%x", newest, template.Version, sha256.Sum256(wire))
	out, issues, err := m.publishPage(ctx, tx, p, d, template, req.Language, key, nil, excerpts, validatedOverrides)
	if m.failed(w, r, err) {
		return
	}
	if len(issues) > 0 {
		writePageIssues(w, http.StatusUnprocessableEntity, issues)
		return
	}
	if m.failed(w, r, tx.Commit(ctx)) {
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, out)
}

func writePageIssues(w http.ResponseWriter, status int, issues []pages.Issue) {
	httpapi.WriteJSON(w, status, map[string]any{"ok": false, "errors": issues})
}

func writeWhatIfOverrideIssue(w http.ResponseWriter, issue pages.Issue) {
	httpapi.WriteJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"ok":     false,
		"code":   "pages." + issue.Code,
		"error":  issue.Hint,
		"errors": []pages.Issue{issue},
	})
}

func pageReceipt(step agent.Step) (pages.Receipt, bool) {
	var receipt pages.Receipt
	if step.Name != agenttools.PublishPageName || !step.Citable() {
		return receipt, false
	}
	err := json.Unmarshal([]byte(step.ResultContent()), &receipt)
	return receipt, err == nil && receipt.PageID > 0 && receipt.Version > 0
}

type replyPublication struct {
	rejected  int
	published bool
}

func (p *replyPublication) observe(step agent.Step) {
	if step.Kind != agent.StepTool || step.Name != agenttools.PublishPageName {
		return
	}
	if _, ok := pageReceipt(step); ok {
		p.published = true
	}
	if step.Status == agent.StepError && step.Result != "" {
		var feedback struct{ Errors []pages.Issue }
		if json.Unmarshal([]byte(step.Result), &feedback) == nil && len(feedback.Errors) > 0 {
			p.rejected++
		}
	}
}

// The agent may stop before publish_page's final, tool-free fallback turn. A finished text
// fallback, publication or follow-up question already gives the reader something to act on.
func (p replyPublication) settle(reply *Message) {
	if p.rejected < 2 || p.published || reply.Question != nil || strings.TrimSpace(reply.Content) != "" {
		return
	}
	if reply.Status != statusComplete && reply.Status != statusLimit && reply.ErrorCode != agent.ErrorNoAnswer {
		return
	}
	reply.Status = statusFailed
	reply.ErrorCode = "assistant.publish_failed"
	reply.Error = "报告未通过校验，本轮没有生成正文"
	reply.ErrorParams = nil
	reply.NoticeCode, reply.Notice = "", ""
}
