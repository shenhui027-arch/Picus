import type { ReportAppendix, ReportTable } from './reportDoc';
import type { Deck, DeckPage } from './reportDeck';
import { editableChart, blockQuality } from './exportPlan';
import { canShareChart } from './deckCharts';
import { box, linesFor, rule, tableParts, text, type Box, type Page, type Sheet, type TablePart } from './pptxLayout';
import { references, timelineRows, blockSheet, appendixSheet, narrative } from './pptxContent';
import { accent, bold, counter, heading, muted, prose, type Context } from './deckFrames';
import { brand, slots } from './deckTemplates';
import { figures, placeFigure, metrics } from './deckFigures';
import { plotTracks } from './deckTracks';
import { analyticalPage } from './deckAnalytical';
import { distributePixels } from './deckTableLayout';
import { WARN } from './wordStyles';

// All tables share the same top and caption baselines. Row expansion
// happens on the pixel grid, so the final rule never drifts between media.
function spread(part: TablePart, area: Box) {
  const count = part.rows.length - 1;
  const spare = Math.max(0, area.h - part.pos.h);
  const gaps = distributePixels(spare, Array(count).fill(1));
  part.pos.y = area.y;
  part.pos.h += spare;
  for (let i = 0; i < count; i++) part.heights[i + 1] += gaps[i];
}

export function tables(ctx: Context, title: string, section: string, data: Sheet, source = '',
  notes: string[] = [], kind: Page['kind'] = 'table', complete?: Sheet) {
  const caption = [data.note, source].filter(Boolean).join('  ·  ');
  const extras: string[] = [];
  const frame = slots.table.full;
  const parts = tableParts(data, frame, extras, complete);
  return parts.map((part, i) => {
    const page = heading(title, section, kind, i > 0);
    page.layout = 'full';
    if (i === 0) page.overflow.push(...extras);
    spread(part, frame);
    page.items.push(part);
    counter(page, i + 1, parts.length);
    // Caption and optional derived reading share the same reserved footer.
    // Never move a row to an extra sheet just to repeat a value below it.
    const dock = slots.table.source;
    const detail = notes.join('  ·  ');
    const sourceStyle = { color: data.note ? WARN : brand.muted, role: 'source' } as const;
    const fits = (value: string, width: number) => linesFor(value, width, 15, bold).length <= 2;
    const noteWidth = caption ? 544 : dock.w;
    if (detail && fits(detail, noteWidth - 32) && (!caption || fits(caption, dock.w - noteWidth - 28))) {
      rule(page, box(dock.x, dock.y, noteWidth, dock.h), brand.surface);
      text(page, detail, box(dock.x + 16, dock.y, noteWidth - 32, dock.h), 17, bold, 15);
      if (caption) text(page, caption, box(dock.x + noteWidth + 28, dock.y, dock.w - noteWidth - 28, dock.h),
        16, { ...sourceStyle, align: 'right' }, 14);
    } else if (caption) text(page, caption, dock, 16, sourceStyle, 14);
    page.notes.push(...notes, caption, ctx.t.tr('deck.tableRowsCount', { count: data.rows.length }));
    return page;
  });
}

function timeline(ctx: Context, table: ReportTable, section: string, source: string) {
  const rows = timelineRows(table.block, ctx.t, ctx.zone);
  const horizontal = ctx.template.timeline === 'horizontal' && rows.length >= 2 && rows.length <= 5 &&
    rows.every(r => linesFor(r.body, 1152 / rows.length - 26, 20).length <= 6);
  const count = Math.ceil(rows.length / 5);
  const perPage = Math.ceil(rows.length / count);
  return Array.from({ length: count }, (_, i) => {
    const p = heading(table.caption, section, 'table', i > 0);
    p.layout = horizontal ? 'timeline-h' : 'timeline-v';
    counter(p, i + 1, count);
    const events = rows.slice(i * perPage, (i + 1) * perPage);
    const step = horizontal ? 1184 / events.length : Math.min(153, 416 / events.length);
    const mid = 379 - (events.length - 1) * step / 2;
    if (events.length > 1) {
      rule(p, horizontal ? box(60, 321, 1172, 2) : box(304, mid, 2, step * (events.length - 1)), brand.line);
    }
    events.forEach((event, j) => {
      const x = horizontal ? 60 + j * step : 305;
      const y = horizontal ? 322 : mid + j * step;
      p.items.push({ kind: 'event', pos: box(x - 8, y - 8, 16, 16), color: event.color });
      const time = horizontal ? event.time.replace(' ', '\n') : event.time;
      text(p, time, horizontal ? box(x - 8, 202, step - 22, 89) : box(48, y - 32, 231, 64), horizontal ? 23 : 20, bold, 16);
      text(p, event.body, horizontal ? box(x - 8, 355, step - 24, 183) : box(344, y - step / 2 + 3, 888, step - 6), 21, {}, 16);
    });
    const note = [ctx.t.tr('doc.figure.timezoneNote', { tz: ctx.zone }), source].filter(Boolean).join('  ·  ');
    text(p, note, slots.table.source, 16, { ...muted, role: 'source' });
    p.notes.push(note);
    return p;
  });
}

