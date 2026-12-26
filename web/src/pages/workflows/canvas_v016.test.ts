import { describe, expect, it } from 'vitest';
import type { PageTemplate } from '../reports/types';
import type { Catalog, Definition, StepOf } from './api';
import { createHistory, pushHistory, redoHistory, undoHistory } from './history';
import { autoLayoutGraph } from './layout';
import {
  analyzePageScaffold,
  connectNewStepFromHandle,
  contentOf,
  duplicateSelection,
  emptyDefinition,
  inputName,
  localIssues,
  NODE_W,
  normalized,
  scaffoldPageQueries,
  spliceStepOnEdge,
  toFlow,
  TRIGGER,
} from './model';

describe('autoLayoutGraph', () => {
  it('lays out a branching DAG left-to-right with true branch above false branch and no overlaps', () => {
    const def: Definition = {
      trigger: { type: 'manual', position: { x: 0, y: 0 } },
      steps: [
        { id: 'q1', name: 'Query', type: 'query', position: { x: 0, y: 0 }, config: { tool: 'get_service_overview', args: {} } },
        { id: 'cond_1', name: 'Check', type: 'condition', position: { x: 0, y: 0 }, config: { left: '{{ steps.q1.output.summary }}', op: 'not_empty', right: '' } },
        { id: 'false_step', name: 'False path', type: 'wait', position: { x: 0, y: 0 }, config: { seconds: 10 } },
        { id: 'true_step', name: 'True path', type: 'ai', position: { x: 0, y: 0 }, config: { prompt: 'analyze' } },
        { id: 'join_step', name: 'Join', type: 'notify', position: { x: 0, y: 0 }, join_mode: 'any', config: { channel_id: 1, title: 'Hi', text: 'Done' } },
      ],
      edges: [
        { from: TRIGGER, to: 'q1' },
        { from: 'q1', to: 'cond_1' },
        { from: 'cond_1', to: 'false_step', branch: 'false' },
        { from: 'cond_1', to: 'true_step', branch: 'true' },
        { from: 'true_step', to: 'join_step' },
        { from: 'false_step', to: 'join_step' },
      ],
    };

    const flow = toFlow(def);
    const laidOut = autoLayoutGraph(flow.nodes, flow.edges);
    const pos = new Map(laidOut.map(n => [n.id, n.position]));

    expect(pos.get(TRIGGER)!.x).toBeLessThan(pos.get('q1')!.x);
    expect(pos.get('q1')!.x).toBeLessThan(pos.get('cond_1')!.x);
    expect(pos.get('cond_1')!.x).toBeLessThan(pos.get('true_step')!.x);
    expect(pos.get('true_step')!.x).toBe(pos.get('false_step')!.x);
    expect(pos.get('true_step')!.y).toBeLessThan(pos.get('false_step')!.y);
    expect(pos.get('true_step')!.x).toBeLessThan(pos.get('join_step')!.x);

    // Ensure no two cards overlap.
    for (let i = 0; i < laidOut.length; i += 1) {
      for (let j = i + 1; j < laidOut.length; j += 1) {
        const a = laidOut[i].position;
        const b = laidOut[j].position;
        const overlaps = Math.abs(a.x - b.x) < NODE_W && Math.abs(a.y - b.y) < 80;
        expect(overlaps).toBe(false);
      }
    }
  });
});

describe('history stack', () => {
  it('supports undo, redo, branch clearing, and drag coalescing', () => {
    let h = createHistory({ x: 0 });
    h = pushHistory(h, { x: 10 });
    h = pushHistory(h, { x: 20 }, { coalesce: true });
    h = pushHistory(h, { x: 30 }, { coalesce: true });

    // Coalesced moves collapse into a single undoable step from 0 -> 30.
    expect(h.past).toEqual([{ x: 0 }]);
    expect(h.present).toEqual({ x: 30 });

    h = undoHistory(h);
    expect(h.present).toEqual({ x: 0 });
    expect(h.future).toEqual([{ x: 30 }]);

    h = redoHistory(h);
    expect(h.present).toEqual({ x: 30 });

    h = undoHistory(h);
    h = pushHistory(h, { x: 99 });
    expect(h.future).toEqual([]);
    expect(h.present).toEqual({ x: 99 });
  });
});

