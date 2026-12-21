import { graphRanks } from '../../app/genui/graph';
import { eventTime, numeric, operationOrder, scalar, stateOf, unitOf, type Operation } from '../../genui/OperationFigureData';
import { escapeXml, formatPercent } from '../../lib/format';
import { layoutLayered } from '../topology/map/layoutLayered';
import type { DiagramProps } from '../../genui/host';
import { readFrozenFigure } from './blocks/frozenFigureData';
import { formatExportInstant } from './format';
import { REPORT_PALETTE as ink } from './layoutTokens';
import type { ResolvedBlock, TableBlockData } from './types';

// Portable primitives only. Never copy the live DOM, IDs, links, labels maps
// or user-provided SVG markup into the file. The complete table follows.
function canvas(width: number, height: number, content: string) {
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}" font-family="Calibri, Microsoft YaHei, sans-serif" font-size="15" fill="${ink.text}">${content}</svg>`;
  return { width, height, svg };
}

function compact(text: string, limit: number) {
  let used = 0;
  let label = '';
  for (const char of text) {
    used += char.charCodeAt(0) > 255 ? 2 : 1;
    if (used > limit) return escapeXml(label.trimEnd()) + '…';
    label += char;
  }
  return escapeXml(label);
}

function color(state?: string) {
  return /^(bad|error|failed|down|critical|fatal)$/i.test(state ?? '') ? ink.danger
    : /^(warn|warning|degraded)$/i.test(state ?? '') ? ink.warn : ink.accent;
}

function diagram({ nodes, edges, direction = 'LR' }: DiagramProps) {
  // Numeric aliases avoid collisions with the layout engine's '>' separator.
  const ids = new Map(nodes.map((node, i) => [node.id, String(i)]));
  const links = edges.map(e => ({ from: ids.get(e.from)!, to: ids.get(e.to)! }));
  const ranks = graphRanks([...ids.values()], links);
  const layout = layoutLayered(nodes.map((_, i) => ({
    key: String(i), w: 184, h: 54, rank: ranks.get(String(i)) ?? 0,
  })), links.filter(l => l.from !== l.to), {
    direction, rankGap: 60, nodeGap: 16, groupGap: 18,
    groupPad: { top: 0, right: 0, bottom: 0, left: 0 },
  });
  const paths = links.map(({ from, to }, i) => {
    const route = layout.routes.get(from + '>' + to);
    if (!route || route.points.length < 2) return '';
    const edge = edges[i];
    const stroke = edge.status ? color(edge.status) : ink.muted;
    const end = route.points.at(-1)!, prior = route.points.at(-2)!;
    const angle = Math.atan2(end.y - prior.y, end.x - prior.x) * 180 / Math.PI;
    return `<path d="${route.path}" fill="none" stroke="${stroke}" stroke-width="2"${edge.dashed ? ' stroke-dasharray="5 4"' : ''}/><path d="M-9 -4 L0 0 L-9 4 Z" fill="${stroke}" transform="translate(${end.x} ${end.y}) rotate(${angle})"/>`;
  });
  const boxes = nodes.map((node, i) => {
    const box = layout.nodes.get(String(i))!;
    const secondary = node.sub || node.group || node.kind || '';
    const stroke = node.status ? color(node.status) : ink.lineStrong;
    return `<g transform="translate(${box.x} ${box.y})"><rect width="184" height="54" rx="6" fill="${ink.panel}" stroke="${stroke}" stroke-width="1.5"/><text x="12" y="${secondary ? 22 : 32}" font-weight="600">${compact(node.label, 18)}</text>${secondary ? `<text x="12" y="41" fill="${ink.muted}" font-size="13">${compact(secondary, 21)}</text>` : ''}</g>`;
  });
  return canvas(Math.ceil(layout.width + 16), Math.ceil(layout.height + 16),
    `<g transform="translate(8 8)">${paths.join('')}${boxes.join('')}</g>`);
}

