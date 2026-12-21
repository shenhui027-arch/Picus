import type { ReportFigure, ReportKpi } from './reportDoc';
import type { DeckPage } from './reportDeck';
import { canShareChart, splitOfficeChart } from './deckCharts';
import { blockQuality, editableChart, type OfficeChart } from './exportPlan';
import { box, linesFor, measure, rule, text, type Box, type Page } from './pptxLayout';
import { accent, bold, counter, heading, inset, muted, type Context } from './deckFrames';
import { brand, slots } from './deckTemplates';
import { plain, references } from './pptxContent';
import { toneHex } from './wordStyles';
import type { ChartBlockData } from './types';

function canShare(fig: ReportFigure, zone: string) {
  const chart = editableChart(fig.block, zone);
  if (chart) return canShareChart(chart);
  if (fig.svg) return false;
  const data = (fig.block.data ?? {}) as ChartBlockData;
  return (data.series?.length ?? 0) <= 3 && (data.categories?.length ?? 0) <= 6 &&
    (data.series ?? []).every(s => measure(s.label || '', 14) <= 125);
}

export function placeFigure(page: Page, fig: ReportFigure, pos: Box, ctx: Context, title: string, chart?: OfficeChart) {
  const { tr } = ctx.t;
  const { block } = fig;
  const quality = blockQuality(block);
  const caption = [tr('doc.figure.prefix', { number: fig.number }), fig.caption !== title && fig.caption,
    fig.subcaption, quality.partial && tr('export.partialData'), quality.truncated && tr('blocks.truncated')].filter(Boolean).join('  ·  ');
  text(page, caption, box(pos.x, pos.y, pos.w, 44), 17, accent, 15);
  const main = box(pos.x, pos.y + 48, pos.w, pos.h - 92);
  if (quality.state === 'missing') {
    text(page, tr('blocks.missingData'), main, 22, { ...muted, align: 'center' });
  } else {
    if (chart?.detailLabel && linesFor(chart.detailLabel, main.w, 16, bold).length > 5) page.overflow.push(chart.detailLabel);
    page.items.push({ kind: 'figure', pos: main, figure: fig, chart });
  }
  text(page, fig.source, box(pos.x, pos.y + pos.h - 40, pos.w, 40), 15, { ...muted, role: 'source' }, 14);
  page.notes.push(fig.caption, fig.source, references(block.refs));
}

export function figures(ctx: Context, item: Extract<DeckPage, { kind: 'figure' }>) {
  const { title, section, notes, figures: group } = item;
  if (group.length === 2 && group.every(f => canShare(f, ctx.zone))) {
    const page = heading(title, section, 'figure');
    page.layout = 'pair';
    group.forEach((fig, i) => placeFigure(page, fig, slots.chart.pair[i], ctx, '', editableChart(fig.block, ctx.zone)));
    rule(page, box(640, 176, 1, 464), brand.line);
    return [page];
  }
  return group.flatMap(fig => {
    const original = editableChart(fig.block, ctx.zone);
    const charts = original ? splitOfficeChart(original) : [undefined];
    const dense = original && !canShareChart(original);
    const name = group.length > 1 ? fig.caption : title;
    return charts.map((chart, index) => {
      const page = heading(name, section, 'figure', index > 0);
      counter(page, index + 1, charts.length);
      const aside = !dense && notes.length > 2;
      const strip = notes.length > 0 && !aside && !dense;
      page.layout = aside ? 'split' : strip ? 'bottom-strip' : 'full';
      placeFigure(page, fig, aside ? slots.chart.split[0] : strip ? slots.chart.strip : slots.chart.full, ctx, name, chart);
      const label = ctx.t.tr('deck.readingNotes');
      if (aside) {
        const panel = slots.chart.split[1];
        rule(page, panel, brand.surface);
        const r = inset(panel, 24);
        text(page, label, box(r.x, r.y, r.w, 36), 18, accent);
        const step = (r.h - 50) / notes.length;
        notes.forEach((note, i) => text(page, note, box(r.x, r.y + 50 + step * i, r.w, step - 8), i ? 20 : 23, i ? muted : bold, 16));
      } else if (strip) {
        const r = slots.chart.notes;
        rule(page, r, brand.surface);
        text(page, label, box(r.x + 22, r.y + 5, 150, r.h - 10), 17, { ...accent, role: 'bottom-strip' }, 14);
        text(page, notes.join('\n'), box(r.x + 190, r.y + 5, r.w - 212, r.h - 10), 20, bold, 16);
      }
      page.notes.push(...notes);
      return page;
    });
  });
}

