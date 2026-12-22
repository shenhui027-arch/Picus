import { isEpochMsValues, sortHeatmapBuckets } from '../../ui/chart/chartOptionUtils';
import { contrastInk } from '../../ui/chart/chartUtils';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import type { Context } from './deckFrames';
import { formatExportInstant, formatScaledValue, formatUnitLabel, pickScale } from './format';
import { DECK_LAYOUT } from './layoutTokens';
import { box, measure, newPage, text, type Box, type Page } from './pptxLayout';
import { formatDocMetric } from './reportDocLocalization';
import type { ChartBlockData } from './types';

const hex = (color: string) => color.slice(1).toUpperCase();
const gap = 4;
const validLabel = (v: unknown) => typeof v === 'number' ? Number.isFinite(v)
  : typeof v === 'string' && v.length > 0 && v.trim() === v && !/[\p{Cc}\p{Zl}\p{Zp}]/u.test(v);

function matrix(data: ChartBlockData, ctx: Context) {
  const { points, unit = '' } = data;
  if (data.kind !== 'heatmap' || !Array.isArray(points) || !points.length || typeof unit !== 'string' ||
      (unit && !validLabel(unit)) || unit === 'fraction' || data.axis_units || data.stack || data.scale ||
      (data.palette && data.palette !== 'heat') || data.annotations?.length || data.highlight || data.threshold ||
      data.thresholds?.length || data.coverage?.partial || data.series?.length || data.categories?.length ||
      data.slices?.length || data.links?.length || data.nodes?.length || data.field || data.orientation) return;

  const columns = new Set<string>();
  const rows = new Map<string, Map<string, number | undefined>>();
  const values: number[] = [];
  for (const p of points) {
    if (!p || !validLabel(p.x) || !validLabel(p.y) || p.series || p.label ||
        typeof p.x !== typeof points[0].x || typeof p.y !== typeof points[0].y ||
        ('unit' in p && p.unit !== unit) || (p.value != null && !Number.isFinite(p.value))) return;
    const x = String(p.x), y = String(p.y);
    const row = rows.get(y) ?? new Map<string, number | undefined>();
    if (row.has(x)) return;
    columns.add(x);
    row.set(x, p.value ?? undefined);
    rows.set(y, row);
    if (p.value != null) values.push(p.value);
  }
  if (!values.length) return;
  const xs = [...columns];
  const dated = isEpochMsValues(xs);
  if ((data.time_x != null && data.time_x !== dated) || (dated && xs.some(x => !Number.isSafeInteger(Number(x))))) return;
  if (dated) xs.sort((a, b) => Number(a) - Number(b));
  const headers = dated ? xs.map(x => formatExportInstant(Number(x), ctx.zone)) : xs;
  if (headers.includes('') || new Set(headers).size !== xs.length) return;
  // The console's first Y category sits at the bottom, including numeric buckets.
  const ys = sortHeatmapBuckets([...rows.keys()]).reverse();
  const min = Math.min(...values), max = Math.max(...values);
  if (!Number.isFinite(max - min)) return;

  // Use one unit for the whole grid. A compact label that rounds away a
  // reading (including a nonzero ratio) cannot replace the original observation.
  const scale = pickScale(values, unit);
  const labels = new Map<number, string>();
  for (const value of values) {
    const label = scale.unit === '%' ? formatScaledValue(value, scale)
      : formatDocMetric(value, undefined, ctx.t.isEn, '—', ctx.t.isTraditional);
    const decimal = label.replaceAll(',', '').replace('−', '-');
    if (Number(scale.unit === '%' && scale.divisor === 0.01 ? decimal + 'e-2' : decimal) !== value) return;
    labels.set(value, label);
  }
  const caption = unit === 'count' ? ctx.t.tr('table.columns.count') : formatUnitLabel(unit);
  return { xs, ys, rows, min, max, headers, labels, caption, sparse: values.length < xs.length * ys.length };
}

/** Editable Office rectangles and labels share a single grid. Commit only
 * after every label fits so the existing SVG fallback receives a clean page. */
