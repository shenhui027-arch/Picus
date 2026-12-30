import { placeCapacity } from './deckCapacity';
import { planFlow } from './deckFlow';
import { figureSheet } from './figureSheet';
import { placeHeatmap } from './deckHeatmap';
import { placeTopology } from './deckTopology';
import { topologyDirectory } from './topologyDirectory';
import { numberedTopology, renderTopologyToSvg } from './topologyFigure';
import type { ReportFigure, ReportKpi } from './reportDoc';
import type { DeckPage } from './reportDeck';
import { canShareChart, splitOfficeChart } from './deckCharts';
import { blockQuality, editableChart, type OfficeChart } from './exportPlan';
import { box, linesFor, measure, rule, text, type Box, type Page, type Sheet } from './pptxLayout';
import { accent, bold, counter, heading, inset, muted, type Context } from './deckFrames';
import { readingRail } from './deckReadings';
import { brand, slots } from './deckTemplates';
import { plain, references } from './pptxContent';
import { toneHex } from './wordStyles';
import type { ChartBlockData, TopologyBlockData } from './types';

function canShare(fig: ReportFigure, ctx: Context) {
  const chart = editableChart(fig.block, ctx.zone, ctx.t.lookup);
  if (chart) return canShareChart(chart);
  if (fig.svg || fig.block.type === 'topology') return false;
  const data = (fig.block.data ?? {}) as ChartBlockData;
  if (data.kind === 'sankey' || data.kind === 'heatmap') return false;
  return (data.series?.length ?? 0) <= 3 && (data.categories?.length ?? 0) <= 6 &&
    (data.series ?? []).every(s => measure(s.label || '', 14) <= 125);
}

export function placeFigure(page: Page, fig: ReportFigure, pos: Box, ctx: Context, title: string, chart?: OfficeChart) {
  const { tr } = ctx.t;
  const { block } = fig;
  const quality = blockQuality(block);
  const sampling = quality.samplingNotice && tr('chart.coverage.' + quality.samplingNotice);
  const flags = [sampling || (quality.partial && tr('export.partialData')), quality.truncated && tr('blocks.truncated')];
  const key = tr('doc.figure.prefix', { number: fig.number });
  const addDirectory = (title: string, sheet: Sheet) => {
    const source = [fig.source, ...flags].filter(Boolean).join('  ·  ');
    (page.directories ??= []).push({ title: key + '   /   ' + title, sheet, source });
  };
  const type = block.type === 'chart' ? ctx.t.lookup('chart.kinds.' + ((block.data as ChartBlockData | undefined)?.kind || 'line')) : '';
  const label = chart?.part ? '' : [fig.caption, block.title, block.subject?.metric, type]
    .find(name => name?.trim() && name.trim() !== title.trim() && name.trim() !== fig.subcaption);
  const caption = [key, ...flags, label, fig.subcaption].filter(Boolean).join('  ·  ');
  text(page, caption, box(pos.x, pos.y, pos.w, 44), 17, accent, 15);
  const main = box(pos.x, pos.y + 48, pos.w, pos.h - 92);
  if (quality.state === 'missing') {
    text(page, tr('blocks.missingData'), main, 22, { ...muted, align: 'center' });
  } else {
    if (chart?.detailLabel && linesFor(chart.detailLabel, main.w, 16, bold).length > 5) page.overflow.push(chart.detailLabel);
    const first = page.items.length;
    const complete = !chart && !fig.svg && block.state === 'ok' && !quality.partial && !quality.truncated;
    let vector = false;
    let figure = fig;
    if (block.type === 'chart' && block.data) {
      const data = block.data as ChartBlockData;
      if (data.kind === 'sankey') {
        const flow = complete && planFlow(data, main, ctx);
        if (flow) {
          for (const band of flow.bands) page.items.push({ kind: 'band', ...band });
          page.items.push(...flow.items);
          vector = true;
        }
        // A flow is a sum at each port. Preserve the original, directed
        // links as an editable table, including repeated or zero-valued rows.
        const sheet = figureSheet(block, ctx.t, ctx.zone);
        if (sheet?.rows.length) addDirectory(tr('deck.flowDirectory'), sheet);
      } else if (complete) {
        if (data.kind === 'heatmap') vector = placeHeatmap(page, data, main, ctx);
        else if (data.kind === 'gauge' || data.kind === 'progress') vector = placeCapacity(page, data, main, ctx);
      }
    } else if (block.type === 'topology' && block.data) {
      const data = block.data as TopologyBlockData;
      vector = complete && placeTopology(page, data, main, ctx);
      if (!vector) {
        const sheet = topologyDirectory(data, ctx.t);
        if (sheet) {
          addDirectory(tr('deck.topologyDirectory'), sheet);
          // Never let the compact form manufacture a label for a hidden
          // node: the directory numbers only the visible source rows.
          vector = complete && !!data.nodes?.every(node => node.name?.trim()) &&
            placeTopology(page, numberedTopology(data), main, ctx);
        }
        if (!vector) {
          const svg = renderTopologyToSvg(data, main.w, ctx.t, ctx.template.interior.scheme);
          if (svg) figure = { ...fig, svg };
        }
      }
    }
    if (vector) {
      (page.drawings ??= []).push({ first, end: page.items.length, pos: main, key: block.key, caption: fig.caption });
    } else page.items.push({ kind: 'figure', pos: main, figure, chart });
  }
  text(page, fig.source, box(pos.x, pos.y + pos.h - 40, pos.w, 40), 15, { ...muted, role: 'source' }, 14);
  page.notes.push(chart?.part ? title : fig.caption, fig.source, references(block.refs));
  if (sampling) page.notes.push(sampling);
}

