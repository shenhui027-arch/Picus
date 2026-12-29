import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import en from '../../locales/en/workflows.json';
import { TooltipProvider } from '../../ui';
import type { Catalog, Definition, Step, StepOf, Trigger } from './api';
import { CanvasToolbar } from './CanvasToolbar';
import { SaveEnabledDialog } from './confirm';
import { CopilotDialog } from './CopilotDialog';
import { useRefGroups, type CachedStepTest, type RefGroup } from './fields';
import { Inspector } from './Inspector';
import { PageForm, TemplateSelect } from './PageStepForm';
import { useWorkflowReportTemplates } from './parts';
import { ScheduleTriggerForm } from './ScheduleTriggerForm';
import { StepReliabilitySection } from './StepReliabilitySection';
import { isTestableStep } from './TestStepDrawer';
import { localIssues, TRIGGER, type StepNode } from './model';
import type { CustomTemplate, PageTemplate, PersonalTemplate } from '../reports/types';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    Dialog: ({ open, children }: { open: boolean; children: ReactNode }) => (open ? <div>{children}</div> : null),
    DialogContent: ({ title, children }: { title: ReactNode; children: ReactNode }) => <section><h2>{title}</h2>{children}</section>,
    Select: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    SelectTrigger: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    SelectValue: ({ placeholder }: { placeholder?: string }) => <span>{placeholder}</span>,
    SelectContent: ({ children }: { children: ReactNode }) => <div data-select-content>{children}</div>,
    SelectGroup: ({ children }: { children: ReactNode }) => <div data-select-group>{children}</div>,
    SelectLabel: ({ children }: { children: ReactNode }) => <div data-select-label>{children}</div>,
    SelectItem: ({ value, children }: { value: string; children: ReactNode }) => <div data-select-item={value}>{children}</div>,
  };
});

