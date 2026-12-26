import type { Edge as FlowEdge, Node as FlowNode } from '@xyflow/react';
import type { PageTemplate, TemplateSlot } from '../reports/types';
import type { AIConfig, CanvasNote, Catalog, ConditionOp, Definition, Edge, Issue, PageBinding, Position, Step, StepOf, StepType, Trigger, Workflow } from './api';

type WorkflowRevision = Pick<Workflow, 'id' | 'name' | 'enabled' | 'version' | 'updated_at'>;

/** New runs do not change the reviewed workflow. Renaming or moving a node can leave its version unchanged. */
export function sameRevision(reviewed: WorkflowRevision, current: WorkflowRevision | null | undefined) {
  return current?.id === reviewed.id && current.version === reviewed.version && current.updated_at === reviewed.updated_at
    && current.name === reviewed.name && current.enabled === reviewed.enabled;
}

export const workflowStepRefPrefix = 'workflow_step:';

/** The seven kinds of step, in the order the palette lists them. */
export const stepTypes: StepType[] = ['query', 'condition', 'ai', 'page', 'notify', 'propose', 'wait'];
export const ops: ConditionOp[] = ['eq', 'ne', 'contains', 'not_contains', 'gt', 'lt', 'empty', 'not_empty'];
export const unary = (op: ConditionOp) => op === 'empty' || op === 'not_empty';
export const severities = ['P1', 'P2', 'P3', 'P4'];
export const events = ['created', 'reopened', 'resolved'] as const;

export const TRIGGER = 'trigger';
export const NODE_W = 228;
/** Horizontal and vertical spacing when a step is placed for the user. */
export const GAP_X = 300;
export const GAP_Y = 128;

export const limits = {
  name: 80,
  steps: 40,
  inputs: 10,
  inputBytes: 4096,
  intervalMin: 5,
  intervalMax: 43200,
  waitMax: 86400,
  aiTimeoutMax: 900,
  concurrentMax: 5,
  dedupeMax: 1440,
  retryMaxAttempts: 3,
  retryMaxBackoff: 60,
  notesMax: 50,
  noteTitleMax: 120,
  noteTextMax: 2000,
} as const;

/** The longest a step of this type may be given: an AI step is capped lower than the rest. */
export const timeoutMax = (type: StepType) => (type === 'ai' ? limits.aiTimeoutMax : limits.waitMax);
export const inputName = /^[A-Za-z0-9_-]+$/;

/** Default timeout in seconds when a step leaves it empty. */
export function defaultTimeout(step: Step): number {
  switch (step.type) {
    case 'query': return 60;
    case 'condition': return 5;
    case 'ai': return 600;
    case 'page': return 60;
    case 'notify': return 180;
    case 'propose': return 86400;
    case 'wait': return (step.config.seconds || 0) + 30;
  }
}

/** What each step type outputs; the "insert reference" list offers these. */
export const outputFields: Record<StepType, string[]> = {
  query: ['summary', 'data'],
  condition: ['result', 'left', 'right'],
  ai: ['text', 'candidate', 'model', 'agent_run_id', 'tool_calls', 'status', 'stop_reason', 'page'],
  page: ['page_id', 'version', 'path'],
  notify: ['deliveries'],
  propose: ['request_id', 'existing', 'status', 'decided_by', 'decision_note', 'exit_code', 'error_text'],
  wait: ['seconds'],
};

export const incidentFields = ['id', 'title', 'severity', 'status', 'service', 'description', 'started_at'];

export function newStep(type: StepType, id: string, name: string, position: Position): Step {
  const base = { id, name, position };
  switch (type) {
    case 'query': return { ...base, type, config: { tool: '', args: {} } };
    case 'condition': return { ...base, type, config: { left: '', op: 'eq', right: '' } };
    case 'ai': return { ...base, type, config: { prompt: '' } };
    case 'page': return { ...base, type, config: { template_key: '', bindings: {} } };
    case 'notify': return { ...base, type, config: { channel_id: 0, title: '', text: '' } };
    case 'propose': return { ...base, type, config: { action: '', device_id: 0, params: {}, reason: '' } };
    case 'wait': return { ...base, type, config: { seconds: 60 } };
  }
}

/** The first free id of the form `query_1`, `query_2`, ... */
export function nextStepId(type: StepType, taken: Iterable<string>): string {
  const used = new Set(taken);
  for (let n = 1; ; n += 1) if (!used.has(`${type}_${n}`)) return `${type}_${n}`;
}

/**
 * What a JSON field of a query step holds while its text does not read as JSON (or, for the whole
 * argument list, as an object): the draft keeps the text, and saving is refused until it does.
 */