export function figures(ctx: Context, item: Extract<DeckPage, { kind: 'figure' }>) {
  const { title, section, notes, figures: group } = item;
  if (group.length === 2 && group.every(f => canShare(f, ctx))) {
    const page = heading(title, section, 'figure');
    page.layout = 'pair';
    group.forEach((fig, i) => placeFigure(page, fig, slots.chart.pair[i], ctx, '', editableChart(fig.block, ctx.zone, ctx.t.lookup)));
    rule(page, box(640, 176, 1, 464), brand.line);
    return [page];
  }
  return group.flatMap(fig => {
    const original = editableChart(fig.block, ctx.zone, ctx.t.lookup);
    const charts = original ? splitOfficeChart(original) : [undefined];
    const kind = fig.block.type === 'chart' ? (fig.block.data as ChartBlockData | undefined)?.kind : undefined;
    const dense = (original && !canShareChart(original)) || fig.block.type === 'topology' ||
      kind === 'sankey' || kind === 'gauge' || kind === 'progress';
    // A peak in the first series is not a takeaway for the other groups.
    // Keep their shared subject, detail label, numeric axis and source.
    const name = charts.length > 1 ? fig.block.title || fig.block.subject?.metric || ctx.t.tr('doc.figure.defaultCaption')
      : group.length > 1 ? fig.caption : title;
    return charts.map((chart, index) => {
      const page = heading(name, section, 'figure', index > 0);
      counter(page, index + 1, charts.length);
      const rail = chart && !dense && group.length === 1 ? readingRail(ctx, fig, chart, notes, name) : undefined;
      const aside = !dense && (rail?.kind === 'split' || notes.length > 2);
      const strip = notes.length > 0 && !aside && !dense;
      page.layout = aside ? 'split' : strip ? 'bottom-strip' : 'full';
      placeFigure(page, fig, aside ? slots.chart.split[0] : strip ? slots.chart.strip : slots.chart.full, ctx, name, chart);
      const label = ctx.t.tr('deck.readingNotes');
      if (rail) rail.draw(page);
      else if (aside) {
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
      if (!chart?.part) page.notes.push(...notes);
      return page;
    });
  });
}

export function metrics(page: Page, stats: ReportKpi[], area: Box, column = false) {
  if (!stats.length) return;
  const gap = column ? 0 : 28;
  const span = column ? area.w : (area.w + gap) / stats.length - gap;
  const height = column ? area.h / stats.length : area.h;
  // Numbers and their unit form one typographic line. Budget the whole
  // group for bold Office glyphs rather than breaking a unit onto a new row.
  const valueWidth = column ? span - 48 : span;
  const widest = Math.max(1, ...stats.map(stat => measure(stat.value, 1, bold)));
  const valueSize = Math.max(20, Math.min(56, Math.floor(height * .34), Math.floor(valueWidth / (1.12 * widest))));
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
    text(page, stat.value, box(x, y + h * .26 + 5, w, h * .46), valueSize,
      { ...bold, color: value, role: 'kpi' }, 19);
    text(page, stat.compare, box(x, y + h * .73 + 4, w, h * .27 - 5), 15, label, 13);
  });
}