async function renderMarkup(element: ReactNode, role = 'admin') {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { workflows: en } } });
  const client = new QueryClient();
  client.setQueryData(['me'], { role, timezone: 'Asia/Shanghai' });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>
          <MemoryRouter>{element}</MemoryRouter>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe('v0.1.6 Inspector, Cron, Reliability, Live Schema & Copilot UI', () => {
  it('shows MCP settings without device controls and restricts review details by role, even in read-only versions', async () => {
    const step: StepOf<'propose'> = {
      id: 'p', name: 'File ticket', type: 'propose', position: { x: 0, y: 0 },
      config: { action: 'mcp.call', mcp_tool: 'mcp_tickets_create', reason: 'reason-marker', mcp_arguments: { title: 'argument-marker' } },
    };
    const inspector = (
      <Inspector
        node={{ id: step.id, type: 'step', position: step.position, data: { step } }} catalog={undefined} issues={[]} readOnly limitsValue={{}}
        onLimits={vi.fn()} onStep={vi.fn()} onTrigger={vi.fn()} onDelete={vi.fn()} onClose={vi.fn()}
      />
    );
    const viewer = await renderMarkup(inspector, 'viewer');
    expect(viewer).toContain('mcp_tickets_create');
    expect(viewer).toContain(en.propose.mcpHidden);
    expect(viewer).not.toContain('argument-marker');
    expect(viewer).not.toContain('reason-marker');
    const review = await renderMarkup(
      <SaveEnabledDialog
        open before={undefined} after={{ trigger: { type: 'manual', position: step.position }, steps: [step], edges: [] }}
        catalog={undefined} nextVersion={2} pending={false} onClose={vi.fn()} onChoose={vi.fn()}
      />,
    );
    for (const html of [await renderMarkup(inspector, 'operator'), review]) {
      expect(html).toContain('mcp_tickets_create');
      expect(html).toContain('argument-marker');
      expect(html).toContain('reason-marker');
      expect(html).not.toContain(en.propose.pickDevice);
      expect(html).not.toContain('#undefined');
    }
  });

  it('renders Cron schedule editor with presets, expression input, timezone, and preview section', async () => {
    const trigger: Trigger = { type: 'schedule', cron: '30 8 * * *', timezone: 'Asia/Shanghai', position: { x: 0, y: 0 } };
    const html = await renderMarkup(
      <ScheduleTriggerForm trigger={trigger} onChange={vi.fn()} error={() => undefined} />,
    );
    expect(html).toContain(en.trigger.modeCron);
    expect(html).toContain('30 8 * * *');
    expect(html).toContain(en.trigger.cronPreset.weekday0900);
    expect(html).toContain(en.trigger.cronPreviewTitle);
  });

  it('shows retry & on_error on query steps, hides them on propose, and shows join_mode when incoming >= 2', async () => {
    const queryStep: StepOf<'query'> = {
      id: 'q1',
      name: 'Query',
      type: 'query',
      position: { x: 0, y: 0 },
      retry: { max_attempts: 3, backoff_seconds: 10 },
      on_error: 'continue',
      join_mode: 'any',
      config: { tool: 'brief_activity', args: {} },
    };
    const queryHtml = await renderMarkup(
      <StepReliabilitySection step={queryStep} incomingCount={2} error={() => undefined} onChange={vi.fn()} />,
    );
    expect(queryHtml).toContain(en.reliability.retry);
    expect(queryHtml).toContain(en.reliability.onError);
    expect(queryHtml).toContain(en.reliability.joinMode);

    const proposeStep: StepOf<'propose'> = {
      id: 'p1',
      name: 'Propose',
      type: 'propose',
      position: { x: 0, y: 0 },
      config: { action: 'restart', device_id: 1, params: {}, reason: 'test' },
    };
    const proposeHtml = await renderMarkup(
      <StepReliabilitySection step={proposeStep} incomingCount={1} error={() => undefined} onChange={vi.fn()} />,
    );
    expect(proposeHtml).toBe('');

    const proposeJoinHtml = await renderMarkup(
      <StepReliabilitySection step={proposeStep} incomingCount={2} error={() => undefined} onChange={vi.fn()} />,
    );
    expect(proposeJoinHtml).not.toContain(en.reliability.retry);
    expect(proposeJoinHtml).toContain(en.reliability.joinMode);
  });

  it('shows test-step button only on read-only step types', async () => {
    const queryNode: StepNode = {
      id: 'q1',
      type: 'step',
      position: { x: 0, y: 0 },
      data: { step: { id: 'q1', name: 'Query', type: 'query', position: { x: 0, y: 0 }, config: { tool: '', args: {} } } },
    };
    const notifyNode: StepNode = {
      id: 'n1',
      type: 'step',
      position: { x: 0, y: 0 },
      data: { step: { id: 'n1', name: 'Notify', type: 'notify', position: { x: 0, y: 0 }, config: { channel_id: 1, title: '', text: '' } } },
    };

    expect(isTestableStep(queryNode.data.step)).toBe(true);
    expect(isTestableStep(notifyNode.data.step)).toBe(false);

    const qHtml = await renderMarkup(
      <Inspector
        node={queryNode} catalog={undefined} issues={[]} readOnly={false} limitsValue={{}}
        onLimits={vi.fn()} onStep={vi.fn()} onTrigger={vi.fn()} onTestStep={vi.fn()} onDelete={vi.fn()} onClose={vi.fn()}
      />,
    );
    expect(qHtml).toContain(en.testStep.button);

    const nHtml = await renderMarkup(
      <Inspector
        node={notifyNode} catalog={undefined} issues={[]} readOnly={false} limitsValue={{}}
        onLimits={vi.fn()} onStep={vi.fn()} onTrigger={vi.fn()} onTestStep={vi.fn()} onDelete={vi.fn()} onClose={vi.fn()}
      />,
    );
    expect(nHtml).not.toContain(en.testStep.button);
  });

  it('populates downstream RefGroups with cached live schema_paths including type and sample preview', async () => {
    const trigger: Trigger = { type: 'manual', position: { x: 0, y: 0 } };
    const steps: Step[] = [
      { id: 'q1', name: 'Check services', type: 'query', position: { x: 0, y: 0 }, config: { tool: 'get_service_overview', args: {} } },
      { id: 'c1', name: 'Check count', type: 'condition', position: { x: 200, y: 0 }, config: { left: '', op: 'gt', right: '0' } },
    ];
    const edges = [{ from: 'trigger', to: 'q1' }, { from: 'q1', to: 'c1' }];
    const cache: Record<string, CachedStepTest> = {
      q1: {
        status: 'succeeded',
        output: { data: { items: [{ service: 'checkout' }] } },
        duration_ms: 42,
        schema_paths: [
          { path: 'steps.q1.output.data.items.0.service', type: 'string', sample: 'checkout' },
        ],
      },
    };
    let captured: RefGroup[] = [];
    function Probe() {
      captured = useRefGroups(trigger, steps, edges, 'c1', cache);
      return null;
    }
    await renderMarkup(<Probe />);
    const q1Group = captured.find(g => g.key === 'q1');
    expect(q1Group?.live).toBe(true);
    expect(q1Group?.items[0]).toEqual({
      path: 'steps.q1.output.data.items.0.service',
      type: 'string',
      sample: 'checkout',
      live: true,
    });
    expect(q1Group?.items.some(item => item.path === 'steps.q1.error')).toBe(true);
  });

  it('renders CopilotDialog with example prompts and refine toggle when current workflow has steps', async () => {
    const currentDef: Definition = {
      trigger: { type: 'manual', position: { x: 0, y: 0 } },
      steps: [{ id: 'q1', name: 'Q1', type: 'query', position: { x: 200, y: 0 }, config: { tool: 'brief_activity', args: {} } }],
      edges: [{ from: 'trigger', to: 'q1' }],
    };
    const html = await renderMarkup(
      <CopilotDialog open currentDefinition={currentDef} onApply={vi.fn()} onClose={vi.fn()} />,
    );
    expect(html).toContain(en.copilot.title);
    expect(html).toContain(en.copilot.refineCurrent);
    expect(html).toContain(en.copilot.exampleLabels.dailyBrief);
    expect(html).toContain(en.copilot.generate);
  });

  it('shows auto-scaffold upstream queries button in PageForm when required slots are missing', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { workflows: en, reports: { templates: { anyReadSource: 'Any read source' } } } } });
    const client = new QueryClient();
    client.setQueryData(['me'], { role: 'admin', timezone: 'UTC' });
    client.setQueryData(['pages', 'templates', 'all'], {
      items: [{
        key: 'daily_brief',
        version: 1,
        title: 'Daily Brief',
        entrypoints: ['workflow'],
        skills: [],
        blocks: [],
        cover: [],
        example: false,
        slots: [{ key: 'alerts', label: 'Alerts', required: true, sources: [{ kind: 'list_alerts', pick: '' }] }],
      }],
    });
    client.setQueryData(['pages', 'personal-templates', 'all'], { items: [] });
    client.setQueryData(['pages', 'custom-templates', {}], { items: [], total: 0 });

    const pageStep: StepOf<'page'> = {
      id: 'page_1',
      name: 'Brief',
      type: 'page',
      position: { x: 200, y: 0 },
      config: { template_key: 'daily_brief', bindings: {} },
    };
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider>
            <MemoryRouter>
              <PageForm
                step={pageStep}
                steps={[pageStep]}
                edges={[{ from: 'trigger', to: 'page_1' }]}
                onChange={vi.fn()}
                onScaffoldPage={vi.fn()}
                error={() => undefined}
              />
            </MemoryRouter>
          </TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    expect(html).toContain(en.page.scaffoldQueries);
  });

  it('registers custom:<id> templates first, deduplicates legacy personal:<id>, and supports binding/validation/scaffold', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { workflows: en, reports: { templates: { anyReadSource: 'Any read source' } } } } });
    const client = new QueryClient();
    client.setQueryData(['me'], { role: 'admin', timezone: 'UTC' });

    const preset: PageTemplate = {
      key: 'service-health',
      version: 1,
      title: 'Service Health',
      entrypoints: ['assistant', 'manual_workflow'],
      skills: [],
      blocks: [{ key: 'summary', type: 'callout', title: 'Summary', width: 'full', slots: null }],
      cover: ['summary'],
      example: true,
      slots: [{ key: 'metrics', label: 'Metrics', required: true, sources: [{ kind: 'query_promql', pick: 'series' }] }],
    };
    const customStudio: CustomTemplate = {
      id: 42,
      key: 'custom:42',
      name: 'Studio Ops Brief',
      description: 'Custom layout spec brief',
      category: 'operations',
      scope: 'platform',
      theme: 'auto',
      template_key: '',
      template_version: 1,
      layout_spec: {
        blocks: [{ key: 'kpi', type: 'stats', title: 'KPI', width: 'full', slots: ['alerts'] }],
        cover: ['kpi'],
        slots: [{ key: 'alerts', label: 'Active Alerts', required: true, sources: [{ kind: 'list_alerts', pick: '' }] }],
      },
      bindings: {},
      owner_id: 1,
      assistant_eligible: true,
      can_edit: true,
      can_delete: true,
      created_at: '2026-12-25T00:00:00Z',
      updated_at: '2026-12-25T00:00:00Z',
    };
    const customPersonal: CustomTemplate = {
      id: 43,
      key: 'custom:43',
      name: 'Personal Triage Brief',
      description: 'My forked brief',
      category: 'analysis',
      scope: 'personal',
      theme: 'auto',
      base_template_key: 'service-health',
      template_key: 'service-health',
      template_version: 1,
      bindings: {},
      owner_id: 1,
      assistant_eligible: true,
      can_edit: true,
      can_delete: true,
      created_at: '2026-12-25T00:00:00Z',
      updated_at: '2026-12-25T00:00:00Z',
    };
    const duplicateLegacyPersonal: PersonalTemplate = {
      key: 'personal:42',
      name: 'Duplicate Legacy 42',
      template_key: 'service-health',
      template_version: 1,
      bindings: {},
      created_at: '2026-12-25T00:00:00Z',
    };
    const uniqueLegacyPersonal: PersonalTemplate = {
      key: 'personal:99',
      name: 'Legacy Only 99',
      template_key: 'service-health',
      template_version: 1,
      bindings: {},
      created_at: '2026-12-25T00:00:00Z',
    };

    client.setQueryData(['pages', 'templates', 'all'], { items: [preset] });
    client.setQueryData(['pages', 'custom-templates', {}], { items: [customStudio, customPersonal], total: 2 });
    client.setQueryData(['pages', 'personal-templates', 'all'], { items: [duplicateLegacyPersonal, uniqueLegacyPersonal] });

    let capturedCatalog: ReturnType<typeof useWorkflowReportTemplates> | null = null;
    function CatalogProbe() {
      capturedCatalog = useWorkflowReportTemplates();
      return null;
    }

    const pageStep: StepOf<'page'> = {
      id: 'page_1',
      name: 'Publish Custom Brief',
      type: 'page',
      position: { x: 400, y: 0 },
      config: { template_key: 'custom:42', bindings: {} },
    };
    const queryStep: StepOf<'query'> = {
      id: 'query_1',
      name: 'List Alerts',
      type: 'query',
      position: { x: 160, y: 0 },
      config: { tool: 'list_alerts', args: {} },
    };

    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider>
            <MemoryRouter>
              <CatalogProbe />
              <PageForm
                step={pageStep}
                steps={[queryStep, pageStep]}
                edges={[{ from: TRIGGER, to: 'query_1' }, { from: 'query_1', to: 'page_1' }]}
                onChange={vi.fn()}
                onScaffoldPage={vi.fn()}
                error={() => undefined}
              />
            </MemoryRouter>
          </TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );

    expect(capturedCatalog).not.toBeNull();
    expect(capturedCatalog!.customs.map(c => c.custom.key)).toEqual(['custom:42', 'custom:43']);
    expect(capturedCatalog!.personals.map(p => p.personal.key)).toEqual(['personal:99']);
    expect(capturedCatalog!.byKey.has('custom:42')).toBe(true);
    expect(capturedCatalog!.byKey.has('custom:43')).toBe(true);
    expect(capturedCatalog!.byKey.has('personal:42')).toBe(false);
    expect(capturedCatalog!.byKey.has('personal:99')).toBe(true);
    expect(capturedCatalog!.templatesMap?.has('custom:42')).toBe(true);
    expect(capturedCatalog!.templatesMap?.has('custom:43')).toBe(true);

    // PageForm renders custom template title, slot label, and Auto-Scaffold CTA.
    expect(html).toContain('Studio Ops Brief');
    expect(html).toContain('Active Alerts');
    expect(html).toContain(en.page.scaffoldQueries);

    // localIssues accepts custom:42 once required slot is bound, and never raises template_not_found.
    const defUnbound: Definition = {
      trigger: { type: 'manual', position: { x: 0, y: 0 } },
      steps: [queryStep, pageStep],
      edges: [{ from: TRIGGER, to: 'query_1' }, { from: 'query_1', to: 'page_1' }],
    };
    const unboundIssues = localIssues(defUnbound, undefined, capturedCatalog!.templatesMap);
    expect(unboundIssues).toEqual([
      { step: 'page_1', code: 'template_slot_required', field: 'bindings.alerts', hint: 'Active Alerts' },
    ]);

    const defBound: Definition = {
      ...defUnbound,
      steps: [
        queryStep,
        { ...pageStep, config: { template_key: 'custom:42', bindings: { alerts: { ref: 'workflow_step:query_1' } } } },
      ],
    };
    expect(localIssues(defBound, undefined, capturedCatalog!.templatesMap)).toEqual([]);

    // TemplateSelect renders custom templates with platform/personal scope badges and omits deduplicated legacy personal:42.
    const selectHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider>
            <TemplateSelect
              control={{ id: 'tpl-select' }}
              value="custom:42"
              onValueChange={vi.fn()}
            />
          </TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    expect(selectHtml).toContain(en.page.customGroup);
    expect(selectHtml).toContain('Studio Ops Brief');
    expect(selectHtml).toContain(en.page.scopePlatform);
    expect(selectHtml).toContain('Personal Triage Brief');
    expect(selectHtml).toContain(en.page.scopePersonal);
    expect(selectHtml).toContain('Legacy Only 99');
    expect(selectHtml).not.toContain('Duplicate Legacy 42');
  });

  it('shows auto-scaffold on optional-only service-health and shows platform context hint instead of button on incident-postmortem', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { workflows: en, reports: { templates: { anyReadSource: 'Any read source' } } } } });
    const client = new QueryClient();
    client.setQueryData(['me'], { role: 'admin', timezone: 'UTC' });
    client.setQueryData(['pages', 'templates', 'all'], {
      items: [
        {
          key: 'service-health',
          version: 1,
          title: 'Service Health',
          entrypoints: ['assistant', 'alert_workflow'],
          skills: [],
          blocks: [],
          cover: [],
          example: false,
          slots: [
            { key: 'scope', label: 'Scope', required: false, sources: [{ kind: 'platform', pick: 'scope' }] },
            { key: 'qps', label: 'QPS', required: false, sources: [{ kind: 'query_promql', pick: 'series' }] },
          ],
        },
        {
          key: 'incident-postmortem',
          version: 1,
          title: 'Incident Postmortem',
          entrypoints: ['postmortem'],
          skills: [],
          blocks: [],
          cover: [],
          example: false,
          slots: [
            { key: 'postmortem', label: 'Postmortem', required: true, sources: [{ kind: 'postmortem', pick: '' }] },
            { key: 'timeline', label: 'Timeline', required: true, sources: [{ kind: 'postmortem', pick: 'events' }] },
          ],
        },
      ],
    });
    client.setQueryData(['pages', 'personal-templates', 'all'], { items: [] });
    client.setQueryData(['pages', 'custom-templates', {}], { items: [], total: 0 });

    const catalog: Catalog = {
      tools: [{ name: 'query_promql', description: 'PromQL', schema: {} }],
      actions: [],
      channels: [],
    };

    const renderPageForm = (templateKey: string) => {
      const pageStep: StepOf<'page'> = {
        id: 'page_1',
        name: 'Page',
        type: 'page',
        position: { x: 200, y: 0 },
        config: { template_key: templateKey, bindings: {} },
      };
      return renderToStaticMarkup(
        <I18nextProvider i18n={i18n}>
          <QueryClientProvider client={client}>
            <TooltipProvider>
              <MemoryRouter>
                <PageForm
                  step={pageStep}
                  catalog={catalog}
                  steps={[pageStep]}
                  edges={[{ from: TRIGGER, to: 'page_1' }]}
                  onChange={vi.fn()}
                  onScaffoldPage={vi.fn()}
                  error={() => undefined}
                />
              </MemoryRouter>
            </TooltipProvider>
          </QueryClientProvider>
        </I18nextProvider>,
      );
    };

    const serviceHtml = renderPageForm('service-health');
    expect(serviceHtml).toContain(en.page.scaffoldQueries);
    expect(serviceHtml).not.toContain('incident or platform context');

    const postmortemHtml = renderPageForm('incident-postmortem');
    expect(postmortemHtml).not.toContain(en.page.scaffoldQueries);
    expect(postmortemHtml).toContain('2 required slots come from incident or platform context rather than query steps.');
  });

  it('marks CanvasToolbar with panelOpen and canEdit attributes for non-overlapping desktop and mobile layout', async () => {
    const htmlOpen = await renderMarkup(
      <CanvasToolbar
        nodes={[]}
        canEdit
        panelOpen
        canUndo={false}
        canRedo={false}
        selectedStepCount={0}
        noteCount={0}
        maxNotes={50}
        searchOpen={false}
        onSearchOpenChange={vi.fn()}
        onUndo={vi.fn()}
        onRedo={vi.fn()}
        onAutoLayout={vi.fn()}
        onDuplicate={vi.fn()}
        onAddNote={vi.fn()}
        onFocusNode={vi.fn()}
        onOpenCopilot={vi.fn()}
      />,
    );
    expect(htmlOpen).toContain('data-panel-open="true"');
    expect(htmlOpen).toContain('data-can-edit="true"');

    const htmlClosed = await renderMarkup(
      <CanvasToolbar
        nodes={[]}
        canEdit={false}
        panelOpen={false}
        canUndo={false}
        canRedo={false}
        selectedStepCount={0}
        noteCount={0}
        maxNotes={50}
        searchOpen={false}
        onSearchOpenChange={vi.fn()}
        onUndo={vi.fn()}
        onRedo={vi.fn()}
        onAutoLayout={vi.fn()}
        onDuplicate={vi.fn()}
        onAddNote={vi.fn()}
        onFocusNode={vi.fn()}
        onOpenCopilot={vi.fn()}
      />,
    );
    expect(htmlClosed).not.toContain('data-panel-open="true"');
    expect(htmlClosed).not.toContain('data-can-edit="true"');
  });
});
