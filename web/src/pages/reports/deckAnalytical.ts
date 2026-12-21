import { bold, heading, muted, type Context } from './deckFrames';
import { brand } from './deckTemplates';
import { formatRelativePercent, formatScaledValue, pickScale } from './format';
import { box, measure, rule, text, type Page, type Sheet } from './pptxLayout';
import type { ReportTable } from './reportDoc';
import type { ComparisonBlockData, ComparisonItem, ScorecardBlockData } from './types';
import { BAD, OK, WARN } from './wordStyles';

const right = { align: 'right' } as const;
const center = { align: 'center' } as const;

// Keep a single coordinate system for every row. Different units can share
// only an explicit relative change, never the length of a raw before/after pair.
function comparisonScale(items: ComparisonItem[]) {
  const units = new Set<string>();
  const pairs: ([number, number] | undefined)[] = [];
  for (const { before, after, state, delta, change } of items) {
    if (state === 'missing' || before.state === 'missing' || after.state === 'missing' ||
        before.value == null || after.value == null) {
      pairs.push(undefined);
      continue;
    }
    const unit = before.unit?.trim();
    if (state !== 'ok' || before.state !== 'ok' || after.state !== 'ok' ||
        !unit || unit !== after.unit?.trim() || typeof before.value !== 'number' || typeof after.value !== 'number' ||
        ![before.value, after.value].every(Number.isFinite) || (delta !== undefined && !Number.isFinite(delta)) ||
        (change !== undefined && !Number.isFinite(change))) return;
    if (delta !== undefined && Math.abs(after.value - before.value - delta) >
        Number.EPSILON * Math.max(Math.abs(before.value), Math.abs(after.value), Math.abs(delta)) * 4) return;
    units.add(unit);
    pairs.push([before.value, after.value]);
  }
  if (!units.size) return;
  const relative = units.size > 1;
  if (relative) {
    for (let i = 0; i < items.length; i++) {
      const pair = pairs[i], { change, delta } = items[i];
      // Some saved templates round the reported ratio to three decimals.
      if (!pair || pair[0] <= 0 || change === undefined || delta === undefined ||
          Math.abs(change - delta / pair[0]) > 0.0005) return;
      pairs[i] = [0, change];
    }
  }

  const values = pairs.flatMap(pair => pair ?? []);
  const scale = pickScale(values, relative ? 'ratio' : [...units][0]);
  const peak = Math.max(...values.map(Math.abs)) / scale.divisor;
  if (!Number.isFinite(peak) || peak === 0) return;
  const power = 10 ** Math.floor(Math.log10(peak));
  const limit = ([1, 2, 2.5, 5].find(n => n * power >= peak) ?? 10) * power * scale.divisor;
  const min = relative || Math.min(...values) < 0 ? -limit : 0;
  const max = relative || Math.max(...values) > 0 ? limit : 0;
  if (!Number.isFinite(max - min) || max <= min) return;
  const ticks = [min, (min + max) / 2, max].map(n => {
    // Endpoints can all be integers while the middle tick is fractional.
    const value = n / scale.divisor;
    const digits = [0, 1, 2, 3].find(d => Math.abs(Number(value.toFixed(d)) - value) <= Math.abs(value) * 1e-10);
    if (digits == null || (scale.unit === '%' && digits > 2)) return '';
    return relative ? formatRelativePercent(n) : formatScaledValue(n, { ...scale, digits }, true);
  });
  if (ticks.includes('') || new Set(ticks).size < 3) return;
  return { pairs, ticks, relative, min, max };
}

// Measure full formatted fields (including a relative and an absolute delta)
// before assigning the remaining width to the plot. Never wrap a number.
function columns(data: Sheet) {
  for (let size = data.rows.length > 4 ? 21 : 24; size >= 18; size--) {
    const widths = data.headers.map((name, j) => Math.ceil(Math.max(
      measure(name, 17, bold) + 28, ...data.rows.map(row => measure(row[j].text, size, j ? row[j] : bold) + 4),
    )));
    const label = Math.min(248, Math.max(160, widths[0]));
    const value = Math.max(112, widths[1], widths[2]);
    const delta = Math.max(184, widths[3]);
    const first = 1232 - delta - 2 * (value + 28);
    const fields = [{ x: first, w: value }, { x: first + value + 28, w: value }, { x: 1232 - delta, w: delta }];
    const start = 48 + label + 56, end = first - 56;
    if (end - start >= 256) return { start, end, label, fields, size };
  }
}

