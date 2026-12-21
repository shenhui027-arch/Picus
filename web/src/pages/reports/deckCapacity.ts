import type { Context } from './deckFrames';
import { brand } from './deckTemplates';
import { DECK_LAYOUT } from './layoutTokens';
import { box, checkPages, measure, newPage, rule, text, type Box, type Page } from './pptxLayout';
import { formatDocMetric } from './reportDocLocalization';
import type { ChartBlockData } from './types';
import { toneHex } from './wordStyles';

function percentageBase(unit?: string) {
  if (unit === 'ratio') return 1;
  if (unit === '%' || unit === 'pct' || unit === 'percent') return 100;
}

function capacity(data: ChartBlockData, ctx: Context) {
  const { kind, field, threshold, thresholds = [] } = data;
  if ((kind !== 'gauge' && kind !== 'progress') || field?.state !== 'ok' || !Array.isArray(thresholds) ||
      (data.palette && data.palette !== 'capacity') || (data.scale && data.scale !== 'percent_fixed') ||
      (data.orientation && data.orientation !== 'horizontal') || data.stack || data.axis_units || data.time_x ||
      data.coverage?.partial || data.annotations?.length || data.highlight || data.series?.length ||
      data.categories?.length || data.slices?.length || data.points?.length || data.links?.length || data.nodes?.length) return;

  const unit = field.unit || data.unit;
  const limit = percentageBase(unit);
  if (!limit || (data.unit && percentageBase(data.unit) !== limit)) return;
  const valid = (n: unknown): n is number => typeof n === 'number' && n >= 0 && n <= limit;
  if (!valid(field.value)) return;
  // Preserve the report's normal percentage format. A rounded label is not
  // enough when two readings differ only beyond its second decimal place.
  const label = (n: number) => {
    const standard = formatDocMetric(n, unit, ctx.t.isEn, '—', ctx.t.isTraditional);
    if (Number(standard.slice(0, -1) + (limit === 1 ? 'e-2' : '')) === n) return standard;
    return new Intl.NumberFormat(ctx.t.isEn ? 'en' : ctx.t.isTraditional ? 'zh-TW' : 'zh-CN', {
      style: limit === 1 ? 'percent' : 'decimal', maximumSignificantDigits: 17,
    }).format(n) + (limit === 1 ? '' : '%');
  };

  const marks: { fraction: number; title: string; color: string }[] = [];
  if (threshold && (threshold.state !== 'ok' || threshold.compare)) return;
  const lines = threshold ? [{ value: threshold.value, unit: threshold.unit, tone: undefined }, ...thresholds] : thresholds;
  for (const line of lines) {
    if (!line || !valid(line.value) || percentageBase(line.unit || data.unit) !== limit ||
        (line.tone && !['ok', 'warn', 'bad', 'info'].includes(line.tone))) return;
    marks.push({ fraction: line.value / limit, title: label(line.value), color: toneHex(line.tone) });
  }
  // A resolved field may echo the same threshold as a comparison. Never
  // reinterpret a baseline, target or a second observation as this marker.
  const compare = field.compare;
  if (compare && (compare.kind !== 'threshold' || !threshold || compare.value !== threshold.value ||
      percentageBase(compare.unit || unit) !== limit)) return;
  return { fraction: field.value / limit, reading: label(field.value), marks: marks.sort((a, b) => a.fraction - b.fraction) };
}

/** Editable bullet graph. The long layout reads left to right, a narrow
 * card puts the same value above the full scale. All lengths use one domain. */
