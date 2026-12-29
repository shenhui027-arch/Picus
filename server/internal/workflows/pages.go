package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/inspections"
	"picus/internal/pages"
)

func (m *Module) pageSources(run Run, def Definition, node string, steps []RunStep) map[string]pages.Source {
	before := ancestors(def)[node]
	kinds := map[string]string{}
	for _, s := range def.Steps {
		var q QueryConfig
		if before[s.ID] && s.Type == StepQuery && decodeConfig(s.Config, &q) == nil {
			kinds[s.ID] = q.Tool
		}
	}
	sources := map[string]pages.Source{}
	tools := m.queryTools()
	for _, step := range steps {
		kind := kinds[step.StepID]
		if kind == "" || step.Status != StepSucceeded {
			continue
		}
		var output struct {
			Summary string          `json:"summary"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal(step.Output, &output) != nil || len(output.Data) == 0 || output.Data[0] != '{' {
			continue
		}
		for _, tool := range tools {
			if tool.Name == kind && workflowUser.Can(tool.MinRole) {
				ref := workflowStepRef + step.StepID
				sources[ref] = pages.Source{Ref: ref, Kind: kind, MinRole: tool.MinRole,
					SourceType: "workflow", SourceID: run.WorkflowID, Summary: output.Summary, Result: output.Data,
					Truncated: step.OutputTruncated}
				if step.FinishedAt != nil {
					source := sources[ref]
					source.Meta = &pages.SourceMeta{FetchedAt: step.FinishedAt.UTC().Format(time.RFC3339Nano)}
					sources[ref] = source
				}
				break
			}
		}
	}
	return sources
}

func (m *Module) runPage(ctx context.Context, run Run, node string, cfg PageConfig, sources map[string]pages.Source, completeStep bool) outcome {
	if m.deps.Pages == nil {
		return failed("internal", nil)
	}
	problem := func(issues []pages.Issue) outcome {
		return failed("page_invalid", map[string]any{"issues": issues})
	}
	t, ok, err := pages.LoadTemplate(ctx, m.pool, templateOwner(run.authorID), cfg.TemplateKey)
	if err != nil {
		return outcome{err: err}
	}
	if !ok {
		return problem([]pages.Issue{{At: "template_key", Code: "template_not_found", Hint: "请选择可访问的报告模板"}})
	}
	doc, bindings, dropped, issues := pages.ExpandWorkflowTemplate(t, cfg.Bindings, sources)
	if len(issues) > 0 {
		return problem(issues)
	}
	language := m.deps.ReportLanguage
	if !agent.KnownLanguage(language) {
		language = agent.DefaultLanguage
	}
	doc, err = pages.Validate(doc, language)
	if err != nil {
		var issue pages.Issue
		if errors.As(err, &issue) {
			return problem([]pages.Issue{issue})
		}
		return outcome{err: err}
	}
	snapshot, err := pages.ResolveValidated(doc, sources)
	if err != nil {
		var issue pages.Issue
		if errors.As(err, &issue) {
			return problem([]pages.Issue{issue})
		}
		return outcome{err: err}
	}
	var result outcome
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := run.origin().CheckWorkflowDelegate(ctx, tx); err != nil {
			return err
		}
		if err := lockRunning(ctx, tx, run.ID); err != nil {
			return err
		}
		// Rule-written summary for periodic templates (报告体系重设计 PR-H); no model is called.
		if pages.RuleSummaryTemplate(t.Key) && snapshot.Header.Summary == "" && len(snapshot.Header.Points) == 0 {
			withSummary := snapshot
			var previous *pages.Snapshot
			if t.Key == "monthly-ops-review" {
				// The resolver counts the returned rows. Restore the total reported before the SQL cap.
				withSummary.Blocks = slices.Clone(snapshot.Blocks)
				for i := range withSummary.Blocks {
					block := &withSummary.Blocks[i]
					if block.Type != "table" || (block.Key != "major" && block.Key != "actions") {
						continue
					}
					data, _ := block.Data.(map[string]any)
					shown, ok := data["total"].(int)
					var table struct {
						Total int `json:"total"`
					}
					source := sources[bindings[block.Key].Ref]
					if ok && json.Unmarshal(source.Result, &table) == nil && table.Total > shown {
						data = maps.Clone(data)
						data["total"] = table.Total
						block.Data, block.Truncated = data, true
					}
				}
			} else if err := pgx.BeginFunc(ctx, tx, func(readTx pgx.Tx) error {
				// An optional read must not abort the publishing transaction.
				var err error
				previous, err = pages.PreviousBriefSnapshot(ctx, readTx, run.WorkflowID, workflowStepRef+node, run.ID)
				return err
			}); err != nil {
				previous = nil
			}
			pages.ApplyRuleSummary(&withSummary, pages.BuildRuleSummary(t.Key, withSummary, previous,
				pages.SummaryOptions{Language: language, Thresholds: inspections.SummaryThresholds()}))
			// Include the cover fields that saveVersion fills after this check. Use the
			// longest possible report number since a new page has no ID yet.
			stored := withSummary
			if stored.Timezone == "" {
				stored.Timezone = m.deps.Timezone
			}
			if stored.Header.ReportNo == "" {
				stored.Header.ReportNo = "RPT-9223372036854775807"
			}
			if stored.Header.GeneratedBy == "" {
				stored.Header.GeneratedBy = "Picus"
			}
			if stored.Header.Classification == "" {
				stored.Header.Classification = "internal"
			}
			if wire, err := json.Marshal(stored); err == nil && len(wire) <= pages.MaxSnapshotBytes {
				snapshot = withSummary
			}
		}
		receipt, err := m.deps.Pages.PublishWithReceipt(ctx, tx, pages.Publication{
			Kind: "brief", SourceType: "workflow_run", SourceID: run.ID, WorkflowID: run.WorkflowID,
			Language: language, PublishKey: workflowStepRef + node, Actor: workflowUser.Username, TemplateKey: t.Key, TemplateVersion: t.Version,
			Status: "published", OwnerID: run.onBehalfOfID, CreatedBy: run.onBehalfOfID, Snapshot: snapshot, Document: doc,
			LayoutBindings: pages.LayoutBindings(t, bindings, sources),
		})
		if err != nil {
			return err
		}
		receipt.Dropped = append(receipt.Dropped, dropped...)
		result = outcome{status: StepSucceeded, output: receipt}
		if completeStep {
			return saveLockedStep(ctx, tx, run.ID, node, result, nil, 0)
		}
		return nil
	})
	if errors.Is(err, actions.ErrWorkflowDelegate) {
		return run.restricted()
	}
	if err != nil {
		var issue pages.Issue
		if errors.As(err, &issue) {
			return problem([]pages.Issue{issue})
		}
		return outcome{err: err}
	}
	result.saved = completeStep
	return result
}

func (m *Module) workflowPageTool(ctx context.Context, run Run, node string, cfg AIPageConfig, sources map[string]pages.Source, receipt *atomic.Pointer[pages.Receipt]) agent.Tool {
	var description strings.Builder
	description.WriteString("发布一个固定版式的报告。仅提交 template_key 和 bindings（槽位到本次运行上游引用的映射）。")
	if cfg.TemplateKey != "" {
		fmt.Fprintf(&description, "\n指定模板：%s", cfg.TemplateKey)
		if t, ok, err := pages.LoadTemplate(ctx, m.pool, templateOwner(run.authorID), cfg.TemplateKey); err == nil && ok {
			for _, slot := range t.Slots {
				fmt.Fprintf(&description, "\n%s", slot.Key)
				if slot.Label != "" {
					fmt.Fprintf(&description, "（%s）", slot.Label)
				}
				fmt.Fprintf(&description, "：%v", slot.Sources)
			}
		}
	} else {
		description.WriteString("\n可用模板及槽位：\n" + pages.DraftTemplateCatalog())
	}
	for _, ref := range sortedNames(sources) {
		s := sources[ref]
		fmt.Fprintf(&description, "\n%s → %s", ref, s.Kind)
	}
	return agent.Tool{
		Name: "publish_page", Source: "builtin", MinRole: "viewer", Brief: "从工作流查询生成看板简报",
		Description: description.String(),
		Schema:      json.RawMessage(`{"type":"object","required":["template_key","bindings"],"additionalProperties":false,"properties":{"template_key":{"type":"string"},"bindings":{"type":"object","additionalProperties":{"type":"string"}}}}`),
		RunWithSteps: func(ctx context.Context, _ auth.User, args json.RawMessage, _ []agent.Step) (agent.ToolResult, error) {
			reject := func(issues []pages.Issue) (agent.ToolResult, error) {
				wire, err := json.Marshal(map[string]any{"ok": false, "errors": issues})
				return agent.ToolResult{Content: string(wire), Rejected: true}, err
			}
			var input struct {
				TemplateKey string            `json:"template_key"`
				Bindings    map[string]string `json:"bindings"`
			}
			if len(args) > pages.MaxDocumentBytes || decodeConfig(args, &input) != nil || input.TemplateKey == "" || input.Bindings == nil || len(input.Bindings) > 24 {
				return reject([]pages.Issue{{At: "$", Code: "schema_invalid", Hint: "只提交 template_key 和 bindings，绑定值为上游引用"}})
			}
			if cfg.TemplateKey != "" && cfg.TemplateKey != input.TemplateKey ||
				cfg.TemplateKey == "" && pages.IsSavedTemplate(input.TemplateKey) {
				return reject([]pages.Issue{{At: "template_key", Code: "template_not_found", Hint: "请选择工作流允许的模板"}})
			}
			bindings := make(map[string]pages.TemplateBinding, len(input.Bindings))
			for slot, ref := range input.Bindings {
				bindings[slot] = pages.TemplateBinding{Ref: ref}
			}
			result := m.runPage(ctx, run, node, PageConfig{input.TemplateKey, bindings}, sources, false)
			if result.err != nil {
				return agent.ToolResult{}, result.err
			}
			if result.status != StepSucceeded {
				if issues, ok := result.reasonParams["issues"].([]pages.Issue); ok {
					return reject(issues)
				}
				return agent.ToolResult{}, errors.New(result.reasonCode)
			}
			out := result.output.(pages.Receipt)
			receipt.Store(&out)
			wire, err := json.Marshal(out)
			return agent.ToolResult{Content: string(wire), Summary: "已发布简报"}, err
		},
	}
}

// failedBinding is the first binding, by name, whose data comes from a step of the run that failed
// or whose result is unknown, with that step; empty when there is none.
func failedBinding(bindings map[string]pages.TemplateBinding, steps []RunStep) (string, string) {
	for _, name := range slices.Sorted(maps.Keys(bindings)) {
		from, ok := strings.CutPrefix(bindings[name].Ref, workflowStepRef)
		if !ok {
			continue
		}
		for _, step := range steps {
			if step.StepID == from && (step.Status == StepFailed || step.Status == StepUnknown) {
				return name, from
			}
		}
	}
	return "", ""
}