export function blockPages(ctx: Context, item: Extract<DeckPage, { kind: 'table' }>): Page[] {
  const { t, zone } = ctx;
  const { table, title, section, shownRows, totalRows, appendixRef } = item;
  const { block } = table;
  const quality = blockQuality(block);
  const source = [table.number > 0 && t.tr('doc.table.prefix', { number: table.number }),
    table.source || references(block.refs), quality.partial && t.tr('export.partialData'),
    shownRows < totalRows && appendixRef && item.completeDetails
      ? t.tr('deck.fullListInAppendix', { shown: shownRows, total: totalRows, appendix: appendixRef })
      : (quality.truncated || shownRows < totalRows || !!item.truncated) && t.tr('blocks.truncated')].filter(Boolean).join('  ·  ');
  if (block.type === 'timeline') {
    const pages = timeline(ctx, table, section, source);
    if (pages.length) return pages;
  }
  const data = blockSheet(table, t, zone);
  if (data && !item.truncated && (block.type === 'ranking' || block.type === 'waterfall')) {
    const page = heading(title, section);
    if (plotTracks(page, ctx, block, data, slots.table.full)) {
      page.notes.push(...item.summaryNotes ?? [], source);
      text(page, source, slots.table.source, 16, { ...muted, role: 'source' }, 14);
      if (!page.overflow.length) return [page];
    }
  }
  if (data && !item.appendixRef && !item.truncated && !quality.partial && !quality.truncated && quality.state !== 'missing') {
    const analytical = analyticalPage(ctx, table, data, title, section, source);
    if (analytical) {
      analytical.notes.push(...item.summaryNotes ?? []);
      return [analytical];
    }
  }
  if (block.type === 'comparison' && data?.rows.length === 1 && !item.appendixRef) {
    const [label, before, after, change] = data.rows[0];
    const frame = slots.comparison;
    const p = heading(title, section);
    p.layout = 'comparison';
    text(p, label.text, frame.label, 25, bold, 18);
    const cells = [frame.before, frame.after, frame.change];
    [before, after, change].forEach((value, j) => {
      const { x, y, w, h } = cells[j];
      if (j === 2) rule(p, cells[j], brand.surface);
      rule(p, box(x, y, w, 3), j === 1 ? brand.cobalt : brand.line);
      const pad = j === 2 ? 22 : 0;
      text(p, data.headers[j + 1], box(x + pad, y + 18, w - 2 * pad, 50), 20, muted, 16);
      text(p, value.text, box(x + pad, y + 72, w - 2 * pad, h - 85), [53, 58, 30][j],
        { bold: j !== 0, color: value.color || brand.ink, role: 'kpi' }, 18);
    });
    text(p, source, slots.table.source, 16, { ...muted, role: 'source' });
    return [p];
  }
  if (block.type !== 'comparison' && item.kpis?.length && !item.appendixRef) {
    const p = heading(title, section);
    p.layout = 'metrics';
    metrics(p, item.kpis, box(48, 253, 1184, 230));
    text(p, source, slots.table.source, 16, { ...muted, role: 'source' });
    return [p];
  }
  if (data?.rows.length) {
    const complete = item.completeTable && blockSheet(item.completeTable, t, zone);
    return tables(ctx, title, section, data, source, item.summaryNotes?.slice(0, 2), 'table', complete || undefined);
  }
  const paragraphs = narrative(block, t, zone).filter(value => value.trim());
  if (!paragraphs.length) paragraphs.push(t.tr('blocks.missingData'));
  if (source) paragraphs.push(source);
  return prose(title, section, paragraphs, block.type === 'log_excerpt');
}

