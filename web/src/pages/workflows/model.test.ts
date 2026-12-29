import { expect, it } from 'vitest';
import type { PageTemplate } from '../reports/types';
import type { StepOf } from './api';
import { emptyDefinition, localIssues, normalized, TRIGGER } from './model';
import { retainedStepTests } from './stepTests';

it('round-trips older queries with null or omitted arguments through the editor', () => {
  const definition = emptyDefinition();
  definition.steps = JSON.parse(`[
    {"id":"activity","name":"Activity","type":"query","config":{"tool":"brief_activity","args":null}},
    {"id":"services","name":"Services","type":"query","config":{"tool":"get_service_overview"}}
  ]`);

  expect(normalized(definition).steps.map(step => step.config)).toEqual([
    { tool: 'brief_activity', args: {} },
    { tool: 'get_service_overview', args: {} },
  ]);
});

it('preserves MCP proposal arguments and blocks saving a viewer snapshot without a reason', () => {
  const definition = emptyDefinition();
  const proposal: StepOf<'propose'> = {
    id: 'p', name: 'File ticket', type: 'propose', position: { x: 10, y: 20 },
    config: {
      action: 'mcp.call', mcp_tool: 'mcp_tickets_create', reason: 'Review the incident',
      mcp_arguments: { items: [{ title: '{{ run.id }}', details: '', active: false, count: 0 }] },
    },
  };
  definition.steps = [proposal];
  definition.edges = [{ from: TRIGGER, to: proposal.id }];
  const saved = normalized(definition);
  expect(saved.steps[0].config).toStrictEqual(proposal.config);
  expect(localIssues(saved, undefined)).toEqual([]);

  proposal.config = { action: 'mcp.call', mcp_tool: 'mcp_tickets_create', reason: '' };
  const viewer = normalized(definition);
  expect(viewer.steps[0].config).toStrictEqual(proposal.config);
  expect(localIssues(viewer, undefined)).toEqual([{ step: 'p', code: 'required', field: 'reason' }]);

  proposal.config = { action: 'diag.collect', device_id: 3, reason: 'Collect logs' };
  expect(normalized(definition).steps[0].config).toEqual({ ...proposal.config, params: {} });
});

it('validates a page slot against a compatible upstream query before saving', () => {
  const definition = emptyDefinition();
  const position = { x: 0, y: 0 };
  const template: PageTemplate = {
    key: 'metrics', version: 1, title: 'Metrics',
    entrypoints: ['workflow'], skills: [], blocks: [], cover: [], example: false,
    slots: [{ key: 'trend', label: 'Trend', required: true, sources: [{ kind: 'query_promql', pick: 'series' }] }],
  };
  const templates = new Map([[template.key, template]]);
  const query: StepOf<'query'> = {
    id: 'metrics_query', name: 'Query metrics', type: 'query', position,
    config: { tool: 'query_promql', args: { instant: false } },
  };
  const page: StepOf<'page'> = {
    id: 'page_1', name: 'Publish metrics', type: 'page', position,
    config: { template_key: template.key, bindings: {} },
  };
  definition.steps = [query, page];
  definition.edges = [{ from: TRIGGER, to: query.id }, { from: query.id, to: page.id }];

  expect(localIssues(definition, undefined, templates)).toEqual([
    { step: page.id, code: 'template_slot_required', field: 'bindings.trend', hint: 'Trend' },
  ]);

  page.config.bindings.trend = { ref: 'workflow_step:metrics_query', pick: 'series' };
  expect(localIssues(definition, undefined, templates)).toEqual([]);

  query.config.args.instant = true;
  expect(localIssues(definition, undefined, templates)).toEqual([
    { step: page.id, code: 'template_slot_mismatch', field: 'bindings.trend', hint: 'Trend' },
  ]);
});

it('only reuses upstream previews while the step and its inputs are still current', () => {
  const source: StepOf<'query'> = {
    id: 'src', name: 'Source', type: 'query', position: { x: 0, y: 0 },
    config: { tool: 'brief_activity', args: {} },
  };
  const before = {
    ...emptyDefinition(),
    steps: [source, { ...source, id: 'next' }, { ...source, id: 'other' }],
    edges: [{ from: 'src', to: 'next' }],
  };
  const cache = { src: 1, next: 2, other: 3 };
  const edit = (change: Partial<typeof source>) => ({ ...before, steps: [{ ...source, ...change }, ...before.steps.slice(1)] });
  expect(retainedStepTests(cache, before, edit({ position: { x: 5, y: 0 } }))).toEqual(cache);
  expect(retainedStepTests(cache, before, edit({ config: { tool: 'brief_activity', args: { minutes: 15 } } }))).toEqual({ other: 3 });
  expect(retainedStepTests(cache, before, before, 'src')).toEqual({ other: 3 });
  const removed = { ...before, steps: before.steps.slice(1), edges: [] };
  expect(retainedStepTests(retainedStepTests(cache, before, removed), removed, before)).toEqual({ other: 3 });
});