// The subject, the readings and the plot are independent inputs. These
// arrangements are only used when every fact can stay on the summary.
function featuredSummary(page: Page, ctx: Context, lead: ReportFigure, headline: string, facts: string[], stats: ReportKpi[]) {
  const mode = ctx.template.summary;
  const chart = editableChart(lead.block, ctx.zone, ctx.t.lookup);
  if (!chart || (mode !== 'focus' && mode !== 'report') || stats.length < 2 || stats.length > 4 || facts.length > 4) return false;
  const frame = slots.overview[mode];
  const focus = mode === 'focus';
  const area = focus ? frame.lead : slots.overview.report.text;
  const cols = focus && facts.length > 1 ? 2 : 1;
  const h = focus ? 104 : area.h;
  const w = (area.w + 20) / cols - 20;
  const pitch = h / Math.max(1, Math.ceil(facts.length / cols));
  if (linesFor(headline, frame.lead.w, 29, bold).length > 2 ||
      facts.some(f => linesFor(f, w - 17, 16).length * 22 > pitch - 5)) return false;
  text(page, headline, frame.lead, focus ? 31 : 36, { ...bold, role: 'conclusion' }, 27);
  const top = focus ? 640 - h : area.y;
  facts.forEach((f, i) => {
    const x = area.x + (i % cols) * (w + 20);
    const y = top + Math.floor(i / cols) * pitch;
    rule(page, box(x, y, w, 1), brand.line);
    rule(page, box(x, y + pitch / 2 - 3, 6, 6), brand.cobalt);
    text(page, f, box(x + 17, y + 3, w - 17, pitch - 5), 19, muted, 16);
  });
  const plot = focus && facts.length ? { ...frame.chart, h: top - frame.chart.y - 5 } : frame.chart;
  placeFigure(page, lead, plot, ctx, '', chart);
  metrics(page, stats, frame.stats, focus);
  return true;
}