export function placeHeatmap(page: Page, data: ChartBlockData, area: Box, ctx: Context): boolean {
  const { x, y, w, h } = area;
  if (![x, y, w, h].every(Number.isFinite) || x < 0 || y < 0 || w <= 0 || h <= 0 ||
      x + w > DECK_LAYOUT.width || y + h > DECK_LAYOUT.height ||
      (data.points?.length ?? 0) > Math.floor(w / 40) * Math.floor(h / 28)) return false;
  if (page.items.some(({ kind, pos }) => kind !== 'rule' && x < pos.x + pos.w && x + w > pos.x &&
      y < pos.y + pos.h && y + h > pos.y)) return false;
  const grid = matrix(data, ctx);
  if (!grid) return false;
  const { xs, ys, rows, min, max, headers, labels, caption } = grid;
  const theme = getExportChartTheme(ctx.template.interior.scheme);
  const stock = ctx.template.sheets[page.master];
  const colors = theme.sequential;
  const missing = ctx.t.tr('blocks.missingShort');
  const head = 36, foot = min === max ? 0 : 36;
  const axisSize = w < 720 ? 15 : 17;
  const axisW = Math.ceil(Math.max(64, ...[...ys, caption].map(s => measure(s, axisSize, { bold: true })))) + 8;
  const left = x + axisW + 16;
  const pitchX = (x + w - left + gap) / xs.length, pitchY = (h - head - foot + gap) / ys.length;
  const cellW = pitchX - gap, cellH = pitchY - gap;
  if (cellW < 40 || cellH < 28 || headers.some(s => measure(s, axisSize) + 10 > cellW) ||
      (grid.sparse && measure(missing, 15) + 8 > cellW)) return false;
  const widest = Math.max(...[...labels.values()].map(s => measure(s, 1, { bold: true })));
  const size = Math.floor(Math.min(24, (cellW - 12) / widest, (cellH - 6) / 1.32));
  if (size < 16) return false;

  const draft = newPage(page.master);
  const center = { align: 'center', role: 'heatmap' } as const;
  const right = { align: 'right', role: 'heatmap', bold: true } as const;
  const paint = (pos: Box, color: string) => draft.items.push({ kind: 'rule', role: 'heatmap', pos, color: hex(color) });
  const col = (i: number) => left + i * pitchX;
  text(draft, caption, box(x, y, axisW, head), axisSize, { ...right, color: stock.secondary });
  headers.forEach((label, i) => text(draft, label, box(col(i), y, cellW, head), axisSize, { ...center, color: stock.secondary }));
  ys.forEach((label, j) => {
    const top = y + head + j * pitchY;
    text(draft, label, box(x, top, axisW, cellH), axisSize, { ...right, color: stock.ink });
    const row = rows.get(label)!;
    xs.forEach((key, i) => {
      const value = row.get(key);
      const pos = box(col(i), top, cellW, cellH);
      if (value == null) {
        text(draft, missing, pos, 15, { ...center, color: stock.secondary });
        return;
      }
      const t = max === min ? 0 : (value - min) / (max - min);
      const fill = colors[Math.min(colors.length - 1, Math.floor(t * colors.length))];
      paint(pos, fill);
      text(draft, labels.get(value)!, pos, size, { ...center, bold: true, color: hex(contrastInk(fill, theme)) });
    });
  });
  if (foot) {
    const plotW = x + w - left, width = Math.min(180, plotW / 3), start = left + (plotW - width) / 2;
    const top = y + h - foot, labelW = start - left - 12;
    if (labelW <= 0) return false;
    colors.forEach((fill, i) => paint(box(start + width * i / colors.length, top + 12, width / colors.length, 12), fill));
    text(draft, labels.get(min)!, box(left, top, labelW, foot), 15, { ...right, color: stock.secondary });
    text(draft, labels.get(max)!, box(start + width + 12, top, labelW, foot), 15, { ...right, align: 'left', color: stock.secondary });
  }
  if (draft.overflow.length || draft.items.some(item => item.kind === 'text' && item.text.includes('\n'))) return false;
  page.items.push(...draft.items);
  return true;
}
