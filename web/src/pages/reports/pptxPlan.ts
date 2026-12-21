import { blockQuality, editableChart } from './exportPlan';
import { deriveFigureNotes, deriveTableSummaryNotes } from './deckNotes';
import { selectSummaryLeadFigure, shouldUseSectionDividers } from './reportDeck';
import {
  createReportTranslator, reportConfirmation, type ReportDoc, type ReportFigure, type ReportSection,
  type ReportSectionItem, type ReportTable,
} from './reportDoc';
import {
  actionSheet, appendixSheet, blockSheet, narrative, plain, references, timelineRows, type Translator,
} from './pptxContent';
import { box, checkPages, field, linesFor, newPage, rule, tableParts, text, type Box, type Page, type Sheet } from './pptxLayout';
import { BRAND, INK_70, LINE_STRONG, LINE_WEAK, WARN, toneHex } from './wordStyles';

const white = 'FFFFFF', onDark = 'C5CDDA';
const bold = { bold: true };
const muted = { color: INK_70 };
const accent = { color: BRAND, bold: true };
const light = { color: white, bold: true };
type Context = { doc: ReportDoc; t: Translator; zone: string };
type Chapter = { title: string; number: string; pages: Page[] };

function heading(title: string, section = '', master: Page['master'] = 'Briefing', repeated = false): Page {
  const page = newPage(master, plain(title));
  if (section && section !== title) text(page, section, box(310, 14, 922, 36), 16, { ...muted, align: 'right' }, 14, true);
  text(page, plain(title), box(48, 74, 1184, 84), 34, bold, 24, repeated);
  return page;
}

function prose(title: string, section: string, body: string[], mono = false): Page[] {
  const size = mono ? 18 : 23;
  const lines = body.filter(value => value.trim()).flatMap(value => linesFor(value, field.w, size, { mono }));
  const max = Math.floor(field.h / (size * 1.48));
  const count = Math.ceil(lines.length / max);
  const perPage = Math.ceil(lines.length / count);
  return Array.from({ length: count }, (_, i) => {
    const page = heading(title, section, 'Briefing', i > 0);
    const chunk = lines.slice(i * perPage, (i + 1) * perPage);
    const h = Math.ceil(size * 1.45 * chunk.length);
    text(page, chunk.join('\n'), { ...field, h }, size, { mono });
    if (count > 1) text(page, (i + 1) + ' / ' + count, box(150, 14, 144, 36), 16, muted);
    return page;
  });
}

// Short frames (e.g. a very long service name in a heading) are allowed to
// abbreviate only when their full text is also placed in the deck.
function finish(pages: Page[], t: Translator): Page[] {
  const printed = new Set<string>();
  return pages.flatMap(page => {
    const full = page.overflow.splice(0).filter(line => !printed.has(line) && printed.add(line));
    return full.length ? [page, ...prose(t.tr('blocks.detail') + t.tr('deck.continuedSuffix'), '', full)] : [page];
  });
}

function cover({ doc, t: { tr } }: Context): Page {
  const c = doc.cover;
  const title = plain(c.fullTitle || c.title);
  const page = newPage('Cover', title, c.kind, doc.meta.footerNotice || '');
  text(page, c.classification + '  ·  ' + c.status, box(344, 30, 888, 42), 18, { color: onDark, align: 'right' }, 15);
  const stats = doc.summary.kpis.filter(k => k.value !== '—').slice(0, 3);
  const width = stats.length ? 772 : 1184;
  const subtitle = [c.kind !== c.title && c.kind, c.object !== '—' && c.object !== c.title && c.object].filter(Boolean).join('  ·  ');
  text(page, title, box(48, 173, width, 181), 58, light, 34);
  text(page, subtitle, box(48, 370, width, 90), 25, { color: onDark }, 18);
  if (doc.meta.footerNotice || doc.meta.aiUnconfirmed) {
    text(page, doc.meta.footerNotice || tr('doc.cover.aiUnconfirmed'), box(48, 480, width, 62), 20, { color: 'FFD38B' }, 16);
  }
  if (stats.length) {
    rule(page, box(863, 168, 1, 362), '454D5C');
    stats.forEach((stat, i) => {
      const y = 176 + (3 - stats.length) * 54 + i * 121;
      text(page, stat.label, box(912, y, 320, 34), 18, { color: onDark }, 14);
      text(page, stat.value, box(912, y + 35, 320, 65), 38, light, 21);
    });
  }
  const confirmation = reportConfirmation(c);
  const info = [
    [tr('doc.cover.reportNo'), c.reportNo + '  ·  ' + c.version],
    ...(c.period ? [[tr('doc.cover.period'), c.period.start + '–' + c.period.end]] : []),
    [tr(c.timestamp.kind === 'published' ? 'doc.cover.publishedAt' : 'doc.cover.generatedAt'), c.timestamp.value],
    [tr(c.review === 'draft' ? 'doc.cover.status' : confirmation ? 'doc.cover.confirmedBy' : 'doc.cover.generatedBy'),
      c.review === 'draft' ? c.reviewLabel || tr('doc.cover.review.draft') : confirmation || c.generatedBy],
  ];
  const steps = c.period ? [0, 222, 608, 953, 1208] : [0, 340, 816, 1208];
  info.forEach(([key, value], i) => {
    const x = 48 + steps[i], w = steps[i + 1] - steps[i] - 24;
    text(page, key, box(x, 590, w, 30), 16, { color: onDark });
    text(page, value, box(x, 626, w, 57), 18, { color: white }, 15);
  });
  return page;
}