describe('v0.1.6 model helpers & validation', () => {
  it('ignores notes and position-only changes in contentOf', () => {
    const base: Definition = {
      trigger: { type: 'schedule', cron: '30 8 * * *', timezone: 'Asia/Shanghai', position: { x: 0, y: 0 } },
      steps: [{ id: 'q1', name: 'Query', type: 'query', position: { x: 200, y: 0 }, config: { tool: 'brief_activity', args: {} } }],
      edges: [{ from: TRIGGER, to: 'q1' }],
    };
    const visualEdit: Definition = {
      ...base,
      trigger: { ...base.trigger, position: { x: 40, y: 80 } },
      steps: [{ ...base.steps[0], position: { x: 360, y: 120 } }],
      notes: [{ id: 'n1', title: 'Stage 1', text: 'Collect metrics', x: 10, y: 10, width: 240, height: 120, color: 'accent' }],
    };
    expect(contentOf(normalized(base))).toBe(contentOf(normalized(visualEdit)));
  });

  it('validates cron, retry constraints, on_error, and join_mode', () => {
    const def: Definition = {
      trigger: { type: 'schedule', cron: 'invalid cron', position: { x: 0, y: 0 } },
      steps: [
        {
          id: 'p1',
          name: 'Propose',
          type: 'propose',
          position: { x: 200, y: 0 },
          retry: { max_attempts: 2, backoff_seconds: 5 },
          config: { action: 'restart', device_id: 1, params: {}, reason: 'test' },
        },
        {
          id: 'q1',
          name: 'Query',
          type: 'query',
          position: { x: 200, y: 100 },
          retry: { max_attempts: 5, backoff_seconds: 120 },
          on_error: 'continue',
          join_mode: 'any',
          config: { tool: 'brief_activity', args: {} },
        },
      ],
      edges: [{ from: TRIGGER, to: 'p1' }, { from: TRIGGER, to: 'q1' }],
    };
    const issues = localIssues(def, undefined);
    expect(issues.some(i => i.code === 'bad_cron')).toBe(true);
    expect(issues.some(i => i.step === 'p1' && i.code === 'bad_retry')).toBe(true);
    expect(issues.some(i => i.step === 'q1' && i.field === 'retry.max_attempts')).toBe(true);
    expect(issues.some(i => i.step === 'q1' && i.field === 'retry.backoff_seconds')).toBe(true);
  });

  it('splices a step onto a condition edge while preserving the condition branch', () => {
    const def: Definition = {
      trigger: { type: 'manual', position: { x: 0, y: 0 } },
      steps: [
        { id: 'c1', name: 'Cond', type: 'condition', position: { x: 200, y: 0 }, config: { left: '1', op: 'eq', right: '1' } },
        { id: 'w1', name: 'Wait', type: 'wait', position: { x: 600, y: 0 }, config: { seconds: 10 } },
      ],
      edges: [{ from: TRIGGER, to: 'c1' }, { from: 'c1', to: 'w1', branch: 'false' }],
    };
    const flow = toFlow(def);
    const branchEdge = flow.edges.find(e => e.source === 'c1' && e.target === 'w1')!;
    const spliced = spliceStepOnEdge(flow.nodes, flow.edges, branchEdge.id, 'query', 'Query');
    expect(spliced).not.toBeNull();
    expect(spliced!.edges.some(e => e.source === 'c1' && e.target === spliced!.insertedId && e.data?.branch === 'false')).toBe(true);
    expect(spliced!.edges.some(e => e.source === spliced!.insertedId && e.target === 'w1')).toBe(true);
  });

  it('duplicates selected steps (ignoring trigger) and preserves internal edges', () => {
    const def: Definition = {
      trigger: { type: 'manual', position: { x: 0, y: 0 } },
      steps: [
        { id: 'query_1', name: 'Q1', type: 'query', position: { x: 200, y: 0 }, config: { tool: 'brief_activity', args: {} } },
        { id: 'wait_1', name: 'W1', type: 'wait', position: { x: 400, y: 0 }, config: { seconds: 30 } },
      ],
      edges: [{ from: TRIGGER, to: 'query_1' }, { from: 'query_1', to: 'wait_1' }],
    };
    const flow = toFlow(def);
    const dup = duplicateSelection(flow.nodes, flow.edges, [TRIGGER, 'query_1', 'wait_1']);
    expect(dup.duplicatedIds).toEqual(['query_2', 'wait_2']);
    expect(dup.edges.some(e => e.source === 'query_2' && e.target === 'wait_2')).toBe(true);
  });

  it('scaffolds compatible upstream queries for unbound required page slots', () => {
    const template: PageTemplate = {
      key: 'daily_brief',
      version: 1,
      title: 'Daily Brief',
      entrypoints: ['workflow'],
      skills: [],
      blocks: [],
      cover: [],
      example: false,
      slots: [
        { key: 'trend', label: 'CPU Trend', required: true, sources: [{ kind: 'query_promql', pick: 'series' }] },
        { key: 'alerts', label: 'Active Alerts', required: true, sources: [{ kind: 'list_alerts', pick: '' }] },
        { key: 'notes', label: 'Optional Notes', required: false, sources: [{ kind: 'brief_activity', pick: '' }] },
      ],
    };
    const catalog: Catalog = {
      tools: [
        { name: 'query_promql', description: 'PromQL', schema: {} },
        { name: 'list_alerts', description: 'Alerts', schema: {} },
      ],
      actions: [],
      channels: [],
    };
    const def = emptyDefinition();
    const pageStep: StepOf<'page'> = {
      id: 'page_1',
      name: 'Daily page',
      type: 'page',
      position: { x: 600, y: 0 },
      config: { template_key: template.key, bindings: {} },
    };
    def.steps = [pageStep];
    def.edges = [{ from: TRIGGER, to: 'page_1' }];
    const flow = toFlow(def);

    const scaffolded = scaffoldPageQueries(pageStep, flow.nodes, flow.edges, template, catalog, s => s.label ?? s.key);
    expect(scaffolded.createdCount).toBe(2);
    expect(scaffolded.boundCount).toBe(2);

    const updatedPage = scaffolded.nodes.find(n => n.id === 'page_1')!;
    expect(updatedPage.type).toBe('step');
    if (updatedPage.type === 'step' && updatedPage.data.step.type === 'page') {
      expect(updatedPage.data.step.config.bindings.trend?.pick).toBe('series');
      expect(updatedPage.data.step.config.bindings.alerts?.ref).toMatch(/^workflow_step:query_/);
      expect(updatedPage.data.step.config.bindings.notes).toBeUndefined();
    }
    const promNode = scaffolded.nodes.find(n => n.type === 'step' && n.data.step.type === 'query' && n.data.step.config.tool === 'query_promql');
    expect(promNode).toBeDefined();
    if (promNode?.type === 'step' && promNode.data.step.type === 'query') {
      expect(promNode.data.step.config.args.instant).toBe(false);
    }
    // Direct trigger -> page shortcut edge is removed once upstream queries bridge trigger -> query -> page.
    expect(scaffolded.edges.some(e => e.source === TRIGGER && e.target === 'page_1')).toBe(false);
  });

  it('deduplicates shared query tools (e.g. daily-health-brief brief_activity) and removes direct trigger -> page edge', () => {
    const template: PageTemplate = {
      key: 'daily-health-brief',
      version: 2,
      title: 'Daily Health Brief',
      entrypoints: ['scheduled_workflow'],
      skills: [],
      blocks: [],
      cover: [],
      example: false,
      slots: [
        { key: 'alerts', label: 'Alerts', required: true, sources: [{ kind: 'brief_activity', pick: 'alerts' }] },
        { key: 'active_incidents', label: 'Active Incidents', required: true, sources: [{ kind: 'brief_activity', pick: 'active_incidents' }] },
        { key: 'approvals', label: 'Approvals', required: true, sources: [{ kind: 'brief_activity', pick: 'approvals' }] },
        { key: 'incidents', label: 'Incident Trend', required: true, sources: [{ kind: 'brief_activity', pick: 'categories' }] },
        { key: 'services', label: 'Services', required: true, sources: [{ kind: 'get_service_overview', pick: 'rows' }] },
        { key: 'waterline', label: 'Disk Waterline', required: true, sources: [{ kind: 'brief_host_disk', pick: 'categories' }] },
      ],
    };
    const catalog: Catalog = {
      tools: [
        { name: 'brief_activity', description: 'Activity', schema: {} },
        { name: 'get_service_overview', description: 'Services', schema: {} },
        { name: 'brief_host_disk', description: 'Disk', schema: {} },
      ],
      actions: [],
      channels: [],
    };
    const def = emptyDefinition();
    const pageStep: StepOf<'page'> = {
      id: 'page_1',
      name: 'Daily Brief',
      type: 'page',
      position: { x: 600, y: 0 },
      config: { template_key: template.key, bindings: {} },
    };
    def.steps = [pageStep];
    def.edges = [{ from: TRIGGER, to: 'page_1' }];
    const flow = toFlow(def);

    const scaffolded = scaffoldPageQueries(pageStep, flow.nodes, flow.edges, template, catalog, s => s.label ?? s.key);
    expect(scaffolded.createdCount).toBe(3);
    expect(scaffolded.boundCount).toBe(6);

    const briefNodes = scaffolded.nodes.filter(
      n => n.type === 'step' && n.data.step.type === 'query' && n.data.step.config.tool === 'brief_activity',
    );
    expect(briefNodes).toHaveLength(1);
    const sharedBriefRef = `workflow_step:${briefNodes[0].id}`;

    const updatedPage = scaffolded.nodes.find(n => n.id === 'page_1')!;
    if (updatedPage.type === 'step' && updatedPage.data.step.type === 'page') {
      expect(updatedPage.data.step.config.bindings.alerts).toEqual({ ref: sharedBriefRef, pick: 'alerts' });
      expect(updatedPage.data.step.config.bindings.active_incidents).toEqual({ ref: sharedBriefRef, pick: 'active_incidents' });
      expect(updatedPage.data.step.config.bindings.approvals).toEqual({ ref: sharedBriefRef, pick: 'approvals' });
      expect(updatedPage.data.step.config.bindings.incidents).toEqual({ ref: sharedBriefRef, pick: 'categories' });
      expect(updatedPage.data.step.config.bindings.services?.pick).toBe('rows');
      expect(updatedPage.data.step.config.bindings.waterline?.pick).toBe('categories');
    }

    // Direct trigger -> page_1 shortcut edge is removed; only 3x2 = 6 clean DAG edges remain.
    expect(scaffolded.edges.some(e => e.source === TRIGGER && e.target === 'page_1')).toBe(false);
    expect(scaffolded.edges).toHaveLength(6);
  });

  it('scaffolds optional-only templates like service-health while skipping platform-only slots', () => {
    const serviceHealth: PageTemplate = {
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
        { key: 'error_rate', label: 'Error Rate', required: false, sources: [{ kind: 'query_promql', pick: 'series' }, { kind: 'platform', pick: 'series' }] },
        { key: 'error_groups', label: 'Error Groups', required: false, sources: [{ kind: 'query_promql', pick: 'vector.topk' }, { kind: 'platform', pick: 'categories' }] },
        { key: 'logs', label: 'Logs', required: false, sources: [{ kind: 'query_logql', pick: 'lines' }] },
        { key: 'actions', label: 'Actions', required: false, sources: [{ kind: 'platform', pick: 'actions' }] },
      ],
    };
    const catalog: Catalog = {
      tools: [
        { name: 'query_promql', description: 'PromQL', schema: {} },
        { name: 'query_logql', description: 'LogQL', schema: {} },
      ],
      actions: [],
      channels: [],
    };
    const def = emptyDefinition();
    const pageStep: StepOf<'page'> = {
      id: 'page_1',
      name: 'Service Health',
      type: 'page',
      position: { x: 600, y: 0 },
      config: { template_key: serviceHealth.key, bindings: {} },
    };
    def.steps = [pageStep];
    def.edges = [{ from: TRIGGER, to: 'page_1' }];
    const flow = toFlow(def);

    const analysis = analyzePageScaffold(pageStep, serviceHealth, catalog, []);
    expect(analysis.platformOnlyRequired).toEqual([]);
    expect(analysis.scaffoldableSlots.map(s => s.key)).toEqual(['qps', 'error_rate', 'error_groups', 'logs']);

    const scaffolded = scaffoldPageQueries(pageStep, flow.nodes, flow.edges, serviceHealth, catalog, s => s.label ?? s.key);
    // 1 range query_promql (shared by qps + error_rate) + 1 instant query_promql (error_groups) + 1 query_logql (logs) = 3 nodes.
    expect(scaffolded.createdCount).toBe(3);
    expect(scaffolded.boundCount).toBe(4);
    expect(scaffolded.edges.some(e => e.source === TRIGGER && e.target === 'page_1')).toBe(false);

    const updatedPage = scaffolded.nodes.find(n => n.id === 'page_1')!;
    if (updatedPage.type === 'step' && updatedPage.data.step.type === 'page') {
      expect(updatedPage.data.step.config.bindings.scope).toBeUndefined();
      expect(updatedPage.data.step.config.bindings.actions).toBeUndefined();
      expect(updatedPage.data.step.config.bindings.qps?.ref).toBe(updatedPage.data.step.config.bindings.error_rate?.ref);
      expect(updatedPage.data.step.config.bindings.error_groups?.ref).not.toBe(updatedPage.data.step.config.bindings.qps?.ref);
      expect(updatedPage.data.step.config.bindings.logs?.pick).toBe('lines');
    }
  });

  it('treats platform/incident-context-only required slots (e.g. incident-postmortem) as non-scaffoldable', () => {
    const postmortem: PageTemplate = {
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
        { key: 'metric', label: 'Metric', required: false, sources: [{ kind: 'query_promql', pick: 'series' }] },
      ],
    };
    const catalog: Catalog = {
      tools: [{ name: 'query_promql', description: 'PromQL', schema: {} }],
      actions: [],
      channels: [],
    };
    const def = emptyDefinition();
    const pageStep: StepOf<'page'> = {
      id: 'page_1',
      name: 'Postmortem',
      type: 'page',
      position: { x: 600, y: 0 },
      config: { template_key: postmortem.key, bindings: {} },
    };
    def.steps = [pageStep];
    def.edges = [{ from: TRIGGER, to: 'page_1' }];
    const flow = toFlow(def);

    const analysis = analyzePageScaffold(pageStep, postmortem, catalog, []);
    expect(analysis.scaffoldableSlots).toEqual([]);
    expect(analysis.platformOnlyRequired.map(s => s.key)).toEqual(['postmortem', 'timeline']);

    const scaffolded = scaffoldPageQueries(pageStep, flow.nodes, flow.edges, postmortem, catalog, s => s.label ?? s.key);
    expect(scaffolded.createdCount).toBe(0);
    expect(scaffolded.boundCount).toBe(0);
    expect(scaffolded.edges).toEqual(flow.edges);
  });

  it('connectNewStepFromHandle creates a selected step at drop coordinates, preserves condition branches, and works with undo history', () => {
    const def: Definition = {
      trigger: { type: 'manual', position: { x: 0, y: 0 } },
      steps: [
        { id: 'cond_1', name: 'Check', type: 'condition', position: { x: 240, y: 0 }, config: { left: '1', op: 'eq', right: '1' } },
      ],
      edges: [{ from: TRIGGER, to: 'cond_1' }],
    };
    const flow = toFlow(def);
    let h = createHistory(flow);

    // Drag from condition false handle onto empty canvas
    const falseDrop = connectNewStepFromHandle(
      h.present.nodes,
      h.present.edges,
      'cond_1',
      'false',
      'notify',
      'Notify',
      { x: 540.4, y: 180.6 },
    );
    expect(falseDrop).not.toBeNull();
    expect(falseDrop!.createdId).toBe('notify_1');
    const createdFalse = falseDrop!.nodes.find(n => n.id === 'notify_1')!;
    expect(createdFalse.position).toEqual({ x: 540, y: 181 });
    expect(createdFalse.selected).toBe(true);
    expect(
      falseDrop!.edges.some(e => e.source === 'cond_1' && e.target === 'notify_1' && e.data?.branch === 'false'),
    ).toBe(true);

    h = pushHistory(h, { nodes: falseDrop!.nodes, edges: falseDrop!.edges });

    // Drag from condition true handle onto empty canvas
    const trueDrop = connectNewStepFromHandle(
      h.present.nodes,
      h.present.edges,
      'cond_1',
      'true',
      'query',
      'Query',
      { x: 540, y: -40 },
    );
    expect(trueDrop).not.toBeNull();
    expect(
      trueDrop!.edges.some(e => e.source === 'cond_1' && e.target === trueDrop!.createdId && e.data?.branch === 'true'),
    ).toBe(true);
    // Previously selected node is deselected; only the newly created node is selected.
    expect(trueDrop!.nodes.filter(n => n.selected).map(n => n.id)).toEqual([trueDrop!.createdId]);

    h = pushHistory(h, { nodes: trueDrop!.nodes, edges: trueDrop!.edges });
    h = undoHistory(h);
    expect(h.present.nodes.some(n => n.id === trueDrop!.createdId)).toBe(false);
    expect(h.present.nodes.some(n => n.id === 'notify_1')).toBe(true);
  });

  it('accepts hyphens in manual trigger input names matching backend validation', () => {
    expect(inputName.test('service-name')).toBe(true);
    expect(inputName.test('env_prod-01')).toBe(true);
    expect(inputName.test('bad name')).toBe(false);
    expect(inputName.test('bad.name')).toBe(false);

    const def: Definition = {
      trigger: { type: 'manual', inputs: ['service-name', 'target_env-1'], position: { x: 0, y: 0 } },
      steps: [{ id: 'w1', name: 'Wait', type: 'wait', position: { x: 200, y: 0 }, config: { seconds: 10 } }],
      edges: [{ from: TRIGGER, to: 'w1' }],
    };
    expect(localIssues(def, undefined)).toEqual([]);
  });
});