export class BadJson {
  constructor(readonly text: string) {}
}

export function emptyDefinition(): Definition {
  return { trigger: { type: 'manual', inputs: [], position: { x: 0, y: 0 } }, steps: [], edges: [] };
}

// ——— The definition on the canvas ———

export type TriggerData = { trigger: Trigger };
export type StepData = { step: Step };
export type TriggerNode = FlowNode<TriggerData, 'trigger'>;
export type StepNode = FlowNode<StepData, 'step'>;
export type WfNode = TriggerNode | StepNode;
export type WfEdge = FlowEdge<{ branch?: 'true' | 'false' }, 'wf'>;

const edgeId = (edge: Edge) => `${edge.from}>${edge.branch ?? ''}>${edge.to}`;

export function toEdge(edge: Edge): WfEdge {
  return { id: edgeId(edge), type: 'wf', source: edge.from, target: edge.to, sourceHandle: edge.branch ?? 'out', targetHandle: 'in', data: { branch: edge.branch } };
}

export function toFlow(def: Definition): { nodes: WfNode[]; edges: WfEdge[] } {
  const trigger: TriggerNode = { id: TRIGGER, type: 'trigger', position: def.trigger.position ?? { x: 0, y: 0 }, data: { trigger: def.trigger }, deletable: false };
  const steps: StepNode[] = def.steps.map(step => ({
    id: step.id,
    type: 'step',
    position: step.position ?? { x: 0, y: 0 },
    data: { step: step.type === 'query' && step.config.args == null ? { ...step, config: { ...step.config, args: {} } } : step },
  }));
  return { nodes: [trigger, ...steps], edges: def.edges.map(toEdge) };
}

const round = (position: Position) => ({ x: Math.round(position.x), y: Math.round(position.y) });

function cleanNote(note: CanvasNote): CanvasNote {
  const title = note.title?.trim();
  const text = note.text?.trim();
  const color = note.color?.trim();
  return {
    id: note.id,
    ...(title ? { title } : {}),
    ...(text ? { text } : {}),
    x: Math.round(note.x),
    y: Math.round(note.y),
    width: Math.max(120, Math.round(note.width)),
    height: Math.max(80, Math.round(note.height)),
    ...(color ? { color } : {}),
  };
}

/** Back from the canvas to a definition: positions come from the nodes; empty optional fields are dropped. */
export function fromFlow(
  nodes: WfNode[],
  edges: WfEdge[],
  extra: { max_concurrent?: number; dedupe_minutes?: number; notes?: CanvasNote[] },
): Definition {
  let trigger: Trigger = { type: 'manual', position: { x: 0, y: 0 } };
  const steps: Step[] = [];
  for (const node of nodes) {
    if (node.type === 'trigger') trigger = cleanTrigger({ ...node.data.trigger, position: round(node.position) });
    else steps.push(cleanStep({ ...node.data.step, position: round(node.position) }));
  }
  const notes = (extra.notes ?? []).map(cleanNote);
  return {
    trigger,
    steps,
    edges: edges.map(edge => ({ from: edge.source, to: edge.target, ...(edge.data?.branch ? { branch: edge.data.branch } : {}) })),
    ...(notes.length > 0 ? { notes } : {}),
    ...(extra.max_concurrent ? { max_concurrent: extra.max_concurrent } : {}),
    ...(extra.dedupe_minutes ? { dedupe_minutes: extra.dedupe_minutes } : {}),
  };
}

function cleanTrigger(trigger: Trigger): Trigger {
  const { type, position } = trigger;
  if (type === 'manual') return { type, inputs: trigger.inputs ?? [], position };
  if (type === 'schedule') {
    const cron = trigger.cron?.trim();
    const timezone = trigger.timezone?.trim();
    if (cron) return { type, cron, ...(timezone ? { timezone } : {}), position };
    return { type, interval_minutes: trigger.interval_minutes ?? 60, ...(timezone ? { timezone } : {}), position };
  }
  return { type, events: trigger.events ?? [], severities: trigger.severities ?? [], services: trigger.services ?? [], position };
}