export function metrics(page: Page, stats: ReportKpi[], area: Box, column = false) {
  if (!stats.length) return;
  const gap = column ? 0 : 28;
  const span = column ? area.w : (area.w + gap) / stats.length - gap;
  const height = column ? area.h / stats.length : area.h;
  if (column) rule(page, area, brand.graphite);
  stats.forEach((stat, i) => {
    const x = area.x + (column ? 24 : (span + gap) * i);
    const w = column ? span - 48 : span;
    const top = area.y + (column ? height * i : 0);
    const h = Math.min(height, 202), y = top + (height - h) / 2;
    if (column && i) rule(page, box(x, top, w, 1), brand.muted);
    if (!column) rule(page, box(x, top, w, 2), brand.line);
    const label = { color: column ? brand.surface : brand.muted, role: 'kpi' } as const;
    const value = column ? stat.tone === 'neutral' ? brand.lime : brand.paper : toneHex(stat.tone);
    text(page, stat.label, box(x, y + 4, w, h * .26), 18, label, 14);
    text(page, stat.value, box(x, y + h * .26 + 5, w, h * .46), Math.min(56, Math.floor(h * .34)),
      { ...bold, color: value, role: 'kpi' }, 19);
    text(page, stat.compare, box(x, y + h * .73 + 4, w, h * .27 - 5), 15, label, 13);
  });
}

export function summary(ctx: Context, item: Extract<DeckPage, { kind: 'summary' }>) {
  const { doc, t: { tr }, template } = ctx;
  const s = doc.summary;
  const page = heading(tr('doc.summary.title'), doc.cover.kind, 'summary');
  const lead = item.leadFigure && canShare(item.leadFigure, ctx.zone) ? item.leadFigure : undefined;
  const points = s.points.map(point => [plain(point.text), point.figureNumber ? tr('doc.figure.prefix', { number: point.figureNumber })
    : references(point.refs)].filter(Boolean).join('  ·  '));
  const facts = [...new Set([item.conclusion, ...points, s.impact && tr('doc.summary.impact') + '  ·  ' + s.impact, s.evidenceReview, s.openGap]
    .filter((v): v is string => !!v && v !== '—').map(plain))];
  page.notes.push(...facts, ...item.recommendations);
  const headline = facts.shift() || doc.cover.title;
  // A narrow insight rail is used only when the actual type can fit it.
  const column = template.summary === 'column' && item.kpis.length >= 2 &&
    (!lead || linesFor(headline, 842, 28, bold).length <= 2);
  const layout = column ? slots.overview.column : slots.overview.row;
  const stats = item.kpis.map(stat => stat.compare === tr('doc.kpi.compareNone') ? { ...stat, compare: '' } : stat);
  metrics(page, stats, layout.stats, column);
  const body = item.kpis.length ? { ...layout.text } : box(48, 176, lead ? 584 : 1184, 464);
  if (!lead) {
    body.w = 1232 - body.x;
    body.h = 640 - body.y;
  } else {
    const frame = item.kpis.length ? layout.chart : box(672, 176, 560, 464);
    placeFigure(page, lead, frame, ctx, '', editableChart(lead.block, ctx.zone));
  }
  // In the investigation template the lead plot takes the lower right.
  // Compact facts above it share a row, instead of becoming isolated footnotes.
  if (column && lead && facts.length) {
    const columns = Math.min(2, facts.length);
    const w = (body.w + 24) / columns - 24;
    const head = linesFor(headline, body.w, 28, bold).length > 1 ? 74 : 54;
    const h = (body.h - head - 4) / Math.ceil(facts.length / columns);
    if (facts.length <= 4 && facts.every(fact => linesFor(fact, w - 18, 16).length * 22 <= h - 4)) {
      text(page, headline, { ...body, h: head }, 30, { ...bold, role: 'conclusion' }, 20);
      rule(page, box(body.x, body.y + head + 1, body.w, 1), brand.line);
      facts.forEach((fact, i) => {
        const x = body.x + (w + 24) * (i % columns), y = body.y + head + 4 + h * Math.floor(i / columns);
        rule(page, box(x, y + h / 2 - 3, 6, 6), brand.cobalt);
        text(page, fact, box(x + 18, y + 2, w - 18, h - 4), 17, muted, 16);
      });
      return page;
    }
  }
  const size = body.w > 800 ? 32 : 28;
  const h = facts.length ? Math.min(body.h * .66, Math.max(66, linesFor(headline, body.w, size, bold).length * size * 1.4)) : body.h;
  text(page, headline, { ...body, h }, size, { ...bold, role: 'conclusion' }, 20);
  let y = body.y + h + 10;
  for (const fact of facts) {
    const maxH = body.y + body.h - y;
    const need = Math.max(52, linesFor(fact, body.w - 28, 19).length * 26 + 14);
    if (need > maxH + 6) {
      page.overflow.push(fact);
      continue;
    }
    rule(page, box(body.x, y + 2, body.w, 1), brand.line);
    rule(page, box(body.x, y + need / 2 - 3, 7, 7), brand.cobalt);
    text(page, fact, box(body.x + 24, y + 4, body.w - 24, need - 4), 19, muted, 17);
    y += need;
  }
  return page;
}