export function summary(ctx: Context, item: Extract<DeckPage, { kind: 'summary' }>) {
  const { doc, t: { tr }, template } = ctx;
  const s = doc.summary;
  const page = heading(tr('doc.summary.title'), doc.cover.kind, 'summary');
  const lead = item.leadFigure && canShare(item.leadFigure, ctx) ? item.leadFigure : undefined;
  const points = s.points.map(point => [plain(point.text), point.figureNumber ? tr('doc.figure.prefix', { number: point.figureNumber })
    : references(point.refs)].filter(Boolean).join('  ·  '));
  const facts = [...new Set([item.conclusion, ...points, s.impact && tr('doc.summary.impact') + '  ·  ' + s.impact, s.evidenceReview, s.openGap]
    .filter((v): v is string => !!v && v !== '—').map(plain))];
  page.notes.push(...facts, ...item.recommendations);
  const headline = facts.shift() || doc.cover.title;
  // A narrow insight rail is used only when the actual type can fit it.
  const stats = item.kpis.map(stat => stat.compare === tr('doc.kpi.compareNone') ? { ...stat, compare: '' } : stat);
  if (!lead && !stats.length && facts.length > 0 && facts.length <= 5) {
    const article = slots.overview.article;
    const step = article.text.h / facts.length;
    if (linesFor(headline, article.lead.w, 31, bold).length <= 8 &&
        facts.every(fact => linesFor(fact, article.text.w - 24, 18).length * 25 <= step - 8)) {
      text(page, headline, article.lead, 42, { ...bold, role: 'conclusion' }, 28);
      facts.forEach((fact, i) => {
        const { x, y, w } = article.text;
        rule(page, box(x, y + step * i, w, 1), brand.line);
        rule(page, box(x, y + step * (i + .5) - 4, 8, 8), brand.cobalt);
        text(page, fact, box(x + 24, y + step * i + 4, w - 24, step - 8), 23, muted, 18);
      });
      return page;
    }
  }
  if (lead && featuredSummary(page, ctx, lead, headline, facts, stats)) return page;
  const brief = slots.overview.brief;
  if (template.summary === 'brief' && lead && stats.length >= 2 && stats.length <= 4 &&
      linesFor(headline, brief.lead.w, 29, bold).length <= 2 && facts.length <= 4 &&
      facts.every(fact => linesFor(fact, brief.text.w / 2 - 28, 15).length <= 2) &&
      stats.every(kpi => linesFor(kpi.value, brief.stats.w / 2 - 16, 23, bold).length === 1)) {
    text(page, headline, brief.lead, 34, { ...bold, role: 'conclusion' }, 27);
    const n = Math.ceil(stats.length / 2);
    const pitch = (brief.stats.h + 18) / n;
    for (let i = 0; i < n; i++) {
      const row = stats.slice(i * 2, i * 2 + 2);
      metrics(page, row, { ...brief.stats, y: brief.stats.y + pitch * i, h: pitch - 18 });
    }
    const { x, y, w, h } = brief.text;
    const pitchX = (w + 14) / 2, pitchY = h / Math.max(1, Math.ceil(facts.length / 2));
    facts.forEach((fact, i) => {
      const left = x + i % 2 * pitchX, top = y + Math.floor(i / 2) * pitchY;
      rule(page, box(left, top + pitchY / 2 - 3, 7, 7), brand.cobalt);
      text(page, fact, box(left + 18, top, pitchX - 32, pitchY), 18, muted, 15);
    });
    const frame = facts.length ? brief.chart : box(x, y, w, 640 - y);
    placeFigure(page, lead, frame, ctx, '', editableChart(lead.block, ctx.zone, ctx.t.lookup));
    return page;
  }
  const target = slots.overview.column.text;
  const columns = facts.length > 1 ? 2 : 1;
  const cell = (target.w + 24) / columns - 24;
  const head = linesFor(headline, target.w, 28, bold).length > 1 ? 74 : 54;
  const row = (target.h - head - 4) / Math.max(1, Math.ceil(facts.length / columns));
  const factWidth = (i: number) => i % columns === 0 && i === facts.length - 1 ? target.w : cell;
  // Check all facts before committing to the shorter summary column.
  // A final unpaired point has the whole row available.
  const column = template.summary === 'column' && item.kpis.length >= 2 &&
    (!lead || (linesFor(headline, target.w, 28, bold).length <= 2 && facts.length <= 4 &&
      facts.every((fact, i) => linesFor(fact, factWidth(i) - 18, 16).length * 22 <= row - 4)));
  const layout = column ? slots.overview.column : slots.overview.row;
  metrics(page, stats, layout.stats, column);
  const body = item.kpis.length ? { ...layout.text } : box(48, 176, lead ? 584 : 1184, 464);
  if (!lead) {
    body.w = 1232 - body.x;
    body.h = 640 - body.y;
  } else {
    const frame = item.kpis.length ? layout.chart : box(672, 176, 560, 464);
    placeFigure(page, lead, frame, ctx, '', editableChart(lead.block, ctx.zone, ctx.t.lookup));
  }
  if (column && lead && facts.length) {
    text(page, headline, { ...body, h: head }, 30, { ...bold, role: 'conclusion' }, 20);
    rule(page, box(body.x, body.y + head + 1, body.w, 1), brand.line);
    facts.forEach((fact, i) => {
      const x = body.x + (cell + 24) * (i % columns), y = body.y + head + 4 + row * Math.floor(i / columns);
      rule(page, box(x, y + row / 2 - 3, 6, 6), brand.cobalt);
      text(page, fact, box(x + 18, y + 2, factWidth(i) - 18, row - 4), 17, muted, 16);
    });
    return page;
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