function cleanStep(step: Step): Step {
  const out = { ...step } as Step;
  if (!out.timeout_seconds) delete out.timeout_seconds;
  if (step.type === 'propose' || step.type === 'wait' || !out.retry) {
    delete out.retry;
  } else {
    out.retry = {
      max_attempts: out.retry.max_attempts,
      backoff_seconds: out.retry.backoff_seconds,
    };
  }
  if (out.on_error !== 'continue') delete out.on_error;
  if (out.join_mode !== 'any') delete out.join_mode;
  if (step.type === 'ai') {
    const config: AIConfig = { prompt: step.config.prompt };
    if (step.config.skill) config.skill = step.config.skill;
    if (step.config.page) {
      config.page = step.config.page.template_key ? { template_key: step.config.page.template_key } : {};
    }
    return { ...out, type: 'ai', config };
  }
  if (step.type === 'page') {
    const bindings = Object.fromEntries(
      Object.entries(step.config.bindings ?? {})
        .filter(([, binding]) => binding && binding.ref.trim() !== '')
        .map(([slot, binding]) => [slot, binding.pick ? { ref: binding.ref, pick: binding.pick } : { ref: binding.ref }]),
    );
    return { ...out, type: 'page', config: { template_key: step.config.template_key, bindings } };
  }
  if (step.type === 'propose') {
    // The server takes only filled-in parameters: an empty value is refused, not ignored.
    const params = Object.fromEntries(Object.entries(step.config.params).filter(([, value]) => value.trim() !== ''));
    return { ...out, type: 'propose', config: { ...step.config, params } } as Step;
  }
  if (step.type === 'query') {
    if (step.config.args instanceof BadJson) return out;
    const args = Object.fromEntries(Object.entries(step.config.args).filter(([, value]) => value !== '' && value !== undefined));
    return { ...out, type: 'query', config: { ...step.config, args } } as Step;
  }
  return out;
}

// ——— The graph ———

const outgoing = (edges: Pick<Edge, 'from' | 'to'>[]) => {
  const map = new Map<string, string[]>();
  for (const edge of edges) map.set(edge.from, [...(map.get(edge.from) ?? []), edge.to]);
  return map;
};

/** Whether `to` can be reached from `from` along the edges. */
export function reaches(edges: Pick<Edge, 'from' | 'to'>[], from: string, to: string): boolean {
  const next = outgoing(edges);
  const seen = new Set<string>();
  const stack = [from];
  while (stack.length) {
    const id = stack.pop()!;
    if (id === to) return true;
    if (seen.has(id)) continue;
    seen.add(id);
    stack.push(...(next.get(id) ?? []));
  }
  return false;
}

/** The steps that run before `id`, directly or not, nearest first. */
export function ancestorsOf(edges: Pick<Edge, 'from' | 'to'>[], id: string): string[] {
  const into = new Map<string, string[]>();
  for (const edge of edges) into.set(edge.to, [...(into.get(edge.to) ?? []), edge.from]);
  const order: string[] = [];
  const seen = new Set<string>([id]);
  const queue = [...(into.get(id) ?? [])];
  while (queue.length) {
    const current = queue.shift()!;
    if (seen.has(current)) continue;
    seen.add(current);
    if (current !== TRIGGER) order.push(current);
    queue.push(...(into.get(current) ?? []));
  }
  return order;
}

function hasCycle(def: Definition): boolean {
  const next = outgoing(def.edges);
  const state = new Map<string, 1 | 2>();
  const visit = (id: string): boolean => {
    if (state.get(id) === 1) return true;
    if (state.get(id) === 2) return false;
    state.set(id, 1);
    for (const to of next.get(id) ?? []) if (visit(to)) return true;
    state.set(id, 2);
    return false;
  };
  return [TRIGGER, ...def.steps.map(step => step.id)].some(visit);
}

const blank = (value: unknown) => value === undefined || value === null || (typeof value === 'string' && value.trim() === '');

/** Compatible pick selectors a query step can supply to a template slot (mirrors server validatePage). */
export function compatibleSlotPicks(slot: TemplateSlot, queryStep: StepOf<'query'>): string[] {
  const tool = queryStep.config.tool;
  if (!tool) return [];
  const rawInstant = queryStep.config.args?.instant;
  const resolvedInstant = typeof rawInstant === 'boolean';
  const instantVal = resolvedInstant ? rawInstant : false;
  const picks: string[] = [];
  for (const choice of slot.sources) {
    if (choice.kind !== tool && choice.kind !== '*') continue;
    if (tool === 'query_promql' && choice.pick !== '' && choice.pick !== 'count') {
      const rangePick =
        choice.pick === 'series' ||
        choice.pick === 'histogram' ||
        choice.pick.startsWith('series.');
      const ok = (!resolvedInstant && rawInstant !== undefined) || instantVal !== rangePick;
      if (!ok) continue;
    }
    if (!picks.includes(choice.pick)) picks.push(choice.pick);
  }
  return picks;
}

/**
 * What can be told before asking the server: nothing to run, required fields left empty, a loop,
 * steps nothing leads to. The server checks everything again and has the last word.
 */