function placeFigure(page: Page, fig: ReportFigure, pos: Box, ctx: Context, title: string) {
  const { tr } = ctx.t;
  const { block } = fig;
  const quality = blockQuality(block);
  const caption = [tr('doc.figure.prefix', { number: fig.number }), fig.caption !== title && fig.caption,
    fig.subcaption, quality.partial && tr('export.partialData'), quality.truncated && tr('blocks.truncated')].filter(Boolean).join('  ·  ');
  text(page, caption, box(pos.x, pos.y, pos.w, 46), 18, accent, 15);
  const main = box(pos.x, pos.y + 52, pos.w, pos.h - 102);
  if (quality.state === 'missing') {
    text(page, tr('blocks.missingData'), main, 22, { ...muted, align: 'center' });
  } else {
    page.items.push({ kind: 'figure', pos: main, figure: fig, chart: editableChart(block, ctx.zone) });
  }
  text(page, fig.source, box(pos.x, pos.y + pos.h - 43, pos.w, 43), 15, muted, 14);
  page.notes.push(fig.caption, fig.source, references(block.refs));
}

function summary(ctx: Context) {
  const { doc, t } = ctx;
  const { tr } = t, s = doc.summary;
  const page = heading(tr('doc.summary.title'), doc.cover.kind);
  const lead = selectSummaryLeadFigure(doc);
  const kpis = s.kpis;
  const col = lead ? 554 : 1184;
  const top = kpis.length ? 309 : 176;
  const points = s.points.map(point => [plain(point.text), point.figureNumber ? tr('doc.figure.prefix', { number: point.figureNumber })
    : references(point.refs)].filter(Boolean).join('  ·  '));
  const statements = [s.conclusion, ...points, s.impact && tr('doc.summary.impact') + '  ·  ' + s.impact, s.evidenceReview, s.openGap]
    .filter((v): v is string => !!v).map(plain);
  page.notes.push(...statements);
  if (kpis.length) {
    const step = 1208 / kpis.length;
    kpis.forEach((k, i) => {
      const x = 48 + i * step, w = step - 24;
      text(page, k.label, box(x, 166, w, 31), 18, muted, 15);
      text(page, k.value, box(x, 199, w, 52), 36, { bold: true, color: toneHex(k.tone) }, 21);
      text(page, k.compare, box(x, 255, w, 34), 16, muted, 14);
      if (i) rule(page, box(x - 13, 173, 1, 106), LINE_WEAK);
    });
    rule(page, box(48, 299, 1184, 1), LINE_STRONG);
  }
  if (lead) placeFigure(page, lead, box(647, top, 585, 646 - top), ctx, '');
  const headline = statements[0] || doc.cover.title;
  const secondary = statements.slice(1);
  const h = Math.min(secondary.length ? 141 : 229, Math.max(84, linesFor(headline, col, 29, bold).length * 42));
  text(page, headline, box(48, top, col, h), 29, bold, 20);
  if (secondary.length) {
    const gap = Math.min(76, (640 - top - h - 12) / secondary.length);
    secondary.forEach((point, i) => {
      const y = top + h + 12 + i * gap;
      rule(page, box(48, y, col, 1), LINE_WEAK);
      text(page, point, box(48, y + 2, col, gap - 3), 20, muted, 15);
    });
  }
  return page;
}

function figures(ctx: Context, section: ReportSection, group: ReportFigure[]) {
  const title = group.length === 1 ? group[0].caption : section.title;
  const page = heading(title, section.title);
  if (group.length > 1) {
    for (const [i, fig] of group.entries()) placeFigure(page, fig, box(48 + i * 608, 164, 576, 486), ctx, '');
    rule(page, box(640, 182, 1, 446), LINE_WEAK);
    return page;
  }
  const fig = group[0];
  const { notes } = deriveFigureNotes(fig, section.lead, false, [], new Set(), title, ctx.t);
  const aside = notes.length > 1;
  placeFigure(page, fig, box(48, 164, aside ? 799 : 1184, aside ? 486 : notes.length ? 404 : 486), ctx, title);
  if (aside) {
    rule(page, box(873, 174, 1, 461), LINE_STRONG);
    text(page, ctx.t.tr('deck.readingNotes'), box(905, 173, 327, 40), 18, accent);
    notes.forEach((note, i) => text(page, note, box(905, 230 + i * 135, 327, 118), i ? 21 : 24, i ? muted : bold, 17));
  } else if (notes.length) {
    rule(page, box(48, 577, 1184, 1), LINE_STRONG);
    text(page, ctx.t.tr('deck.readingNotes'), box(48, 585, 170, 59), 18, accent, 15);
    text(page, notes[0], box(244, 585, 988, 59), 21, bold, 17);
  }
  page.notes.push(...notes);
  return page;
}

