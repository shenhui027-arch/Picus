import type { Context } from './deckFrames';
import { brand } from './deckTemplates';
import { formatUnitLabel } from './format';
import { DECK_LAYOUT, REPORT_SPACE } from './layoutTokens';
import { box, measure, newPage, rule, text, type Box, type Content } from './pptxLayout';
import { formatDocMetric } from './reportDocLocalization';
import type { ChartBlockData } from './types';

type Band = { pos: Box; left: number; right: number; thickness: number; color: string };
type Node = { name: string; weight: number; reading: string; color: string; top: number };

// Only additive units. In particular, two rates expressed as percentages
// need not have the same denominator, even if their labels match.
const units = new Set([
  'count', '次', '条', '个', 'requests', 'QPS', 'qps', 'rps', 'req/s', '/s',
  'B', 'bytes', '字节', 'kB', 'KB', 'MB', 'GB', 'TB', 'KiB', 'MiB', 'GiB', 'TiB',
  'B/s', 'bytes/s', 'KiB/s', 'MiB/s', 'GiB/s', 'bps', 'bits/s',
]);
const valid = (s: string) => typeof s === 'string' && s.length > 0 && s.trim() === s && !/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(s);

function graph(data: ChartBlockData, { t, template }: Context) {
  const { links, nodes = [], unit } = data;
  if (data.kind !== 'sankey' || !unit || !units.has(unit) || !Array.isArray(links) || !links.length || links.length > 40 ||
      !Array.isArray(nodes) || nodes.length > 20 || data.axis_units || data.scale || data.stack || data.time_x ||
      (data.orientation && data.orientation !== 'horizontal') || data.palette || data.annotations?.length || data.highlight ||
      data.threshold || data.thresholds?.length || data.coverage?.partial || data.series?.length || data.categories?.length ||
      data.points?.length || data.slices?.length || data.field) return;

  // Sum input decimals as integer weights. This keeps 0.1 + 0.2 at 0.3
  // and permits a single, exact scale for both totals and every branch.
  let digits = 0;
  for (const link of links) {
    if (!link || !valid(link.from) || !valid(link.to) || !(link.value > 0) || !Number.isFinite(link.value) ||
        ('unit' in link && link.unit !== unit) || String(link.value).includes('e')) return;
    digits = Math.max(digits, String(link.value).split('.')[1]?.length ?? 0);
  }
  const outgoing = new Map<string, Map<string, number>>();
  const incoming = new Map<string, number>();
  let total = 0;
  for (const { from, to, value } of links) {
    const weight = Number(value + 'e' + digits);
    total += weight;
    if (!Number.isSafeInteger(total) || Number(weight + 'e-' + digits) !== value) return;
    // Coalesce parallel links just as the report chart does.
    const row = outgoing.get(from) ?? new Map<string, number>();
    row.set(to, (row.get(to) ?? 0) + weight);
    outgoing.set(from, row);
    incoming.set(to, (incoming.get(to) ?? 0) + weight);
  }
  if ([...outgoing.keys()].some(name => incoming.has(name))) return;
  const order = nodes.length ? new Set(nodes) : new Set([...outgoing.keys(), ...incoming.keys()]);
  if ((nodes.length && order.size !== nodes.length) || order.size !== outgoing.size + incoming.size ||
      [...order].some(name => !outgoing.has(name) && !incoming.has(name))) return;
  if (new Set([...order].map(name => name.normalize())).size !== order.size) return;
  const caption = unit === 'count' ? t.tr('table.columns.count') : formatUnitLabel(unit);
  const left: Node[] = [], right: Node[] = [];
  for (const name of order) {
    const row = outgoing.get(name);
    const weight = row ? [...row.values()].reduce((a, b) => a + b, 0) : incoming.get(name)!;
    const label = formatDocMetric(Number(weight + 'e-' + digits), undefined, t.isEn, '—', t.isTraditional);
    if (Number(label.replaceAll(',', '') + 'e' + digits) !== weight) return;
    const reading = unit === 'count' ? caption + ' ' + label : label + ' ' + caption;
    (row ? left : right).push({ name, weight, reading, color: brand.muted, top: 0 });
  }
  // Preserve an explicit order. Otherwise place each sink near the weighted
  // centre of its sources, keeping the original order in case of a tie.
  if (!nodes.length) {
    const rank = (n: Node) => left.reduce((sum, a, i) =>
      sum + i * ((outgoing.get(a.name)!.get(n.name) ?? 0) / n.weight), 0);
    right.sort((a, b) => rank(a) - rank(b));
  }
  const colors = template.interior.series;
  const bySource = left.length > 1 || right.length === 1;
  const keyed = bySource ? left : right;
  if (keyed.length > colors.length) return;
  keyed.forEach((node, i) => { node.color = colors[i]; });
  return { left, right, outgoing, total, bySource };
}