export function localIssues(def: Definition, catalog: Catalog | undefined, templatesByKey?: Map<string, PageTemplate>): Issue[] {
  const issues: Issue[] = [];
  const add = (step: string, code: string, field?: string, hint?: string) => issues.push({ step, code, ...(field ? { field } : {}), ...(hint ? { hint } : {}) });
  const byID = new Map(def.steps.map(step => [step.id, step]));
  const { trigger } = def;
  if (trigger.type === 'incident' && !trigger.events?.length) add('', 'required', 'events');
  if (trigger.type === 'schedule') {
    const cron = trigger.cron?.trim() ?? '';
    if (cron) {
      if (trigger.interval_minutes) add('', 'bad_interval', 'interval_minutes');
      if (cron.split(/\s+/).length !== 5) add('', 'bad_cron', 'cron');
    } else {
      const minutes = trigger.interval_minutes ?? 0;
      if (!Number.isInteger(minutes) || minutes < limits.intervalMin || minutes > limits.intervalMax) add('', 'bad_interval', 'interval_minutes');
    }
  }
  if (trigger.type === 'manual' && (trigger.inputs ?? []).some(name => !inputName.test(name))) add('', 'bad_input_name', 'inputs');
  // 0 or empty is the default; anything else is a whole number in range.
  const within = (value: number | undefined, max: number) => value === undefined || (Number.isInteger(value) && value >= 0 && value <= max);
  if (!within(def.max_concurrent, limits.concurrentMax)) add('', 'bad_concurrent', 'max_concurrent');
  if (!within(def.dedupe_minutes, limits.dedupeMax)) add('', 'bad_dedupe', 'dedupe_minutes');
  if ((def.notes?.length ?? 0) > limits.notesMax) add('', 'bad_notes', 'notes');
  if (def.steps.length === 0) add('', 'no_steps');
  if (def.steps.length > limits.steps) add('', 'too_many_steps');

  for (const step of def.steps) {
    const required = (value: unknown, field: string) => { if (blank(value)) add(step.id, 'required', field); };
    if (blank(step.name)) add(step.id, 'required', 'name');
    if (!within(step.timeout_seconds, timeoutMax(step.type))) add(step.id, 'bad_timeout', 'timeout_seconds');
    if (step.retry) {
      if (step.type === 'propose' || step.type === 'wait') {
        add(step.id, 'bad_retry', 'retry');
      } else {
        const attempts = step.retry.max_attempts;
        const backoff = step.retry.backoff_seconds;
        if (!Number.isInteger(attempts) || attempts < 1 || attempts > limits.retryMaxAttempts) add(step.id, 'bad_retry', 'retry.max_attempts');
        if (!Number.isInteger(backoff) || backoff < 1 || backoff > limits.retryMaxBackoff) add(step.id, 'bad_retry', 'retry.backoff_seconds');
      }
    }
    if (step.on_error && step.on_error !== 'fail' && step.on_error !== 'continue') add(step.id, 'bad_on_error', 'on_error');
    if (step.join_mode && step.join_mode !== 'all' && step.join_mode !== 'any') add(step.id, 'bad_join_mode', 'join_mode');
    switch (step.type) {
      case 'query': {
        required(step.config.tool, 'tool');
        const { args } = step.config;
        if (args instanceof BadJson) { add(step.id, 'bad_args', 'args'); break; }
        for (const [name, value] of Object.entries(args)) if (value instanceof BadJson) add(step.id, 'bad_json', `args.${name}`);
        const tool = catalog?.tools.find(item => item.name === step.config.tool);
        for (const name of tool?.schema.required ?? []) required(args[name], `args.${name}`);
        break;
      }
      case 'condition':
        required(step.config.left, 'left');
        if (!unary(step.config.op)) required(step.config.right, 'right');
        break;
      case 'ai':
        required(step.config.prompt, 'prompt');
        if (step.config.page?.template_key && templatesByKey && templatesByKey.size > 0 && !templatesByKey.has(step.config.page.template_key)) {
          add(step.id, 'template_not_found', 'page.template_key');
        }
        break;
      case 'page': {
        required(step.config.template_key, 'template_key');
        const key = step.config.template_key;
        if (!key || !templatesByKey || templatesByKey.size === 0) break;
        const tpl = templatesByKey.get(key);
        if (!tpl) {
          add(step.id, 'template_not_found', 'template_key');
          break;
        }
        const before = new Set(ancestorsOf(def.edges, step.id));
        const bindings = step.config.bindings ?? {};
        for (const slot of tpl.slots) {
          const binding = bindings[slot.key];
          if (!binding || blank(binding.ref)) {
            if (slot.required) add(step.id, 'template_slot_required', `bindings.${slot.key}`, slot.label_key ?? slot.label);
            continue;
          }
          if (!binding.ref.startsWith(workflowStepRefPrefix)) {
            add(step.id, 'unknown_ref', `bindings.${slot.key}`);
            continue;
          }
          const targetId = binding.ref.slice(workflowStepRefPrefix.length);
          const source = byID.get(targetId);
          if (!before.has(targetId) || !source || source.type !== 'query') {
            add(step.id, 'unknown_ref', `bindings.${slot.key}`);
            continue;
          }
          const picks = compatibleSlotPicks(slot, source);
          if (picks.length === 0 || (binding.pick && !picks.includes(binding.pick))) {
            add(step.id, 'template_slot_mismatch', `bindings.${slot.key}`, slot.label_key ?? slot.label);
          }
        }
        break;
      }
      case 'notify':
        if (!step.config.channel_id) add(step.id, 'required', 'channel_id');
        required(step.config.title, 'title');
        required(step.config.text, 'text');
        break;
      case 'propose': {
        required(step.config.action, 'action');
        if (step.config.device_id === 0 || blank(step.config.device_id)) add(step.id, 'required', 'device_id');
        required(step.config.reason, 'reason');
        const action = catalog?.actions.find(item => item.id === step.config.action);
        for (const param of action?.params ?? []) if (param.required) required(step.config.params[param.name], `params.${param.name}`);
        break;
      }
      case 'wait':
        if (!Number.isInteger(step.config.seconds) || step.config.seconds < 1 || step.config.seconds > limits.waitMax) add(step.id, 'bad_seconds', 'seconds');
        break;
    }
  }

  if (hasCycle(def)) add('', 'cycle');
  else for (const step of def.steps) if (!reaches(def.edges, TRIGGER, step.id)) add(step.id, 'unreachable');
  return issues;
}

