import { bold, counter, heading, muted, type Context } from './deckFrames';
import { brand, slots } from './deckTemplates';
import { timelineRows } from './pptxContent';
import { box, linesFor, measure, rule, text, type Page } from './pptxLayout';
import type { ReportTable } from './reportDoc';

type Row = ReturnType<typeof timelineRows>[number];
const centered = { align: 'center' } as const;
const right = { align: 'right' } as const;

// Use elapsed instants, never wall-clock differences across a time-zone
// boundary. Avoid showing sub-minute events as zero or inventing durations.
function duration(ms: number) {
  if (!ms) return '0 s';
  if (ms % 3600000 === 0) return ms / 3600000 + ' h';
  if (ms % 60000 === 0) return ms / 60000 + ' min';
  return ms < 1000 ? ms + ' ms' : ms / 1000 + ' s';
}

function horizontal(p: Page, rows: Row[], span: number, ctx: Context) {
  const day = rows[0].time.split(' ')[0];
  if (!span || rows.length > 5 || !rows.every(row => row.time.startsWith(day + ' '))) return false;
  const margin = Math.round(502 / rows.length);
  const positions = rows.map(row => 48 + margin + (row.at - rows[0].at) / span * (1184 - 2 * margin));
  // Give each label the space between its neighbours. Crowded events
  // switch to the aligned row view instead of moving off their timestamps.
  const entries = rows.map(({ time, description, reference, color }, i) => {
    const x = positions[i];
    const left = i ? (positions[i - 1] + x) / 2 + 9 : 48;
    const end = i + 1 < positions.length ? (x + positions[i + 1]) / 2 - 9 : 1232;
    const w = 2 * Math.min(x - left, end - x);
    const width = Math.min(end - left, w + 56, 354);
    const start = Math.max(left, Math.min(end - width, x - width / 2));
    return { x, w, start, width, stamp: time.slice(day.length + 1), description, reference, color };
  });
  if (entries.some(({ w, width, stamp, reference }) => w < 100 || measure(stamp, 26, bold) + 6 > w ||
      (reference && measure(reference, 16) + 4 > width))) return false;
  const sizes = [22, 21, 20, 19, 18].map(size => ({
    size, lines: Math.max(...entries.map(e => linesFor(e.description, e.width, size).length)),
  }));
  const { size, lines } = sizes.reduce((best, option) => best.lines <= option.lines ? best : option);
  if (lines > 5) return false;
  p.layout = 'timeline-h';
  text(p, day, box(48, 176, 410, 40), 21, muted);
  text(p, ctx.t.tr('deck.eventSpan', { value: duration(span) }), box(480, 176, 752, 40), 21, { ...muted, ...right });
  rule(p, box(48, 222, 1184, 1), brand.line);
  rule(p, box(positions[0], 329, positions[positions.length - 1] - positions[0], 2), brand.line);
  entries.forEach(({ x, w, start, width, stamp, description, reference, color }, i) => {
    text(p, stamp, box(x - w / 2, 245, w, 66), 33, { ...bold, ...centered }, 26);
    p.items.push({ kind: 'event', pos: box(x - 9, 321, 18, 18), color });
    if (i) {
      const gap = duration(rows[i].at - rows[i - 1].at);
      const area = box(positions[i - 1] + 14, 340, x - positions[i - 1] - 28, 30);
      if (measure(gap, 16) < area.w) text(p, gap, area, 16, { ...muted, ...centered });
    }
    // Keep the first line on a single baseline regardless of row length.
    const h = Math.ceil(linesFor(description, width, size).length * size * 1.32);
    rule(p, box(x - .5, 340, 1, 40), brand.line);
    text(p, description, box(start, 394, width, h), size, centered);
    if (reference) text(p, reference, box(start, 406 + Math.ceil(lines * size * 1.32), width, 24), 16,
      { ...muted, ...centered });
  });
  return true;
}

function vertical(p: Page, rows: Row[], first: number, span: number, ctx: Context) {
  p.layout = 'timeline-v';
  const pitch = Math.min(148, 346 / rows.length);
  const tracks = span > 0 && rows.every(r =>
    linesFor(r.body, 412, 17).length * 23 <= pitch - 4 && measure(duration(r.at - first), 17, bold) <= 130);
  const step = tracks ? pitch : Math.min(153, 416 / rows.length);
  const mid = (tracks ? 406 : 379) - (rows.length - 1) * step / 2;
  if (tracks) {
    text(p, ctx.t.tr('chart.table.time'), box(48, 176, 223, 44), 17, muted);
    text(p, ctx.t.tr('deck.eventRecord'), box(344, 176, 412, 44), 17, muted);
    text(p, ctx.t.tr('deck.eventElapsed'), box(800, 176, 432, 44), 17, { ...muted, ...right });
    rule(p, box(48, 222, 1184, 1), brand.line);
  }
  if (rows.length > 1) rule(p, box(304, mid, 2, step * (rows.length - 1)), brand.line);
  rows.forEach(({ time, body, color, at }, i) => {
    const y = mid + i * step;
    p.items.push({ kind: 'event', pos: box(297, y - 8, 16, 16), color });
    text(p, time, box(48, y - 32, 231, 64), 20, bold, 16);
    text(p, body, box(344, y - step / 2 + 2, tracks ? 412 : 888, step - 4), 21, {}, 16);
    if (!tracks) return;
    const length = 280 * (at - first) / span;
    rule(p, box(800, y - 1, 280, 2), brand.line);
    if (length) rule(p, box(800, y - 2, length, 4), color);
    p.items.push({ kind: 'event', pos: box(794 + length, y - 6, 12, 12), color });
    text(p, duration(at - first), box(1096, y - 19, 136, 38), 20, { ...bold, ...right }, 17);
  });
}

export function timeline(ctx: Context, table: ReportTable, section: string, source: string) {
  const rows = timelineRows(table.block, ctx.t, ctx.zone);
  if (!rows.length) return [];
  const first = rows[0].at;
  const span = rows.every((e, i) => e.time !== '—' && Number.isSafeInteger(e.at) && (!i || e.at >= rows[i - 1].at))
    ? rows[rows.length - 1].at - first : 0;
  const count = Math.ceil(rows.length / 5);
  const perPage = Math.ceil(rows.length / count);
  return Array.from({ length: count }, (_, i) => {
    const p = heading(table.caption, section, 'table', i > 0);
    counter(p, i + 1, count);
    if (ctx.template.timeline !== 'horizontal' || !horizontal(p, rows, span, ctx)) {
      vertical(p, rows.slice(i * perPage, (i + 1) * perPage), first, span, ctx);
    }
    const note = [!table.source && ctx.t.tr('doc.figure.timezoneNote', { tz: ctx.zone }), source].filter(Boolean).join('  ·  ');
    text(p, note, slots.table.source, 16, { ...muted, role: 'source' });
    p.notes.push(note);
    return p;
  });
}