// A thin node still needs its full two-line label. Reserve that space for
// the smallest rows first, without inflating the bar or any of its links.
function maxScale(nodes: Node[], total: number, height: number, labelH: number, gap: number) {
  let room = height - gap * (nodes.length - 1);
  if (room < nodes.length * labelH) return 0;
  for (const { weight } of [...nodes].sort((a, b) => a.weight - b.weight)) {
    if (weight === total || weight * room / total >= labelH) return room / total;
    room -= labelH;
    total -= weight;
  }
  return 0;
}

export function planFlow(data: ChartBlockData, area: Box, ctx: Context): { items: Content[]; bands: Band[] } | undefined {
  const { x, y, w, h } = area;
  if (![x, y, w, h].every(Number.isFinite) || x < 0 || y < 0 || w <= 0 || h <= 0 ||
      x + w > DECK_LAYOUT.width || y + h > DECK_LAYOUT.height) return;
  const flow = graph(data, ctx);
  if (!flow) return;
  const { left, right, outgoing, total, bySource } = flow;
  const { s8, s12, s16, s24 } = REPORT_SPACE;
  const small = w < 720 || h < 300;
  const size = small ? 17 : 21, valueSize = size - 2;
  const nameH = Math.ceil(size * 1.4), valueH = Math.ceil(valueSize * 1.4), labelH = nameH + valueH;
  const bar = small ? s12 : s16, gap = small ? s12 : s24;
  const side = Math.ceil(Math.max(w * .16, ...[...left, ...right].map(n =>
    Math.max(measure(n.name, size, { bold: true }), measure(n.reading, valueSize)) + s8)));
  const start = x + side + s12 + bar, end = x + w - side - s12 - bar;
  if (end - start < Math.max(160, w * .32)) return;
  const scale = Math.min(...[left, right].map(col => maxScale(col, total, h - 2 * s8, labelH, gap)),
    h * (left.length + right.length === 2 ? .32 : .74) / total);
  if (scale <= 0) return;
  const draft = newPage('Briefing');
  const bands: Band[] = [];
  function column(nodes: Node[], source: boolean) {
    const rowH = (n: Node) => Math.max(labelH, n.weight * scale);
    const used = nodes.reduce((sum, n) => sum + rowH(n), 0) + gap * (nodes.length - 1);
    let top = y + (h - used) / 2;
    for (const n of nodes) {
      const mid = top + rowH(n) / 2, height = n.weight * scale;
      const labelX = source ? x : x + w - side, align = source ? 'right' : 'left';
      n.top = mid - height / 2;
      rule(draft, box(source ? start - bar : end, n.top, bar, height), n.color);
      text(draft, n.name, box(labelX, mid - labelH / 2, side, nameH), size, { align, bold: true, color: brand.ink });
      text(draft, n.reading, box(labelX, mid - labelH / 2 + nameH, side, valueH), valueSize, { align, color: brand.muted });
      top += rowH(n) + gap;
    }
  }
  column(left, true);
  column(right, false);
  if (draft.overflow.length) return;
  // Visit each source's targets top-to-bottom; each target receives sources
  // in that same order. No two ports sharing a node can cross.
  for (const a of left) for (const b of right) {
    const weight = outgoing.get(a.name)!.get(b.name);
    if (!weight) continue;
    const thickness = weight * scale, top = Math.min(a.top, b.top);
    if (thickness < 2) return;
    const pos = box(start, top, end - start, Math.abs(a.top - b.top) + thickness);
    bands.push({ pos, left: a.top - top, right: b.top - top, thickness, color: bySource ? a.color : b.color });
    a.top += thickness;
    b.top += thickness;
  }
  return { items: draft.items, bands };
}
