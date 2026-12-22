import { accent, bold, inset, muted, type Context } from './deckFrames';
import { deriveFigureNotes } from './deckNotes';
import { brand, slots } from './deckTemplates';
import { blockQuality, type OfficeChart } from './exportPlan';
import { box, measure, rule, text, type Page } from './pptxLayout';
import type { ReportFigure } from './reportDoc';
import { captionMetric, categoryReadings } from './reportDocSections';
import type { ChartBlockData } from './types';

type Reading = { label: string; value: string; detail: string };

// The rail replaces generated readings only. A quoted finding, an incomplete
// window or a series continuation must keep its own narrative and scope.
export function readingRail(ctx: Context, fig: ReportFigure, chart: OfficeChart, notes: string[], title: string) {
  const { t } = ctx;
  const quality = blockQuality(fig.block);
  if (chart.part || !notes.length || quality.partial || quality.truncated || quality.state === 'missing') return;
  const generated = deriveFigureNotes(fig, [], title, t);
  if (generated.length !== notes.length || generated.some((n, i) => n !== notes[i])) return;
  const value = (v: number) => captionMetric(v, chart.unit, t);
  if (chart.kind === 'line' || chart.kind === 'area') {
    const series = chart.data;
    if (series.length > 2 || series[0].values.length < 3) return;
    const rows: Reading[] = [];
    for (const s of series) {
      const last = s.values.length - 1;
      const peak = s.values.indexOf(Math.max(...s.values));
      if (series.length === 1) {
        for (const [key, index] of [['windowLast', last], ['windowHigh', peak], ['windowFirst', 0]] as const) {
          rows.push({ label: t.tr('deck.' + key), value: value(s.values[index]), detail: s.labels[index] });
        }
      } else {
        rows.push({ label: s.name + '   /   ' + t.tr('deck.windowLast'), value: value(s.values[last]),
          detail: t.tr('deck.windowHigh') + '   ' + value(s.values[peak]) });
      }
    }
    const panel = slots.chart.split[1];
    const area = inset(panel, 24, 12);
    if (rows.some(r => measure(r.value, 31, bold) > area.w || measure(r.label, 18, bold) > area.w || measure(r.detail, 16) > area.w)) return;
    return { kind: 'split', draw(page: Page) {
      rule(page, panel, brand.surface);
      const step = area.h / rows.length;
      rows.forEach((r, i) => {
        const y = area.y + i * step;
        const mid = y + step / 2;
        if (i) rule(page, box(area.x, y, area.w, 1), brand.line);
        text(page, r.label, box(area.x, mid - 58, area.w, 26), 18, muted);
        text(page, r.value, box(area.x, mid - 30, area.w, 62), 42, i ? bold : accent, 30);
        text(page, r.detail, box(area.x, mid + 34, area.w, 25), 16, muted);
      });
    } };
  }
  if (chart.kind !== 'bar' && chart.kind !== 'stacked_bar') return;
  const pair = categoryReadings(fig.block.data as ChartBlockData, t);
  if (!pair || pair.high.reading === pair.low.reading || pair.high.count < 2) return;
  const panel = slots.chart.notes;
  const w = panel.w / 2 - 56;
  const readings = [pair.high, pair.low];
  const numberWidth = Math.max(...readings.map(r => measure(r.reading, 28, bold))) + 14;
  const detailWidth = w - numberWidth - 18;
  const rows = readings.map(r => ({
    label: r.heading, value: r.reading,
    detail: r.compact && measure(r.label, 19, bold) > detailWidth ? r.compact : r.label,
  }));
  if (rows.some(r => measure(r.detail, 19, bold) > detailWidth || measure(r.label, 16) > w)) return;
  return { kind: 'bottom-strip', draw(page: Page) {
    rule(page, panel, brand.surface);
    rule(page, box(panel.x + panel.w / 2, panel.y + 18, 1, panel.h - 36), brand.line);
    rows.forEach((r, i) => {
      const x = panel.x + 28 + i * panel.w / 2;
      text(page, r.label, box(x, panel.y + 7, w, 23), 16, muted);
      text(page, r.detail, box(x, panel.y + 35, detailWidth, 41), 21, bold, 18);
      // A total or tie may span several series. Let the labels identify
      // owners without applying the first series' colour to every number.
      text(page, r.value, box(x + w - numberWidth, panel.y + 31, numberWidth, 46), 28, { ...bold, align: 'right' }, 23);
    });
  } };
}
