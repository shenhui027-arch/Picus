import { timelineOrder } from './timelineOrder';
import { formatPercent, formatPercentLiteral } from '../lib/format';
import { evaluateSafeExpr } from './safeExpr';
import { snapWhatIfValue, whatIfGrid } from './whatIfGrid';
import capabilities from './components.json';

/**
 * Interfaces (A2UI v1.0) in assistant replies. The model shows one by calling the show_ui tool with the
 * interface's components (and the initial data its inputs are bound to); the server has checked them
 * against the catalog, and each successful call is drawn from its step. What the person does with an
 * interface comes back as their next message: a fenced `a2ui-action` block.
 */

export const catalogId: string = capabilities.catalogId;

/** Typed platform navigation intents supported by ActionBar items (strictly in-app governed routes). */
export const actionIntents = [
  'topology_focus',
  'open_approvals',
  'open_silences',
  'open_workflows',
  'open_incident',
] as const;

export type ActionIntent = (typeof actionIntents)[number];

const safeTopologyTarget = /^[A-Za-z0-9][A-Za-z0-9_.:@-]{0,127}$/;
const safeIncidentTarget = /^[1-9]\d{0,15}$/;

export function isValidActionIntent(intent: unknown, target?: unknown): intent is ActionIntent {
  if (typeof intent !== 'string' || !(actionIntents as readonly string[]).includes(intent)) return false;
  switch (intent as ActionIntent) {
    case 'topology_focus':
      return typeof target === 'string' && safeTopologyTarget.test(target) && !target.includes('..');
    case 'open_incident':
      return typeof target === 'string' && safeIncidentTarget.test(target);
    case 'open_approvals':
    case 'open_silences':
    case 'open_workflows':
      return target === undefined;
  }
}

export function resolveActionIntentPath(intent: ActionIntent, target?: string): string | null {
  if (!isValidActionIntent(intent, target)) return null;
  switch (intent) {
    case 'topology_focus':
      return `/topology?focus=${encodeURIComponent(target!)}`;
    case 'open_approvals':
      return '/approvals';
    case 'open_silences':
      return '/incidents?view=silences';
    case 'open_workflows':
      return '/workflows';
    case 'open_incident':
      return `/incidents/${target!}`;
  }
}

/** The surface every show_ui call draws: each call has a renderer of its own. */
const surfaceId = 'ui';

/** One protocol message as the processor takes it. */
export type A2uiMessage = { version: '1.0' } & Record<string, unknown>;

export type Json = Record<string, unknown>;

export const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value);

/** The arguments of a show_ui call. */
export type SnapshotFailure = 'query_failed' | 'invalid_series' | 'unit_conflict';

export interface UiArgs {
  components: Json[];
  data?: Json;
  panel_id?: string;
  presentation?: { version: 1; snapshots: Json; operations?: Json; bindings?: Json; failures?: Record<string, SnapshotFailure>; service_rankings?: Json; ranking_conflicts?: string[]; scope_conflicts?: string[] };
}

// A pending shape is ephemeral. Never interpret it as a checked argument,
// or pass any of its other fields to the renderer. A preview may carry both
// already-validated components and the next in-flight component's shape.
export type UiPreview = (UiArgs & { pending?: string }) | { pending: string; components?: never };

export function readPreview(value: unknown): UiPreview | null {
  if (!isObject(value)) return null;
  const pending = typeof value.pending === 'string' && capabilities.components.includes(value.pending)
    ? value.pending
    : undefined;
  const args = uiArgs(value);
  if (args) return pending ? { ...args, pending } : args;
  return pending ? { pending } : null;
}

