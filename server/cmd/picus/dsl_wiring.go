package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"picus/internal/agent"
	"picus/internal/alertrules"
	"picus/internal/catalogedit"
	"picus/internal/dslcopilot"
	"picus/internal/llm"
	"picus/internal/mcp"
)

type catalogApplier interface {
	Apply(ctx context.Context, dir string, edits []catalogedit.Edit, actor, note string) ([]catalogedit.Applied, error)
	ConfirmEntry(ctx context.Context, executionID, dir, key string, version int, actor string) (bool, error)
}

// catalogEditorAdapter adapts *catalogedit.Service to alertrules.CatalogEditor so approved
// configuration proposals flow through the standard catalog validation, versioning, audit, and
// publish/hot-reload pipeline.
type catalogEditorAdapter struct {
	svc catalogApplier
}

var _ alertrules.CatalogEditor = catalogEditorAdapter{}

func (a catalogEditorAdapter) ConfirmEntry(ctx context.Context, executionID, dir, key string, version int, actor string) (bool, error) {
	if a.svc == nil {
		return false, errors.New("catalog service is not configured")
	}
	return a.svc.ConfirmEntry(ctx, executionID, dir, key, version, actor)
}

func (a catalogEditorAdapter) ApplyEntry(ctx context.Context, dir, key string, value json.RawMessage, baseVersion int, executionID, actor, note string, dependency *catalogedit.EntryDependency) (int, error) {
	if a.svc == nil {
		return 0, errors.New("catalog service is not configured")
	}
	if len(bytes.TrimSpace(value)) == 0 || executionID == "" {
		return 0, errors.New("catalog proposal requires a value and execution ID")
	}
	applied, err := a.svc.Apply(ctx, dir, []catalogedit.Edit{{
		Key: key, Value: value, BaseVersion: &baseVersion, ProposalExecutionID: executionID, Dependency: dependency,
	}}, actor, note)
	if err != nil {
		return 0, err
	}
	return applied[0].Version, nil
}

// wireDSLCopilotAndAlerts instantiates the read-only DSL Copilot HTTP/MCP module, connects LLM
// and catalog editing to alertRules, and registers alert/DSL read tools and controlled proposal
// tools on the platform MCP server. It returns the DSL Copilot module and the extra read-only
// tools for the internal assistant.
func (p *platform) wireDSLCopilotAndAlerts(llmService *llm.Service, mcpModule *mcp.Module) (*dslcopilot.Service, []agent.Tool) {
	dslCopilot := dslcopilot.New(dslcopilot.Deps{
		History:       p.incidents,
		Notifications: p.notify,
		Models:        llmService,
		Telemetry:     p.telemetry,
		CatalogDir:    p.cfg.Catalog.Dir,
	}, p.log)

	if p.alertRules != nil {
		p.alertRules.UseModels(llmService)
		if p.catalog != nil {
			p.alertRules.UseCatalog(catalogEditorAdapter{svc: p.catalog})
		}
		if p.amClient != nil {
			p.alertRules.UseSilences(p.amClient)
		}
	}

	var extraReadTools []agent.Tool
	if p.alertRules != nil {
		alertRead := p.alertRules.AlertReadMCPTools()
		extraReadTools = append(extraReadTools, alertRead...)
		if mcpModule != nil {
			mcpModule.AddReadTools(alertRead...)
			mcpModule.AddProposalTools(p.alertRules.AlertProposalMCPTools()...)
		}
	}
	dslRead := dslCopilot.MCPTools()
	extraReadTools = append(extraReadTools, dslRead...)
	if mcpModule != nil {
		mcpModule.AddReadTools(dslRead...)
	}
	return dslCopilot, extraReadTools
}
