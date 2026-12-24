import { hashKey } from '@tanstack/react-query';
import { z } from 'zod';
import { diagramSchema, validDiagramLinks } from '../../../genui/diagramData';
import { isObject } from '../../../genui/format';
import type { DiagramProps, TimelineItem } from '../../../genui/host';
import type { StepItem } from '../../../genui/layout';
import { readOperation, type Operation } from '../../../genui/OperationFigureData';
import { clampCanvasHeight, isSafeCanvasSpec } from '../../../genui/VisualCanvasView';
import type { TableBlockData } from '../types';

export type FrozenFigure =
  | { component: 'OpsView'; operation: Operation }
  | ({ component: 'Diagram' | 'Topology' } & DiagramProps)
  | { component: 'Steps'; items: StepItem[] }
  | { component: 'Timeline'; items: TimelineItem[] }
  | { component: 'KeyValue'; items: { label: string; value: unknown }[] }
  | { component: 'Stat'; label: string; value: unknown; unit?: string; tone?: 'good' | 'warn' | 'bad' | 'neutral' }
  | {
      component: 'VisualCanvas';
      title: string;
      subtitle?: string;
      caption?: string;
      height?: number;
      html: string;
      css?: string;
      script?: string;
    };

export function isTableOnlyFrozenFigure(figure: unknown): boolean {
  return isObject(figure) && (figure.component === 'CompareCard' || figure.component === 'WhatIf');
}

export function isExportedCanvasSummary(figure: unknown): boolean {
  return isObject(figure) && figure.component === 'VisualCanvas' && figure.html === undefined;
}

const text = z.string().nullish();
const cell = z.union([z.number(), z.string(), z.boolean(), z.null()]);
const tone = z.enum(['good', 'warn', 'bad', 'neutral']);
const stepRows = z.array(z.object({ c1: z.enum(['done', 'current', 'pending', 'failed']).nullish(), c2: z.string(), c3: text }));
const timelineRows = z.array(z.object({ c1: z.string(), c2: z.string(), c3: text, c4: z.union([tone, z.literal('info')]).nullish() }));
const kvRows = z.array(z.object({ c1: z.string(), c2: cell }));
const statRow = z.object({ c1: z.string(), c2: cell, c3: text, c4: tone.nullish() });

function sameCell(cell: unknown, value: unknown) {
  if (cell === value) return true;
  if (typeof cell !== 'string' || typeof value === 'string') return false;
  if (value === null) return cell === 'null' || cell === '<nil>';
  try {
    // Labels and sample arrays are serialized in a single visible cell. JSONB
    // may reorder object properties without changing those visible values.
    return hashKey([JSON.parse(cell)]) === hashKey([value]);
  } catch {
    return false;
  }
}

function hasDetails(cell: unknown, record: Record<string, unknown>, fields: string[]) {
  return fields.every(key => record[key] === undefined || typeof cell === 'string' &&
    cell.split(' · ').some(part => part === key + '=' + String(record[key])));
}