/** The arguments of a show_ui step, or null when they are not an interface. */
export function uiArgs(value: unknown): UiArgs | null {
  if (!isObject(value) || !Array.isArray(value.components) || value.components.length === 0) return null;
  const components = value.components.filter(isObject);
  if (!components.length) return null;
  const args: UiArgs = { components, data: isObject(value.data) ? value.data : undefined };
  if (typeof value.panel_id === 'string' && value.panel_id.trim()) args.panel_id = value.panel_id;
  const p = value.presentation;
  if (isObject(p) && p.version === capabilities.presentationVersion && isObject(p.snapshots)) {
    args.presentation = { version: 1, snapshots: p.snapshots };
    if (isObject(p.operations)) args.presentation.operations = p.operations;
    if (isObject(p.bindings)) args.presentation.bindings = p.bindings;
    if (isObject(p.service_rankings)) args.presentation.service_rankings = p.service_rankings;
    if (isObject(p.failures)) {
      args.presentation.failures = Object.fromEntries(Object.entries(p.failures).map(([key, reason]) =>
        [key, reason === 'invalid_series' || reason === 'unit_conflict' ? reason : 'query_failed'] as const));
    }
    if (Array.isArray(p.scope_conflicts)) {
      args.presentation.scope_conflicts = p.scope_conflicts.filter((id): id is string => typeof id === 'string' && !!id.trim());
    }
    if (Array.isArray(p.ranking_conflicts)) {
      args.presentation.ranking_conflicts = p.ranking_conflicts.filter((id): id is string => typeof id === 'string' && !!id.trim());
    }
  }
  return args;
}

/** A live surface gets only new or changed definitions, never another create
 * or an empty update when its final checked tree matches the last frame. */
export function surfaceMessages(args: UiArgs, previous?: UiArgs): A2uiMessage[] {
  const messages: A2uiMessage[] = [];
  let components = args.components;
  if (!previous) {
    messages.push({ version: '1.0', createSurface: { surfaceId, catalogId } });
  } else {
    const known = new Map(previous.components.map(c => [c.id, JSON.stringify(c)]));
    components = components.filter(c => known.get(c.id) !== JSON.stringify(c));
  }
  if (components.length) messages.push({ version: '1.0', updateComponents: { surfaceId, components } });
  if (args.data && JSON.stringify(args.data) !== JSON.stringify(previous?.data)) {
    messages.push({ version: '1.0', updateDataModel: { surfaceId, value: args.data } });
  }
  return messages;
}

/** The component names the interface uses, for checking them against the catalog before rendering. */
export function componentNames(args: UiArgs): string[] {
  return [...new Set(args.components.map(c => (typeof c.component === 'string' ? c.component : '')))];
}

/** Media must come from the console's own site: a path such as /api/v1/…, or for an image an embedded picture. */
export function mediaAllowed(args: UiArgs): boolean {
  const local = (url: string) => url.startsWith('/') && !url.startsWith('//') && !/[\s\\]/.test(url);
  return args.components.every(c => {
    if (!['Image', 'Video', 'AudioPlayer'].includes(String(c.component))) return true;
    const url = c.url;
    if (typeof url !== 'string') return false;
    if (c.component === 'Video' && 'posterUrl' in c && (typeof c.posterUrl !== 'string' || !local(c.posterUrl))) return false;
    const picture = c.component === 'Image' && /^data:image\/(?:png|jpeg|gif|webp);base64,/.test(url);
    return local(url) || picture;
  });
}

/** The components that open a modal: clicking one opens the modal and sends nothing. */
export function modalTriggers(args: UiArgs): Set<string> {
  return new Set(args.components.flatMap(c => (c.component === 'Modal' && typeof c.trigger === 'string' ? [c.trigger] : [])));
}

export function reportUnit(unit: string | undefined, gauge: boolean): string | undefined {
  const u = unit?.trim().toLowerCase();
  if (!u) return gauge ? '%' : undefined;
  if (u === 'percent' || u === 'pct') return '%';
  if (u === 'ratio') return u;
  if (u === 'seconds' || u === 'second' || u === 'sec') return 's';
  if (u === 'milliseconds') return 'ms';
  return unit?.trim();
}

export function formatWhatIfNumber(value: number | null, unit?: string, exact = false): string {
  if (value === null || !Number.isFinite(value)) return '—';
  // Preserve every selectable digit in control labels. Metric display rounds
  // independently of the full-precision value used for thresholds and freezing.
  const formatted = exact ? String(value) : String(Number(value.toFixed(Math.abs(value) >= 100 ? 1 : 2)));
  const suffix = reportUnit(unit, false) ?? '';
  if (!suffix) return formatted;
  return suffix === '%' ? `${formatted}%` : `${formatted} ${suffix}`;
}

export function exactReading(value: number | null, unit = ''): string {
  if (value === null) return '—';
  const { reading, suffix } = statReading(String(value), unit);
  return reading + suffix;
}