function comparison(p: Page, ctx: Context, items: ComparisonItem[], data: Sheet) {
  if (items.length < 2 || items.length > 6 || items.length !== data.rows.length || data.headers.length !== 4) return;
  const axis = comparisonScale(items);
  const layout = columns(data);
  if (!axis || !layout || axis.ticks.some(t => measure(t, 15) > 96)) return;
  const { start, end, label, fields, size } = layout;
  const { pairs, min, max, relative } = axis;
  const project = (n: number) => start + (end - start) * ((n - min) / (max - min));
  const step = Math.min(128, 336 / items.length);
  const top = 396 - step * items.length / 2, bottom = top + step * items.length;
  const secondary = ctx.template.sheets.Briefing.secondary;
  p.layout = 'comparison';
  text(p, data.headers[0], box(48, top - 48, label, 40), 17, muted);
  fields.forEach(({ x, w }, i) => {
    const name = data.headers[i + 1];
    const marker = x + w - measure(name, 17, bold) - 16;
    if (!relative && i === 0) rule(p, box(marker - 2, top - 38, 4, 20), secondary);
    if (!relative && i === 1) p.items.push({ kind: 'event', pos: box(marker - 6, top - 34, 12, 12), color: brand.cobalt });
    text(p, name, box(marker + 12, top - 48, x + w - marker - 12, 40), 17, { ...right, ...muted, ...bold });
  });
  axis.ticks.forEach((tick, i) => {
    const x = start + i * (end - start) / 2;
    text(p, tick, box(x - 48, top - 48, 96, 40), 15, { ...center, ...muted });
    rule(p, box(x, top, 1, bottom - top), brand.line);
  });

  data.rows.forEach((row, i) => {
    const y = top + i * step, mid = y + step / 2;
    const labelH = Math.min(64, step - 8);
    rule(p, box(48, y, 1184, 1), brand.line);
    text(p, row[0].text, box(48, mid - labelH / 2, label, labelH), size, bold, 18);
    fields.forEach(({ x, w }, j) => {
      const cell = row[j + 1];
      text(p, cell.text, box(x, y + 4, w, step - 8), size, { ...right, bold: cell.bold, color: cell.color || brand.ink });
    });

    const pair = pairs[i];
    if (!pair) return;
    const [a, b] = pair.map(project);
    const ink = relative ? row[3].color || brand.cobalt : brand.cobalt;
    rule(p, box(start, mid - 1, end - start, 2), brand.line);
    if (a !== b) rule(p, box(Math.min(a, b), mid - 3, Math.abs(a - b), 6), ctx.template.interior.semanticInk(ink));
    // A tall tick remains visible behind the dot even when both values coincide.
    rule(p, box(a - 2, mid - 14, 4, 28), secondary);
    p.items.push({ kind: 'event', pos: box(b - 8, mid - 8, 16, 16), color: ink });
  });
  rule(p, box(48, bottom, 1184, 1), brand.line);
  return p;
}

// Use the same score bands as the report scorecard and its Word export.
// A missing measurement has no bar, while an actual zero still has its track.
function scoreInk(value: number | null) {
  return value == null ? brand.muted : value >= 85 ? OK : value >= 60 ? WARN : BAD;
}

