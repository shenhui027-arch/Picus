import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import en from '../../locales/en/workflows.json';
import { TooltipProvider } from '../../ui';
import type { Definition, Step, StepOf, Trigger } from './api';
import { CopilotDialog } from './CopilotDialog';
import { useRefGroups, type CachedStepTest, type RefGroup } from './fields';
import { Inspector } from './Inspector';
import { PageForm } from './PageStepForm';
import { ScheduleTriggerForm } from './ScheduleTriggerForm';
import { StepReliabilitySection } from './StepReliabilitySection';
import { isTestableStep } from './TestStepDrawer';
import type { StepNode } from './model';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    Dialog: ({ open, children }: { open: boolean; children: ReactNode }) => (open ? <div>{children}</div> : null),
    DialogContent: ({ title, children }: { title: ReactNode; children: ReactNode }) => <section><h2>{title}</h2>{children}</section>,
  };
});

async function renderMarkup(element: ReactNode) {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { workflows: en } } });
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'admin', timezone: 'Asia/Shanghai' });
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
});