export function statReading(value: string, unit = '') {
  const reading = value.trim() || '—';
  const suffix = reportUnit(unit, false) ?? '';
  if (reading.endsWith('%')) {
    const formatted = formatPercentLiteral(reading);
    return { reading: formatted.slice(0, -1), suffix: '%' };
  }
  if (suffix === '%' || suffix === 'ratio') {
    const raw = Number(reading);
    if (!Number.isFinite(raw)) return { reading, suffix: '' };
    const percent = formatPercent(raw, suffix === 'ratio' ? 'ratio' : 'percent');
    return { reading: (reading.startsWith('+') ? '+' : '') + percent.slice(0, -1), suffix: '%' };
  }
  if (reading === '—' || reading.endsWith(suffix) || reading.endsWith(unit.trim())) return { reading, suffix: '' };
  return { reading, suffix };
}

export function tableReading(value: string, column: string): string {
  const text = value.trim() || '—';
  // A column unit already labels each value, including cells that carry their own %.
  const percent = /(?:^|[^\d.])[%％]$|[(（\[]\s*[%％]\s*[)）\]]$/.test(column.trim());
  if (percent && /^[+-]?(?:\d+(?:\.\d+)?|\.\d+)\s*[%％]?$/.test(text)) {
    return statReading(text.replace(/[%％]$/, ''), '%').reading;
  }
  return formatPercentLiteral(text);
}