function scorecard(p: Page, ctx: Context, card: ScorecardBlockData, data: Sheet) {
  const { dimensions = [], score, coverage } = card;
  if (!dimensions.length || dimensions.length > 6 || data.rows.length !== dimensions.length + 1 || data.headers.length !== 2 ||
      [score, ...dimensions.map(d => d.score)].some(n => n != null && (!Number.isFinite(n) || n < 0 || n > 100))) return;
  if (coverage && Object.values(coverage).some(n => n != null && (!Number.isSafeInteger(n) || n < 0))) return;
  const [total, ...rows] = data.rows;
  const { tr } = ctx.t;
  // Keep the published precision in the notes even when the visible score
  // uses the report formatter's two-decimal presentation.
  [score, ...dimensions.map(d => d.score)].forEach((n, i) => {
    if (n != null && Number(n.toFixed(2)) !== n) {
      p.notes.push(data.rows[i][0].text + '  ' + n + (i ? '%' : ' ' + tr('scorecard.outOf100')));
    }
  });
  const facts: string[] = [];
  if (coverage?.passed != null && coverage.judged != null)
    facts.push(tr('scorecard.passedJudged', { passed: coverage.passed, judged: coverage.judged }));
  if (coverage?.covered_devices != null && coverage.devices != null)
    facts.push(tr('scorecard.deviceCoverage', { covered: coverage.covered_devices, total: coverage.devices }));
  if (coverage?.unknown) facts.push(tr('scorecard.noDataCount', { count: coverage.unknown }));

  p.layout = 'metrics';
  const scoreY = 342 - facts.length * 16;
  rule(p, box(48, 176, 368, 392), brand.surface);
  text(p, total[0].text, box(72, scoreY - 48, 320, 40), 22, { ...center, ...bold }, 17);
  const size = Math.min(72, Math.floor(320 / measure(total[1].text, 1, bold)));
  if (size < 32) return;
  text(p, total[1].text, box(72, scoreY, 320, 96), size, { ...center, ...bold, role: 'kpi', color: scoreInk(score) });
  facts.forEach((label, i) => {
    text(p, label, box(72, scoreY + 108 + i * 32, 320, 32), 18, { ...center, ...muted }, 16);
  });

  const left = 456;
  const label = Math.min(232, Math.max(152, ...rows.map(row => Math.ceil(measure(row[0].text, 21, bold)) + 4)));
  const start = left + label + 32, end = 1080;
  const step = Math.min(108, 336 / rows.length);
  const top = 396 - step * rows.length / 2;
  text(p, data.headers[0], box(left, top - 48, label, 40), 17, muted);
  text(p, data.headers[1], box(end + 32, top - 48, 120, 40), 17, { ...right, ...muted });
  for (let n = 0; n <= 100; n += 25) {
    const x = start + (end - start) * (n / 100);
    text(p, n + '%', box(x - 28, top - 48, 56, 40), 15, { ...center, ...muted });
    rule(p, box(x, top, 1, step * rows.length), brand.line);
  }
  rows.forEach(([name, value], i) => {
    const y = top + i * step, mid = y + step / 2;
    const n = dimensions[i].score;
    const labelH = Math.min(64, step - 8);
    text(p, name.text, box(left, mid - labelH / 2, label, labelH), 21, bold, 17);
    text(p, value.text, box(end + 32, y + 4, 120, step - 8), 23, { ...right, ...bold, color: scoreInk(n) }, 18);
    if (n == null) return;
    rule(p, box(start, mid - 7, end - start, 14), brand.line);
    if (n > 0) rule(p, box(start, mid - 7, (end - start) * n / 100, 14), ctx.template.interior.semanticInk(scoreInk(n)));
  });
  return p;
}

export function analyticalPage(ctx: Context, table: ReportTable, data: Sheet, title: string, section: string, source: string): Page | undefined {
  const { block } = table;
  if ((block.type !== 'comparison' && block.type !== 'scorecard') || !block.data ||
      block.state === 'missing' || block.truncated ||
      data.rows.some(row => row.length !== data.headers.length || row.some(cell => !cell.text.trim()))) return;
  const page = heading(title, section);
  const result = block.type === 'comparison'
    ? comparison(page, ctx, (block.data as ComparisonBlockData).items ?? [], data)
    : scorecard(page, ctx, block.data as ScorecardBlockData, data);
  if (!result) return;
  const caption = [data.note, source].filter(Boolean).join('  ·  ');
  text(page, caption, box(48, 588, 1184, 52), 16, { role: 'source', color: data.note ? WARN : brand.muted }, 14);
  if (page.overflow.length) return;
  page.notes.push(caption, ctx.t.tr('deck.tableRowsCount', { count: data.rows.length }));
  return page;
}