export function board(ctx: Context, item: Extract<DeckPage, { kind: 'board' }>) {
  const p = heading(item.title, item.section, 'board');
  const cells = item.cells;
  const rows = Math.max(...cells.map(c => c.row + c.rowSpan - 1));
  const pitch = (464 + 20) / rows;
  const col = (1184 + 24) / 12;
  const fit = cells.every(cell => {
    const { block, figure } = cell;
    const area = box(48 + (cell.col - 1) * col, 176 + (cell.row - 1) * pitch, col * cell.span - 24, pitch * cell.rowSpan - 20);
    if (figure) {
      const chart = editableChart(figure.block, ctx.zone, ctx.t.lookup);
      if (area.h < 300 || area.w < 536 || (chart && !canShareChart(chart))) return false;
      placeFigure(p, figure, area, ctx, '', chart);
      return true;
    }
    const table = cell.table || { block, caption: cell.title, number: 0 };
    const sheet = blockSheet(table, ctx.t, ctx.zone);
    const source = [cell.source || references(block.refs), sheet?.note].filter(Boolean).join('  ·  ');
    // Every cell in a row reserves the same space for its heading and
    // citations, including cells without a source note.
    const body = box(area.x, area.y + 48, area.w, area.h - 92);
    if (body.h < 116) return false;
    text(p, cell.title, box(area.x, area.y, area.w, 44), 20, accent, 16);
    if (sheet?.rows.length) {
      if (!plotTracks(p, ctx, block, sheet, body)) {
        const parts = tableParts(sheet, body, p.overflow);
        if (parts.length !== 1 || parts[0].pos.h > body.h) return false;
        spread(parts[0], body);
        p.items.push(parts[0]);
      }
    } else {
      const value = narrative(block, ctx.t, ctx.zone).join('\n');
      if (!value) return false;
      text(p, value, body, 22, { mono: block.type === 'log_excerpt' }, 17);
    }
    if (source) text(p, source, box(area.x, area.y + area.h - 39, area.w, 39), 15, { ...muted, role: 'source' }, 14);
    return p.overflow.length === 0;
  });
  if (fit) return [p];
  return cells.flatMap(c => {
    if (c.figure) return figures(ctx, { kind: 'figure', title: c.title, section: item.section, rhythm: 'dense',
      layout: 'full', figures: [c.figure], notes: [] });
    return blockPages(ctx, { kind: 'table', section: item.section, rhythm: 'dense', layout: 'full', title: c.title,
      table: c.table || { number: 0, block: c.block, caption: c.title, source: c.source }, shownRows: 1, totalRows: 1 });
  });
}

type AppendixPart = { appendix: ReportAppendix; items: ReportAppendix['items'] };
export function appendices(ctx: Context, deck: Deck, group: Extract<DeckPage, { kind: 'appendix' }>, seen: Set<ReportTable>) {
  const { tr } = ctx.t;
  const result: Page[] = [];
  const ordinary: AppendixPart[] = [];
  for (const { appendix, items } of [group, ...group.more ?? []]) {
    const body: ReportAppendix['items'] = [];
    for (const item of items) {
      const table = deck.details.get(item);
      if (!table) body.push(item);
      else if (!seen.has(table)) {
        seen.add(table);
        const data = blockSheet(table, ctx.t, ctx.zone);
        const label = tr('doc.appendix.prefix', { letter: appendix.letter });
        const pages = data?.rows.length ? tables(ctx, table.caption, label + '   /   ' + appendix.title, data,
          table.source || references(table.block.refs), [], 'appendix') : prose(table.caption, label, narrative(table.block, ctx.t, ctx.zone));
        for (const page of pages) page.appendices = [appendix.letter];
        result.push(...pages);
      }
    }
    if (body.length) ordinary.push({ appendix, items: body });
  }
  const label = (part: AppendixPart) => tr('doc.appendix.prefix', { letter: part.appendix.letter });
  const sheet = (part: AppendixPart) => appendixSheet({ ...part.appendix, items: part.items }, ctx.t);
  // Pack short neighbouring appendices on the same page. Actual measured
  // heights decide which fit. Keep every section heading and reference.
  const out: Page[] = [];
  const measured = ordinary.map(part => {
    const extras: string[] = [];
    const parts = tableParts(sheet(part), slots.table.full, extras);
    return extras.length || parts.length !== 1 ? undefined : parts[0];
  });
  const notice = (part: AppendixPart) => part.appendix.letter === 'A' ? tr('export.queryOmitted') : '';
  for (let i = 0; i < ordinary.length;) {
    const part = ordinary[i];
    const gap = 24, labelH = 41;
    const total = (j: number) => (measured[j]?.pos.h ?? Infinity) + labelH;
    let end = i + 1, used = total(i);
    while (end < ordinary.length && used + gap + total(end) <= slots.body.h) {
      used += gap + total(end);
      end++;
    }
    if (end === i + 1) {
      const pages = tables(ctx, part.appendix.title, label(part), sheet(part), notice(part), [], 'appendix');
      for (const p of pages) p.appendices = [part.appendix.letter];
      out.push(...pages);
    } else {
      const p = heading(tr('deck.appendixShort'), ctx.doc.cover.kind, 'appendix');
      p.appendices = ordinary.slice(i, end).map(value => value.appendix.letter);
      const gaps = distributePixels(slots.body.h - used, ordinary.slice(i, end).map((_, k) => measured[k + i]!.rows.length - 1));
      let y = slots.body.y;
      for (let j = i; j < end; j++) {
        const row = ordinary[j], table = measured[j]!;
        const info = notice(row);
        text(p, label(row) + '   /   ' + row.appendix.title, box(48, y, info ? 680 : 1184, 38), 20, accent);
        if (info) text(p, info, box(740, y, 492, 38), 15, { ...muted, align: 'right', role: 'source' });
        spread(table, { ...table.pos, y: y + labelH, h: table.pos.h + gaps[j - i] });
        p.items.push(table);
        y += gap + total(j);
      }
      out.push(p);
    }
    i = end;
  }
  return [...out, ...result];
}