/** The issue that belongs to a field: the field itself or something inside it ("args.query" under "args"). */
export function issueFor(issues: Issue[], field: string): Issue | undefined {
  return issues.find(issue => issue.field === field || issue.field?.startsWith(`${field}.`));
}

// ——— References ———

export const refText = (path: string) => `{{ ${path} }}`;

/** "{{ steps.logs.output.summary }}" reads as "logs.summary" on a card. */
export function plainRefs(text: string): string {
  return text.replace(/\{\{\s*([^}]*?)\s*\}\}/g, (_, path: string) => `‹${path.replace(/^steps\.([^.]+)\.output\./, '$1.').replace(/^trigger\./, '')}›`);
}

// ——— Comparing definitions ———

const withoutPosition = <T extends { position?: Position }>(item: T) => { const { position: _position, ...rest } = item; return rest; };

/** A definition as text without visual-only fields (positions and canvas notes): two definitions with the same text are the same version. */
export function contentOf(def: Definition): string {
  const { notes: _notes, ...rest } = def;
  return JSON.stringify({ ...rest, trigger: withoutPosition(def.trigger), steps: def.steps.map(withoutPosition) });
}

/** A definition as the canvas would save it, so one from the server compares equal to the same one from the editor. */
export const normalized = (def: Definition) => {
  const flow = toFlow(def);
  return fromFlow(flow.nodes, flow.edges, {
    max_concurrent: def.max_concurrent,
    dedupe_minutes: def.dedupe_minutes,
    notes: def.notes,
  });
};

/** Duplicates selected step nodes (never the trigger), offsetting their positions and preserving internal edges. */
export function duplicateSelection(
  nodes: WfNode[],
  edges: WfEdge[],
  selectedIds: Iterable<string>,
): { nodes: WfNode[]; edges: WfEdge[]; duplicatedIds: string[] } {
  const selected = new Set(selectedIds);
  const toCopy = nodes.filter((node): node is StepNode => node.type === 'step' && selected.has(node.id));
  if (toCopy.length === 0) return { nodes, edges, duplicatedIds: [] };
  const stepCount = nodes.filter(node => node.type === 'step').length;
  const budget = Math.max(0, limits.steps - stepCount);
  const allowed = toCopy.slice(0, budget);
  if (allowed.length === 0) return { nodes, edges, duplicatedIds: [] };

  const taken = new Set(nodes.map(node => node.id));
  const idMap = new Map<string, string>();
  const clones: StepNode[] = allowed.map(node => {
    const nextId = nextStepId(node.data.step.type, taken);
    taken.add(nextId);
    idMap.set(node.id, nextId);
    const position = { x: Math.round(node.position.x + 40), y: Math.round(node.position.y + 40) };
    const clonedStep = structuredClone(node.data.step);
    clonedStep.id = nextId;
    clonedStep.position = position;
    return {
      id: nextId,
      type: 'step',
      position,
      selected: true,
      data: { step: clonedStep },
    };
  });

  const clonedEdges: WfEdge[] = [];
  for (const edge of edges) {
    const from = idMap.get(edge.source);
    const to = idMap.get(edge.target);
    if (from && to) clonedEdges.push(toEdge({ from, to, branch: edge.data?.branch }));
  }

  return {
    nodes: [...nodes.map(node => (node.selected ? { ...node, selected: false } : node)), ...clones],
    edges: [...edges, ...clonedEdges],
    duplicatedIds: clones.map(node => node.id),
  };
}