// The canonical table, shared by selections and exports, must still identify
// every displayed mark. An old or incomplete snapshot falls back to its table.
export function readFrozenFigure(data: TableBlockData): FrozenFigure | undefined {
  const figure = (data as { figure?: unknown })?.figure;
  const { columns, rows } = data ?? {};
  if (!isObject(figure) || !Array.isArray(columns) || !columns.length || !Array.isArray(rows) || !rows.length ||
    (data.total !== undefined && data.total !== rows.length) || !rows.every(isObject) ||
    !columns.every((c, i) => c?.key === 'c' + (i + 1))) return;
  const matches = (...names: string[]) => columns.length === names.length && names.every((name, i) => columns[i].label === name);
  const component = figure.component;
  switch (component) {
    case 'OpsView': {
      const op = readOperation(figure.operation);
      if (!op || op.items.length !== rows.length) return;
      const visible = new Map(columns.map(c => [c.label, c.key]));
      if (!op.items.every((item, i) => {
        const details = rows[i].c6;
        return Object.entries(item).every(([key, value]) => {
          const column = visible.get(key);
          if (column) return sameCell(rows[i][column], value);
          return visible.get('details') === 'c6' && typeof details === 'string' &&
            details.split(' · ').some(part => part.startsWith(key + '=') && sameCell(part.slice(key.length + 1), value));
        });
      })) return;
      return { component, operation: op };
    }
    case 'Diagram':
    case 'Topology': {
      if (!matches('type', 'id', 'label', 'from', 'to', 'details')) return;
      const graph = diagramSchema.safeParse(figure);
      if (!graph.success || !validDiagramLinks(graph.data)) return;
      const { nodes, edges, direction } = graph.data;
      if (rows.length !== nodes.length + edges.length ||
        !nodes.every((node, i) => rows[i].c1 === 'node' && rows[i].c2 === node.id && rows[i].c3 === node.label &&
          hasDetails(rows[i].c6, node, ['kind', 'sub', 'group', 'status'])) ||
        !edges.every((edge, i) => {
          const row = rows[nodes.length + i];
          return row.c1 === 'edge' && row.c4 === edge.from && row.c5 === edge.to && (row.c3 ?? '') === (edge.label ?? '') &&
            hasDetails(row.c6, edge, ['dashed', 'status']);
        })) return;
      return { component, nodes, edges, direction };
    }
    case 'Steps': {
      const parsed = stepRows.safeParse(rows);
      if (parsed.success && matches('state', 'title', 'detail')) return { component,
        items: parsed.data.map(r => ({ state: r.c1 ?? undefined, title: r.c2, detail: r.c3 ?? undefined })) };
      break;
    }
    case 'Timeline': {
      const parsed = timelineRows.safeParse(rows);
      if (parsed.success && matches('time', 'title', 'detail', 'tone')) return { component,
        items: parsed.data.map(r => ({ time: r.c1, title: r.c2, detail: r.c3 ?? undefined, tone: r.c4 ?? undefined })) };
      break;
    }
    case 'KeyValue': {
      const parsed = kvRows.safeParse(rows);
      if (parsed.success && matches('label', 'value')) return { component,
        items: parsed.data.map(r => ({ label: r.c1, value: r.c2 })) };
      break;
    }
    case 'Stat': {
      const parsed = statRow.safeParse(rows[0]);
      if (parsed.success && matches('label', 'value', 'unit', 'tone') && rows.length === 1) return { component,
        label: parsed.data.c1, value: parsed.data.c2, unit: parsed.data.c3 ?? undefined, tone: parsed.data.c4 ?? undefined };
      break;
    }
    case 'VisualCanvas': {
      if (!matches('field', 'value')) return;
      const title = typeof figure.title === 'string' ? figure.title.trim() : '';
      const html = typeof figure.html === 'string' ? figure.html : '';
      if (!title || !html.trim()) return;
      const subtitle = figure.subtitle === undefined ? undefined : typeof figure.subtitle === 'string' ? figure.subtitle.trim() || undefined : null;
      const caption = figure.caption === undefined ? undefined : typeof figure.caption === 'string' ? figure.caption.trim() || undefined : null;
      const css = figure.css === undefined ? undefined : typeof figure.css === 'string' ? figure.css : null;
      const script = figure.script === undefined ? undefined : typeof figure.script === 'string' ? figure.script : null;
      if (subtitle === null || caption === null || css === null || script === null) return;
      if (figure.height !== undefined && (typeof figure.height !== 'number' || !Number.isFinite(figure.height))) return;
      if (!isSafeCanvasSpec({ html, css, script })) return;
      const expected: [string, string][] = [['title', title]];
      if (subtitle) expected.push(['subtitle', subtitle]);
      if (caption) expected.push(['caption', caption]);
      if (rows.length !== expected.length || !expected.every(([k, v], i) => rows[i].c1 === k && rows[i].c2 === v)) return;
      return {
        component,
        title,
        subtitle,
        caption,
        height: figure.height !== undefined ? clampCanvasHeight(figure.height) : undefined,
        html,
        css,
        script,
      };
    }
  }
}