function tables(ctx: Context, title: string, section: string, data: Sheet, source = '', notes: string[] = [], evidence = false) {
  const { tr } = ctx.t;
  const caption = [data.note, source].filter(Boolean).join('  ·  ');
  const extras: string[] = [];
  const body = box(48, 174, 1184, caption || notes.length ? 386 : 466);
  const parts = tableParts(data, body, extras);
  return parts.map((part, i) => {
    const page = heading(title, section, evidence ? 'Evidence' : 'Briefing', i > 0);
    page.items.push(part);
    if (i === 0) page.overflow.push(...extras);
    if (parts.length > 1) text(page, (i + 1) + ' / ' + parts.length, box(150, 14, 144, 36), 16, muted);
    if (notes.length) text(page, notes.join('  ·  '), box(48, 568, 1184, 40), 19, bold, 15);
    if (caption) text(page, caption, box(48, notes.length ? 610 : 575, 1184, notes.length ? 40 : 68), 16, data.note ? { color: WARN } : muted, 14);
    page.notes.push(...notes, caption, tr('deck.tableRowsCount', { count: data.rows.length }));
    return page;
  });
}

function timeline(ctx: Context, table: ReportTable, section: string): Page[] {
  const rows = timelineRows(table.block, ctx.t, ctx.zone);
  const count = Math.ceil(rows.length / 5);
  const perPage = Math.ceil(rows.length / count);
  return Array.from({ length: count }, (_, i) => {
    const page = heading(table.caption, section, 'Briefing', i > 0);
    const events = rows.slice(i * perPage, (i + 1) * perPage);
    const step = Math.min(128, 430 / events.length), mid = 176 + step / 2;
    if (events.length > 1) rule(page, box(308, mid, 2, step * (events.length - 1)), LINE_STRONG);
    events.forEach((event, j) => {
      const y = mid + j * step;
      page.items.push({ kind: 'event', pos: box(301, y - 8, 16, 16), color: event.color });
      text(page, event.time, box(48, y - 29, 229, 58), 21, bold, 17);
      text(page, event.body, box(350, y - step / 2 + 4, 882, step - 8), 22, {}, 17);
    });
    const note = [ctx.t.tr('doc.figure.timezoneNote', { tz: ctx.zone }), references(table.block.refs),
      blockQuality(table.block).truncated && ctx.t.tr('blocks.truncated')].filter(Boolean).join('  ·  ');
    text(page, note, box(48, 611, 1184, 40), 16, muted);
    page.notes.push(note);
    return page;
  });
}

function blockPages(ctx: Context, table: ReportTable, section: ReportSection): Page[] {
  const { block } = table;
  const { t, zone } = ctx;
  const title = table.caption;
  const quality = blockQuality(block);
  const source = [table.number > 0 && t.tr('doc.table.prefix', { number: table.number }),
    table.source || references(block.refs), quality.truncated && t.tr('blocks.truncated'),
    quality.partial && t.tr('export.partialData')].filter(Boolean).join('  ·  ');
  if (block.type === 'timeline') {
    const pages = timeline(ctx, table, section.title);
    if (pages.length) return pages;
  }
  const data = blockSheet(table, t, zone);
  if (data?.rows.length) {
    const notes = deriveTableSummaryNotes(table, title, [], data.rows.length, t).slice(0, 1);
    return tables(ctx, title, section.title, data, source, notes);
  }
  const paragraphs = narrative(block, t, zone).filter(value => value.trim());
  if (!paragraphs.length) paragraphs.push(t.tr('blocks.missingData'));
  if (source) paragraphs.push(source);
  return prose(title, section.title, paragraphs, block.type === 'log_excerpt');
}