/** Splices a new step directly onto an existing edge, preserving the edge's condition branch on the incoming side. */
export function spliceStepOnEdge(
  nodes: WfNode[],
  edges: WfEdge[],
  edgeIdToSplice: string,
  type: StepType,
  name: string,
): { nodes: WfNode[]; edges: WfEdge[]; insertedId: string } | null {
  const edge = edges.find(item => item.id === edgeIdToSplice);
  if (!edge) return null;
  const stepCount = nodes.filter(node => node.type === 'step').length;
  if (stepCount >= limits.steps) return null;
  const src = nodes.find(node => node.id === edge.source);
  const dst = nodes.find(node => node.id === edge.target);
  const position: Position = src && dst
    ? { x: Math.round((src.position.x + dst.position.x) / 2), y: Math.round((src.position.y + dst.position.y) / 2) }
    : { x: 240, y: 0 };
  const id = nextStepId(type, nodes.map(node => node.id));
  const inserted: StepNode = {
    id,
    type: 'step',
    position,
    selected: true,
    data: { step: newStep(type, id, name, position) },
  };
  const incoming = toEdge({ from: edge.source, to: id, branch: edge.data?.branch });
  const outgoingEdge = toEdge({ from: id, to: edge.target, branch: type === 'condition' ? 'true' : undefined });
  return {
    nodes: [...nodes.map(node => (node.selected ? { ...node, selected: false } : node)), inserted],
    edges: [...edges.filter(item => item.id !== edgeIdToSplice), incoming, outgoingEdge],
    insertedId: id,
  };
}

/**
 * Creates a new step at `position`, selects it, and connects `sourceId -> newStep`,
 * preserving the condition branch (`true` / `false`) when dragged from a condition handle.
 */
export function connectNewStepFromHandle(
  nodes: WfNode[],
  edges: WfEdge[],
  sourceId: string,
  sourceHandleId: string | null | undefined,
  type: StepType,
  name: string,
  position: Position,
): { nodes: WfNode[]; edges: WfEdge[]; createdId: string } | null {
  const source = nodes.find(node => node.id === sourceId);
  if (!source) return null;
  const stepCount = nodes.filter(node => node.type === 'step').length;
  if (stepCount >= limits.steps) return null;
  const id = nextStepId(type, nodes.map(node => node.id));
  const pos = round(position);
  const created: StepNode = {
    id,
    type: 'step',
    position: pos,
    selected: true,
    data: { step: newStep(type, id, name, pos) },
  };
  const isCondition = source.type === 'step' && source.data.step.type === 'condition';
  const branch: 'true' | 'false' | undefined = isCondition
    ? (sourceHandleId === 'false' ? 'false' : 'true')
    : undefined;
  const edge = toEdge({ from: sourceId, to: id, branch });
  return {
    nodes: [...nodes.map(node => (node.selected ? { ...node, selected: false } : node)), created],
    edges: [...edges, edge],
    createdId: id,
  };
}

/** Source kinds injected by platform/incident/report runtime rather than callable workflow query tools. */
const nonToolSourceKinds = new Set([
  'platform',
  'postmortem',
  'postmortem_actions',
  'postmortem_disposal',
  'report',
  'incident',
  'inspection_run',
  'health',
  'security',
]);

/**
 * Resolves the best callable read-only tool + pick selector for a template slot given the workflow catalog.
 * Returns null if the slot can only be satisfied by platform/incident context or unavailable tools.
 */
export function resolveScaffoldSource(
  slot: TemplateSlot,
  catalog: Catalog | undefined,
): { tool: string; pick: string } | null {
  const availableTools = catalog ? new Set(catalog.tools.map(tool => tool.name)) : null;
  for (const source of slot.sources) {
    if (!source.kind || nonToolSourceKinds.has(source.kind)) continue;
    if (source.kind === '*') {
      const firstTool = catalog?.tools[0]?.name ?? '';
      if (firstTool) return { tool: firstTool, pick: source.pick ?? '' };
      continue;
    }
    if (availableTools === null || availableTools.has(source.kind)) {
      return { tool: source.kind, pick: source.pick ?? '' };
    }
  }
  return null;
}