export function placeCapacity(page: Page, data: ChartBlockData, area: Box, ctx: Context): boolean {
  const { x, y, w, h } = area;
  if (![x, y, w, h].every(Number.isFinite) || x < 0 || y < 0 || w < 288 || h < 156 ||
      x + w > DECK_LAYOUT.width || y + h > DECK_LAYOUT.height) return false;
  if (page.items.some(({ kind, pos }) => kind !== 'rule' && x < pos.x + pos.w && x + w > pos.x &&
      y < pos.y + pos.h && y + h > pos.y)) return false;
  const datum = capacity(data, ctx);
  if (!datum) return false;
  const { fraction, reading, marks } = datum;
  const draft = newPage(page.master);
  const side = w >= 840;
  const pad = side ? 20 : 8;
  const left = x + pad, right = x + w - pad;
  const start = side ? x + Math.round(w * .34) : left;
  const width = right - start;
  const size = side ? 19 : w < 460 ? 14 : 16;
  const labelH = Math.ceil(size * 1.4);

  const barH = Math.round(Math.min(60, h * (side ? .17 : .13)));
  const ticksH = labelH + 18;
  const headH = marks.length || side ? labelH + 20 : 0;
  const chartH = headH + barH + ticksH;
  const gap = side ? 0 : Math.min(22, Math.floor(h * .045));
  const current = ctx.t.tr('chart.table.current');
  const captionW = Math.ceil(measure(current, size)) + 8;
  const valueW = side ? start - left - 68 : width - captionW - 12;
  const valueH = side ? Math.min(122, h * .48) : Math.min(104, h * .31, h - gap - chartH);
  const font = Math.floor(Math.min(valueH / 1.34, valueW / measure(reading, 1, { bold: true })));
  if (font < 30) return false;
  const groupH = side ? chartH : valueH + gap + chartH;
  const top = y + (h - groupH) / 2;
  const barY = top + groupH - ticksH - barH;
  const valueY = side ? barY + barH + 18 - valueH : top;
  const muted = { color: brand.muted };
  const readingW = Math.min(valueW, Math.ceil(measure(reading, font, { bold: true })) + 4);
  const caption = side ? box(left, valueY + valueH, valueW, labelH)
    : box(left + readingW + 12, valueY + (valueH - labelH) / 2 + font * .23, captionW, labelH);
  text(draft, reading, box(left, valueY, readingW, valueH), font, { bold: true, role: 'kpi' });
  text(draft, current, caption, size, muted);

  rule(draft, box(start, barY, width, barH), brand.line);
  if (fraction > 0) rule(draft, box(start, barY, width * fraction, barH), brand.cobalt);
  const base = barY + barH;
  const intervals = width >= 460 ? 20 : 4;
  for (let i = 0; i <= intervals; i++) {
    const pct = 100 * i / intervals;
    const at = start + width * i / intervals;
    const major = pct % 25 === 0;
    rule(draft, box(at - .5, base + 4, 1, major ? 10 : 5), major ? brand.muted : brand.line);
    if (!major) continue;
    const labelW = Math.min(88, width / 6);
    const align = !i ? 'left' : i === intervals ? 'right' : 'center';
    const tx = !i ? start : i === intervals ? right - labelW : at - labelW / 2;
    text(draft, pct + '%', box(tx, base + 18, labelW, labelH), size, { ...muted, align });
  }

  // Label each reported limit at its position. Midpoints keep neighbouring
  // captions on their own side, including markers near 0% or 100%.
  const positions = marks.map(m => start + m.fraction * width);
  for (const [i, { title: value, color }] of marks.entries()) {
    const title = i ? value : ctx.t.tr('chart.threshold', { value });
    const at = positions[i];
    const lo = i ? (positions[i - 1] + at) / 2 + 6 : start;
    const hi = i + 1 < marks.length ? (positions[i + 1] + at) / 2 - 6 : right;
    const labelW = Math.ceil(measure(title, size, { bold: true })) + 4;
    if (labelW > hi - lo || (i && at - positions[i - 1] < 16)) return false;
    const tx = Math.max(lo, Math.min(at - labelW / 2, hi - labelW));
    text(draft, title, box(tx, barY - headH, labelW, labelH), size, { color, align: 'center', bold: true });
    rule(draft, box(at - 3.5, barY, 7, barH), brand.surface);
    rule(draft, box(at - 1.5, barY - 11, 3, barH + 13), color);
    draft.items.push({ kind: 'event', pos: box(at - 5, barY - 16, 10, 10), color });
  }
  try {
    checkPages([draft]);
  } catch {
    return false;
  }
  page.items.push(...draft.items);
  return true;
}