/** The readable text of an interface, for when it cannot be shown. */
export function uiText(args: UiArgs): string {
  const lines: string[] = [];
  const cell = (value: unknown) => (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean' ? String(value) : '');
  for (const c of args.components) {
    switch (c.component) {
      case 'Text':
      case 'Badge':
        if (cell(c.text)) lines.push(cell(c.text));
        break;
      case 'Chart':
      case 'Topology':
      case 'Diagram':
      case 'Section':
        if (cell(c.title)) lines.push(cell(c.title));
        break;
      case 'Summary':
      case 'Callout':
        lines.push([cell(c.title), cell(c.text)].filter(Boolean).join('：'));
        break;
      case 'CodeBlock':
        lines.push(cell(c.code));
        break;
      case 'Steps':
      case 'Timeline':
        if (Array.isArray(c.items)) {
          const items = c.items.filter(isObject);
          const ordered = c.component === 'Timeline' ? timelineOrder(items).map(i => items[i]) : items;
          lines.push(ordered.map(item => `- ${[cell(item.time), cell(item.title)].filter(Boolean).join(' ')}`).join('\n'));
        }
        break;
      case 'BarList':
        if (Array.isArray(c.items)) {
          const rows = c.items.filter(isObject).sort((a, b) => Number(b.value) - Number(a.value)).slice(0, typeof c.limit === 'number' ? c.limit : 8);
          lines.push(rows.map(item => {
            const { reading, suffix } = statReading(cell(item.value), cell(c.unit));
            return `- ${cell(item.label)}: ${reading}${suffix}`;
          }).join('\n'));
        }
        break;
      case 'Stat': {
        const { reading, suffix } = statReading(cell(c.value), cell(c.unit));
        if (cell(c.label)) lines.push(`${cell(c.label)}: ${reading}${suffix}`);
        break;
      }
      case 'KeyValue':
        if (Array.isArray(c.items)) lines.push(c.items.filter(isObject).map(item => `- ${cell(item.label)}: ${formatPercentLiteral(cell(item.value).trim()) || '—'}`).join('\n'));
        break;
      case 'Table':
        if (Array.isArray(c.columns) && Array.isArray(c.rows)) {
          const columns = c.columns.map(cell);
          lines.push([columns.join('\t'), ...c.rows.filter(Array.isArray).map(row => row.map((v, i) => tableReading(cell(v), columns[i] ?? '')).join('\t'))].join('\n'));
        }
        break;
      case 'ViewSwitch': {
        const optionLabels = Array.isArray(c.options)
          ? c.options.filter(isObject).map(opt => cell(opt.label)).filter(Boolean)
          : [];
        const head = [cell(c.title), optionLabels.join(' / ')].filter(Boolean).join('：');
        if (head) lines.push(head);
        break;
      }
      case 'CompareCard': {
        const header = [cell(c.title), [cell(c.leftLabel), cell(c.rightLabel)].filter(Boolean).join(' → ')].filter(Boolean).join('（') +
          (cell(c.title) && (cell(c.leftLabel) || cell(c.rightLabel)) ? '）' : '');
        const rows = Array.isArray(c.items)
          ? c.items.filter(isObject).map(item => {
              const unit = cell(item.unit);
              const fmt = (v: unknown) => {
                const raw = cell(v).trim();
                if (!raw) return '—';
                if (unit) {
                  const { reading, suffix } = statReading(raw, unit);
                  return reading + suffix;
                }
                return formatPercentLiteral(raw) || '—';
              };
              const delta = cell(item.delta).trim();
              return `- ${cell(item.label)}: ${fmt(item.left)} → ${fmt(item.right)}${delta ? ` (${delta})` : ''}`;
            })
          : [];
        const parts = [header, ...rows, cell(c.summary)].filter(Boolean);
        if (parts.length) lines.push(parts.join('\n'));
        break;
      }
      case 'ActionBar': {
        const items = Array.isArray(c.items)
          ? c.items.filter(isObject).map(item => `- ${[cell(item.label), cell(item.detail)].filter(Boolean).join('：')}`)
          : [];
        const parts = [cell(c.title), ...items].filter(Boolean);
        if (parts.length) lines.push(parts.join('\n'));
        break;
      }
      case 'WhatIf': {
        const vars: Record<string, number> = Object.create(null);
        const controls = Array.isArray(c.controls) ? c.controls.filter(isObject) : [];
        for (const ctrl of controls) {
          const { key, min, max, step, value } = ctrl;
          if (typeof key !== 'string' || typeof min !== 'number' || typeof max !== 'number'
            || typeof value !== 'number' || !Number.isFinite(value) || value < min || value > max
            || (step !== undefined && typeof step !== 'number')) continue;
          const grid = whatIfGrid({ min, max, step });
          if (grid) vars[key] = snapWhatIfValue(grid, value);
        }
        const metrics = Array.isArray(c.metrics)
          ? c.metrics.filter(isObject).map(m => {
              const val = typeof m.expr === 'string' ? evaluateSafeExpr(m.expr, vars) : null;
              return `- ${cell(m.label)}: ${formatWhatIfNumber(val, cell(m.unit))}`;
            })
          : [];
        const parts = [[cell(c.title), cell(c.subtitle)].filter(Boolean).join('：'), ...metrics, cell(c.note)].filter(Boolean);
        if (parts.length) lines.push(parts.join('\n'));
        break;
      }
      case 'VisualCanvas': {
        const text = [cell(c.title), cell(c.subtitle), cell(c.caption)].filter(Boolean).join('：');
        if (text) lines.push(text);
        break;
      }
    }
  }
  return lines.filter(Boolean).join('\n\n');
}

/** What the person did with an interface, as their message carries it. */
export interface UiAction {
  name: string;
  /** What the button said it does, or its label. */
  label: string;
  context: Record<string, unknown>;
  source?: {
    step_id: number;
    component_id: string;
    panel_id?: string;
    evidence: { component_id: string; source: string; start: number; end: number }[];
  };
}

function isSource(value: unknown): value is NonNullable<UiAction['source']> {
  return isObject(value) && Number.isSafeInteger(value.step_id) && typeof value.component_id === 'string' &&
    (value.panel_id === undefined || typeof value.panel_id === 'string') &&
    Array.isArray(value.evidence) && value.evidence.every(e => isObject(e) &&
      typeof e.component_id === 'string' && typeof e.source === 'string' && Number.isSafeInteger(e.start) && Number.isSafeInteger(e.end));
}

const actionOpen = '```a2ui-action\n';

/** The message that reports `action` to the conversation. */
export function actionMessage(action: UiAction): string {
  return `${actionOpen}${JSON.stringify(action)}\n\`\`\``;
}

/** The action a user message reports, or null for a message that was typed. */
export function parseAction(content: string): UiAction | null {
  const text = content.trim();
  if (!text.startsWith(actionOpen) || !text.endsWith('```')) return null;
  try {
    const value: unknown = JSON.parse(text.slice(actionOpen.length, -3));
    if (!isObject(value) || typeof value.name !== 'string') return null;
    return {
      name: value.name,
      ...(isSource(value.source) && { source: value.source }),
      label: typeof value.label === 'string' ? value.label : value.name,
      context: isObject(value.context) ? value.context : {},
    };
  } catch {
    return null;
  }
}