/**
 * Classifies unbound page slots for auto-scaffolding:
 * - `scaffoldableSlots`: unbound slots that can be satisfied by an existing upstream query or a callable catalog tool
 *   (prioritizing unbound required slots; falling back to unbound optional slots when no unbound required slots remain).
 * - `platformOnlyRequired`: unbound required slots that rely on incident/platform context and cannot be created as query steps.
 */
export function analyzePageScaffold(
  pageStep: StepOf<'page'>,
  template: PageTemplate,
  catalog: Catalog | undefined,
  upstreamQueries: StepOf<'query'>[],
): { scaffoldableSlots: TemplateSlot[]; platformOnlyRequired: TemplateSlot[] } {
  const bindings = pageStep.config.bindings ?? {};
  const isUnbound = (slot: TemplateSlot) => !bindings[slot.key]?.ref?.trim();
  const isScaffoldable = (slot: TemplateSlot) =>
    upstreamQueries.some(q => compatibleSlotPicks(slot, q).length > 0) ||
    resolveScaffoldSource(slot, catalog) !== null;

  const unboundRequired = template.slots.filter(slot => slot.required && isUnbound(slot));
  const scaffoldableRequired = unboundRequired.filter(isScaffoldable);
  const platformOnlyRequired = unboundRequired.filter(slot => !isScaffoldable(slot));

  if (unboundRequired.length > 0) {
    return { scaffoldableSlots: scaffoldableRequired, platformOnlyRequired };
  }

  const scaffoldableOptional = template.slots.filter(slot => !slot.required && isUnbound(slot) && isScaffoldable(slot));
  return { scaffoldableSlots: scaffoldableOptional, platformOnlyRequired: [] };
}

/**
 * Automatically creates compatible upstream query nodes for unbound scaffoldable slots of a `page` step,
 * deduplicating shared tools (reusing existing or newly created compatible queries), removes any redundant
 * direct `trigger -> page` shortcut edge when upstream queries are inserted, and binds each slot.
 */
export function scaffoldPageQueries(
  pageStep: StepOf<'page'>,
  nodes: WfNode[],
  edges: WfEdge[],
  template: PageTemplate,
  catalog: Catalog | undefined,
  labelForSlot: (slot: TemplateSlot) => string,
): { nodes: WfNode[]; edges: WfEdge[]; createdCount: number; boundCount: number } {
  const byId = new Map(nodes.filter((n): n is StepNode => n.type === 'step').map(n => [n.id, n.data.step]));
  const rawEdges = edges.map(e => ({ from: e.source, to: e.target }));
  const upstreamQueries = ancestorsOf(rawEdges, pageStep.id)
    .map(id => byId.get(id))
    .filter((s): s is StepOf<'query'> => s?.type === 'query');

  const { scaffoldableSlots } = analyzePageScaffold(pageStep, template, catalog, upstreamQueries);
  const candidateQueries: StepOf<'query'>[] = [...upstreamQueries];
  const taken = new Set(nodes.map(n => n.id));
  const nextBindings: Record<string, PageBinding> = { ...(pageStep.config.bindings ?? {}) };
  const newNodes: StepNode[] = [];
  const newEdges: WfEdge[] = [];
  let createdCount = 0;
  let boundCount = 0;
  let stepCount = nodes.filter(n => n.type === 'step').length;

  const pageNode = nodes.find(n => n.id === pageStep.id);
  const baseX = Math.max(240, (pageNode?.position.x ?? 480) - GAP_X);
  const baseY = pageNode?.position.y ?? 0;

  for (const slot of scaffoldableSlots) {
    if (nextBindings[slot.key]?.ref?.trim()) continue;

    // 1. Prefer an existing or already-scaffolded compatible query node (deduplicating shared tools like brief_activity).
    const existing = candidateQueries.find(q => compatibleSlotPicks(slot, q).length > 0);
    if (existing) {
      const picks = compatibleSlotPicks(slot, existing);
      const pick = picks[0] ?? '';
      nextBindings[slot.key] = pick
        ? { ref: `${workflowStepRefPrefix}${existing.id}`, pick }
        : { ref: `${workflowStepRefPrefix}${existing.id}` };
      boundCount += 1;
      continue;
    }

    if (stepCount >= limits.steps) break;

    // 2. Choose the first callable read-only tool source available in the catalog.
    const chosen = resolveScaffoldSource(slot, catalog);
    if (!chosen) continue;

    const id = nextStepId('query', taken);
    taken.add(id);
    stepCount += 1;
    const position: Position = { x: baseX, y: baseY + createdCount * GAP_Y };
    const args: Record<string, unknown> = {};
    if (chosen.tool === 'query_promql' && chosen.pick && chosen.pick !== 'count') {
      const rangePick = chosen.pick === 'series' || chosen.pick === 'histogram' || chosen.pick.startsWith('series.');
      args.instant = !rangePick;
    }
    const queryStep: StepOf<'query'> = {
      id,
      type: 'query',
      name: labelForSlot(slot) || chosen.tool,
      position,
      config: { tool: chosen.tool, args },
    };
    candidateQueries.push(queryStep);
    newNodes.push({ id, type: 'step', position, data: { step: queryStep } });
    newEdges.push(toEdge({ from: TRIGGER, to: id }), toEdge({ from: id, to: pageStep.id }));
    nextBindings[slot.key] = chosen.pick
      ? { ref: `${workflowStepRefPrefix}${id}`, pick: chosen.pick }
      : { ref: `${workflowStepRefPrefix}${id}` };
    createdCount += 1;
    boundCount += 1;
  }

  const updatedNodes: WfNode[] = nodes.map(node => {
    if (node.id !== pageStep.id || node.type !== 'step' || node.data.step.type !== 'page') return node;
    return {
      ...node,
      data: {
        step: {
          ...node.data.step,
          config: { ...node.data.step.config, bindings: nextBindings },
        },
      },
    };
  });

  // Remove now-redundant direct `trigger -> page` shortcut edge once upstream query nodes bridge them.
  const baseEdges = newNodes.length > 0
    ? edges.filter(edge => !(edge.source === TRIGGER && edge.target === pageStep.id))
    : edges;

  return {
    nodes: [...updatedNodes, ...newNodes],
    edges: [...baseEdges, ...newEdges],
    createdCount,
    boundCount,
  };
}