function bySection(ctx: Context, section: ReportSection): Chapter {
  const pages: Page[] = [];
  const items: ReportSectionItem[] = section.items ?? [
    ...section.figures.map(figure => ({ kind: 'figure' as const, figure })),
    ...section.tables.map(table => ({ kind: 'table' as const, table })),
    ...section.blocks.map(block => ({ kind: 'block' as const, block })),
  ];
  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    if (item.kind === 'figure') {
      const next = items[i + 1];
      const group = [item.figure];
      const narrow = (fig: ReportFigure) => fig.block.width === 'half' || fig.block.width === 'one-third';
      if (next?.kind === 'figure' && narrow(item.figure) && narrow(next.figure)) {
        group.push(next.figure);
        i++;
      }
      pages.push(figures(ctx, section, group));
    } else {
      const table = item.kind === 'table' ? item.table : {
        number: 0, block: item.block, caption: item.block.takeaway || item.block.title || section.title,
      };
      pages.push(...blockPages(ctx, table, section));
    }
  }
  return { title: section.title, number: section.number, pages: finish(pages, ctx.t) };
}

function chapterPage(title: string, number: string, description = '') {
  const page = newPage('Chapter', title, description);
  text(page, number, box(48, 117, 1184, 75), 44, { color: onDark, bold: true }, 28);
  rule(page, box(48, 218, 1184, 2), '485163');
  text(page, title, box(48, 248, 1184, 171), 48, light, 30);
  text(page, description, box(48, 442, 1184, 165), 26, { color: onDark }, 19);
  return page;
}

function agenda(ctx: Context, chapters: Chapter[], before: number): Page[] {
  const count = Math.ceil(chapters.length / 6);
  const each = Math.ceil(chapters.length / count);
  let target = before + count + 1;
  return Array.from({ length: count }, (_, i) => {
    const page = heading(ctx.t.tr('deck.agendaTitle'), ctx.doc.cover.kind);
    chapters.slice(i * each, (i + 1) * each).forEach((chapter, j) => {
      const y = 170 + j * 79;
      text(page, chapter.number, box(48, y, 100, 72), 25, accent);
      text(page, chapter.title, box(166, y, 910, 72), 24, bold, 18, true);
      text(page, String(target), box(1100, y, 132, 72), 22, { ...muted, align: 'right' });
      rule(page, box(48, y + 74, 1184, 1), LINE_WEAK);
      target += chapter.pages.length;
    });
    return page;
  });
}

// Keep the document's full ordered blocks. The HTML deck's table slices and
// overflow appendix are preview-specific and must not replace editable rows.
export function planPptx(doc: ReportDoc, language: string, timezone: string) {
  const t = createReportTranslator(language);
  const ctx: Context = { doc, t, zone: doc.meta.timezone || timezone };
  const { tr } = t;
  const intro = finish([cover(ctx), summary(ctx)], t);
  const chapters = doc.sections.map(sec => bySection(ctx, sec)).filter(chapter => chapter.pages.length);
  if (shouldUseSectionDividers(chapters.map(c => c.pages.length))) {
    for (const chapter of chapters) chapter.pages.unshift(...finish([chapterPage(chapter.title, chapter.number)], t));
  }
  const actions = doc.summary.recommendations;
  if (actions.length) {
    const title = tr('deck.actionsTitle');
    chapters.push({ title, number: String(doc.sections.length + 1), pages: finish(tables(ctx, title, doc.cover.kind, actionSheet(actions, t)), t) });
  }
  for (const app of doc.appendices) {
    if (!app.items.length) continue;
    const section = tr('doc.appendix.prefix', { letter: app.letter });
    const pages = tables(ctx, app.title, section, appendixSheet(app, t), '', [], true);
    chapters.push({ title: app.title, number: app.letter, pages: finish(pages, t) });
  }
  const content = chapters.flatMap(c => c.pages);
  const contents = chapters.length >= 2 && intro.length + content.length + 1 >= 8 ? agenda(ctx, chapters, intro.length) : [];
  const next = actions[0];
  const closing = chapterPage(doc.summary.conclusion || doc.cover.title, doc.cover.kind,
    next ? [tr('deck.closingNextSteps'), plain(next.text), next.owner, next.due].filter(Boolean).join('  ·  ')
      : [tr('doc.summary.impact'), doc.summary.impact].join('  ·  '));
  const pages = [...intro, ...contents, ...content, ...finish([closing], t)];
  const ref = [doc.cover.reportNo, doc.cover.version, ctx.zone].join('  ·  ');
  const notice = doc.meta.footerNotice || (doc.meta.aiUnconfirmed ? tr('doc.cover.aiUnconfirmed') : '');
  pages.forEach((page, i) => {
    page.notes = [...new Set([...page.notes, ref, notice].filter(Boolean).map(plain))];
    if (page.master === 'Cover') return;
    const color = page.master === 'Chapter' ? onDark : INK_70;
    text(page, ref, box(48, 674, 505, 36), 15, { color }, 13, true);
    text(page, notice, box(561, 674, 525, 36), 15, { color }, 13, true);
    text(page, (i + 1) + ' / ' + pages.length, box(1096, 674, 136, 36), 16, { color, bold: true, align: 'right' });
  });
  checkPages(pages);
  return { pages, t, zone: ctx.zone };
}
