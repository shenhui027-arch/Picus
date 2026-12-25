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
}

// catalogEditorAdapter adapts *catalogedit.Service to alertrules.CatalogEditor so approved
// configuration proposals flow through the standard catalog validation, versioning, audit, and
// publish/hot-reload pipeline.
type catalogEditorAdapter struct {
	svc catalogApplier
}

var _ alertrules.CatalogEditor = catalogEditorAdapter{}

func (a catalogEditorAdapter) ApplyEntry(ctx context.Context, dir, key string, value json.RawMessage, actor, note string) error {
	if a.svc == nil {
		return errors.New("catalog service is not configured")
	}
	if len(bytes.TrimSpace(value)) == 0 {
		return errors.New("catalog entry value is empty")
	}
	_, err := a.svc.Apply(ctx, dir, []catalogedit.Edit{{Key: key, Value: value}}, actor, note)
	return err
}

// wireDSLCopilotAndAlerts instantiates the read-only DSL Copilot HTTP/MCP module, connects LLM
// and catalog editing to alertRules, and registers alert/DSL read tools and controlled proposal
// tools on the platform MCP server. It returns the DSL Copilot module and the extra read-only
// tools for the internal assistant.
func (p *platform) wireDSLCopilotAndAlerts(llmService *llm.Service, mcpModule *mcp.Module) (*dslcopilot.Service, []agent.Tool) {
	dslCopilot := dslcopilot.New(dslcopilot.Deps{
		Pool:       p.pool,
		Models:     llmService,
		Telemetry:  p.telemetry,
		CatalogDir: p.cfg.Catalog.Dir,
	}, p.log)

	if p.alertRules != nil {
		p.alertRules.UseModels(llmService)
		if p.catalog != nil {
			p.alertRules.UseCatalog(catalogEditorAdapter{svc: p.catalog})
		}
		// silences.Module does not export a SilenceCreator; alertRules uses its Alertmanager fallback cleanly.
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