export interface DefinitionDiff {
  added: Set<string>;
  removed: Step[];
  changed: Set<string>;
  trigger: boolean;
  edges: boolean;
}

/** What a new definition changes against the one that runs now: steps added, removed and changed, and the trigger or wiring. */
export function diffDefinitions(before: Definition, after: Definition): DefinitionDiff {
  const old = new Map(before.steps.map(step => [step.id, JSON.stringify(withoutPosition(step))]));
  const ids = new Set(after.steps.map(step => step.id));
  const added = new Set<string>();
  const changed = new Set<string>();
  for (const step of after.steps) {
    const was = old.get(step.id);
    if (was === undefined) added.add(step.id);
    else if (was !== JSON.stringify(withoutPosition(step))) changed.add(step.id);
  }
  const edgeKey = (def: Definition) => JSON.stringify(def.edges.map(edgeId).sort());
  const triggerKey = (def: Definition) => JSON.stringify([withoutPosition(def.trigger), def.max_concurrent, def.dedupe_minutes]);
  return {
    added,
    changed,
    removed: before.steps.filter(step => !ids.has(step.id)),
    trigger: triggerKey(before) !== triggerKey(after),
    edges: edgeKey(before) !== edgeKey(after),
  };
}

/** A dry run consumes its ancestors' outputs. Edits and re-tests only retire the affected branch. */
export function retainedStepTests<T>(cache: Record<string, T>, before: Definition, after: Definition, rerun?: string): Record<string, T> {
  if (!Object.keys(cache).length) return cache;
  const dirty = new Set<string>();
  if (rerun) dirty.add(rerun);
  if (before !== after) {
    const diff = diffDefinitions(before, after);
    if (diff.trigger) return {};
    for (const id of diff.changed) dirty.add(id);
    for (const step of diff.removed) dirty.add(step.id);
    if (diff.edges) {
      const old = new Set(before.edges.map(edgeId));
      const next = new Set(after.edges.map(edgeId));
      for (const edge of before.edges) if (!next.has(edgeId(edge))) dirty.add(edge.to);
      for (const edge of after.edges) if (!old.has(edgeId(edge))) dirty.add(edge.to);
    }
  }
  if (!dirty.size) return cache;
  const children = outgoing(after.edges);
  // Set iteration visits newly added descendants once, including in an incomplete cyclic draft.
  for (const id of dirty) for (const child of children.get(id) ?? []) dirty.add(child);
  return Object.fromEntries(Object.entries(cache).filter(([id]) => !dirty.has(id)));
}