const maxRows = 9;
function operationImage(op: Operation, zone: string) {
  const rows = operationOrder(op).slice(0, maxRows).map(index => {
    const item = op.items[index];
    const state = stateOf(item);
    const name = item.from && item.to ? scalar(item.from) + ' → ' + scalar(item.to)
      : [item.service_label ?? item.service ?? item.name ?? item.title ?? item.object ?? item.component,
        item.operation ?? item.metric].map(scalar).filter(Boolean).join(' · ') || '#' + (index + 1);
    const at = eventTime(item);
    const time = numeric(at) || typeof at === 'string' ? formatExportInstant(at, zone) : '';
    const detail = [time, state, scalar(item.relation)].filter(Boolean).join(' · ');
    const offset = numeric(item.offset_ms) ? item.offset_ms : undefined;
    const [value, unit] = numeric(item.duration_ms) ? [item.duration_ms, 'ms'] as const
      : numeric(item.error_rate) ? [item.error_rate, 'ratio'] as const
      : numeric(item.downtime_seconds) ? [item.downtime_seconds, 's'] as const
      : numeric(item.rps) ? [item.rps, 'req/s'] as const
      : [[item.current, item.self, item.last, item.value, item.total].find(numeric), unitOf(op, item)] as const;
    const text = value === undefined ? '' : unit === 'ratio' || unit === '%'
      ? formatPercent(value, unit === 'ratio' ? 'ratio' : 'percent') : [value, unit].filter(v => v !== '').join(' ');
    return { name, detail, state, value, unit, text, offset };
  });
  const trace = op.kind === 'trace';
  const domains = new Map<string, { min: number; max: number }>();
  for (const { unit, value, offset } of rows) {
    if (value === undefined || (trace && (offset === undefined || unit !== 'ms'))) continue;
    const current = domains.get(unit) ?? { min: 0, max: 0 };
    const origin = trace ? offset! : 0;
    domains.set(unit, { min: Math.min(current.min, origin, origin + value), max: Math.max(current.max, origin, origin + value) });
  }
  const body = rows.map(({ name, detail, text, state, unit, value, offset }, i) => {
    const domain = domains.get(unit);
    let plot = '';
    if (domain && value !== undefined && (!trace || offset !== undefined) && domain.max > domain.min) {
      const x = (v: number) => 348 + (v - domain.min) / (domain.max - domain.min) * 352;
      const start = trace ? offset! : 0;
      const left = x(Math.min(start, start + value));
      const width = Math.abs(x(start + value) - x(start));
      plot = `<rect x="348" y="17" width="352" height="10" rx="2" fill="${ink.panel2}"/><rect x="${left}" y="17" width="${width}" height="10" rx="2" fill="${color(state)}"/>`;
    }
    return `<g transform="translate(0 ${i * 46})"><path d="M0 45 H904" stroke="${ink.line}"/><text x="8" y="${detail ? 18 : 27}" font-weight="600">${compact(name, 37)}</text>${detail ? `<text x="8" y="36" font-size="13" fill="${ink.muted}">${compact(detail, 44)}</text>` : ''}${plot}<text x="896" y="27" text-anchor="end" font-weight="600">${escapeXml(text)}</text></g>`;
  });
  return canvas(904, rows.length * 46, body.join(''));
}

export function renderFrozenFigure(block: ResolvedBlock, zone: string) {
  if (block.type !== 'table' || !block.data || block.state === 'missing') return;
  const figure = readFrozenFigure(block.data as TableBlockData);
  if (!figure) return;
  if (figure.component === 'OpsView') {
    const op = figure.operation;
    const at = formatExportInstant(op.captured_at, zone);
    const shown = op.items.length > maxRows ? `${maxRows} / ${op.items.length}` : '';
    return { image: operationImage(op, zone), note: [at && `${at} (${zone})`, shown].filter(Boolean).join(' · ') };
  }
  if (figure.component === 'Diagram' || figure.component === 'Topology') {
    return { image: diagram(figure) };
  }
}

// Format positional cells only after verifying the original figure against its
// original rows. The same resulting cells feed print, HTML, Word and slides.
export function displayTable(block: ResolvedBlock, zone: string): ResolvedBlock {
  if (block.type !== 'table' || !block.data) return block;
  const table = block.data as TableBlockData;
  const figure = readFrozenFigure(table);
  const op = figure?.component === 'OpsView' ? figure.operation : undefined;
  const columns = table.columns ?? [];
  const rows = (table.rows ?? []).map((row, i) => Object.fromEntries(columns.map(({ key, label }) => {
    const value = row[key];
    const field = op ? label : key;
    if (op && field && ['time', 'at', 'started_at', 'created_at', 'down_at'].includes(field) &&
        (numeric(value) || typeof value === 'string')) return [key, formatExportInstant(value, zone) || '—'];
    if (!numeric(value) || key === 'at' || key === 'finished_at') return [key, value];
    if (field === 'error_rate') return [key, formatPercent(value, !op && value > 1 ? 'percent' : 'ratio')];
    if (field === 'p99_seconds') return [key, value + ' s'];
    if (field?.endsWith('_ms')) return [key, value + ' ms'];
    if (op && field && ['current', 'self', 'last', 'value', 'min', 'avg', 'max', 'baseline', 'total'].includes(field)) {
      const unit = unitOf(op, op.items[i]);
      if (unit === 'ratio' || unit === '%') return [key, formatPercent(value, unit === 'ratio' ? 'ratio' : 'percent')];
      if (unit) return [key, value + ' ' + unit];
    }
    return [key, Number.isInteger(value) ? value : String(value)];
  })));
  return { ...block, data: { columns, rows, total: table.total } };
}
