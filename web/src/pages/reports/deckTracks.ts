import { bold, muted, type Context } from './deckFrames';
import { brand } from './deckTemplates';
import { measure, linesFor, box, rule, text, type Box, type Page, type Sheet } from './pptxLayout';
import { formatMetricValue } from './format';
import { toneHex, BAD, WARN } from './wordStyles';
import type { RankingBlockData, ResolvedBlock, WaterfallBlockData } from './types';

type Track = { label: string; value: string; start: number; end: number; ink: string };
type Scale = { rows: Track[]; max: number; unit?: string; timeline: boolean };

function tracks(block: ResolvedBlock, sheet: Sheet): Scale | undefined {
  if (block.state !== 'ok' || block.truncated || sheet.rows.length < 2 || sheet.rows.length > 6) return;
  if (block.type === 'ranking') {
    const values = (block.data as RankingBlockData)?.items;
    if (!values?.length || values.length !== sheet.rows.length || !('value' in values[0])) return;
    const unit = values[0].unit;
    const rows: Track[] = [];
    for (const [i, item] of values.entries()) {
      if (!('value' in item) || item.unit !== unit || !Number.isFinite(item.value) || item.value < 0 || !item.label) return;
      const cells = sheet.rows[i];
      if (cells.length !== 3) return;
      rows.push({ label: cells[0].text + '    ' + cells[1].text, value: cells[2].text, start: 0, end: item.value, ink: brand.cobalt });
    }
    return { rows, unit, max: Math.max(...rows.map(row => row.end)), timeline: false };
  }
  if (block.type !== 'waterfall') return;
  const source = block.data as WaterfallBlockData;
  const spans = source?.rows;
  if (source?.partial || !spans?.length || spans.length !== sheet.rows.length) return;
  const ranges = source.pick === 'ranges';
  const origin = ranges ? Math.min(...spans.map(row => row.start ?? NaN)) : 0;
  const rows: Track[] = [];
  for (const [i, span] of spans.entries()) {
    const start = ranges ? (span.start ?? NaN) - origin : span.offset_ms ?? NaN;
    if (!Number.isFinite(start) || start < 0 || !Number.isFinite(span.duration_ms) || span.duration_ms < 0 ||
      (ranges && (span.end ?? NaN) - (span.start ?? NaN) !== span.duration_ms)) return;
    const [subject, value] = sheet.rows[i];
    if (!subject?.text || !value?.text) return;
    const tone = toneHex(span.status);
    rows.push({ label: subject.text, value: value.text, start, end: start + span.duration_ms,
      ink: tone === BAD || tone === WARN ? tone : brand.cobalt });
  }
  const max = Math.max(source.duration_ms ?? 0, ...rows.map(row => row.end));
  return { rows, unit: 'ms', max, timeline: true };
}

// A labelled numeric track replaces the middle of a short table. One
// physical coordinate system per plot, including a true zero-length value.
// Long or incomplete rows go back to the paginated table, without truncation.
export function plotTracks(page: Page, ctx: Context, block: ResolvedBlock, data: Sheet, area: Box) {
  const scale = tracks(block, data);
  if (!scale || !Number.isFinite(scale.max) || scale.max <= 0) return false;
  const { rows, max, unit, timeline } = scale;
  const compact = area.w < 800;
  const valueWidth = Math.max(109, ...rows.map(row => Math.ceil(measure(row.value, 20, bold) * 1.1)));
  const labelWidth = compact ? area.w - valueWidth - 22 : Math.min(428, area.w * .36);
  const chartX = compact ? area.x : area.x + labelWidth + 36;
  const width = compact ? area.w : area.w - labelWidth - valueWidth - 72;
  const step = (area.h - 50) / rows.length;
  if (step < (compact ? 66 : 46) || valueWidth > area.w * .35 || width < 290 ||
      rows.some(row => linesFor(row.label, labelWidth, 17).length > (compact ? 1 : Math.min(3, Math.floor((step - 8) / 23))))) return false;
  // Adjacent ticks must be distinguishable in the source unit.
  const ticks = [0, .5, 1].map(f => formatMetricValue(max * f, unit));
  if (new Set(ticks).size < 3 || ticks.some(t => measure(t, 15) > width / 3 - 8)) return false;
  if (!compact) {
    text(page, data.headers[timeline ? 0 : 1], box(area.x, area.y, labelWidth, 39), 17, muted, 15);
    text(page, data.headers.at(-1)!, box(area.x + area.w - valueWidth, area.y, valueWidth, 39), 17, { ...muted, align: 'right' }, 14);
  }
  ticks.forEach((tick, i) => {
    const align = i === 0 ? 'left' : i === 2 ? 'right' : 'center';
    text(page, tick, box(chartX + i * width / 3, area.y, width / 3, 39), 15, { ...muted, align }, 14);
    if (!compact) rule(page, box(chartX + i * (width - 1) / 2, area.y + 47, 1, area.h - 47), brand.line);
  });
  rule(page, box(area.x, area.y + 46, area.w, 2), brand.line);
  rows.forEach((row, i) => {
    const y = area.y + 50 + i * step;
    const height = compact ? step - 31 : step - 9;
    const bar = compact ? 8 : Math.min(22, step * .31);
    const top = compact ? y + step - 24 : y + (step - bar) / 2;
    const color = row.ink === brand.cobalt ? brand.ink : row.ink;
    text(page, row.label, box(area.x, y + 3, labelWidth, height), 20, { color }, 16);
    text(page, row.value, box(area.x + area.w - valueWidth, y + 3, valueWidth, height),
      20, { ...bold, color, align: 'right' }, 16);
    rule(page, box(chartX, top, width, bar), brand.surface);
    if (row.end > row.start) rule(page, box(chartX + width * row.start / max, top, width * (row.end - row.start) / max, bar), row.ink);
    rule(page, box(area.x, y + step - 1, area.w, 1), brand.line);
    page.notes.push([row.label, timeline && ctx.t.tr('deck.spanAxis') + ' ' + row.start, row.value].filter(Boolean).join(' · '));
  });
  return true;
}
