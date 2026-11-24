import { expect, it } from 'vitest';
import type { PageTemplate } from '../reports/types';
import type { StepOf } from './api';
import { emptyDefinition, localIssues, normalized, TRIGGER } from './model';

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
