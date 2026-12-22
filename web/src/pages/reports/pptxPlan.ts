import { checkPages, box, rule, text, type Page } from './pptxLayout';
import { actionSheet, plain } from './pptxContent';
import { accent, anchor, bold, counter, cover, heading, muted, pageFurniture, prose, type Context } from './deckFrames';
import { appendices, blockPages, board, tables } from './deckEvidence';
import { figures, summary } from './deckFigures';
import { brand, selectTemplate, slots, type TemplateChoice } from './deckTemplates';
import { buildDeck, type Deck, type DeckPage } from './reportDeck';
import { createReportTranslator, type ReportDoc, type ReportTable } from './reportDoc';

export type PresentationPlan = ReturnType<typeof layoutDeck>;

function agenda(ctx: Context, items: Extract<DeckPage, { kind: 'agenda' }>['items']) {
  const count = Math.ceil(items.length / 8);
  const each = Math.ceil(items.length / count);
  return Array.from({ length: count }, (_, i) => {
    const p = heading(ctx.t.tr('deck.agendaTitle'), ctx.doc.cover.kind, 'agenda');
    counter(p, i + 1, count);
    const entries = items.slice(i * each, (i + 1) * each);
    const { agenda: pattern } = ctx.template;
    const columns = slots.agenda[pattern];
    const perCol = Math.ceil(entries.length / columns.length);
    if (pattern === 'rail') {
      const { object, reportNo, period, status } = ctx.doc.cover;
      const { tr } = ctx.t;
      const rail = slots.agenda.index;
      rule(p, rail, brand.surface);
      const facts = [
        [tr('doc.cover.reportNo'), reportNo],
        object && object !== '—' && [tr('doc.cover.object'), object],
        period && [tr('doc.cover.period'), period.start + '\n' + period.end],
        [tr('doc.cover.status'), status],
      ].filter((fact): fact is string[] => !!fact && Boolean(fact[1]));
      const step = (rail.h - 32) / facts.length;
      facts.forEach(([label, value], j) => {
        const y = rail.y + 16 + j * step;
        text(p, label, box(rail.x + 20, y, rail.w - 40, 34), 16, accent);
        text(p, value, box(rail.x + 20, y + 34, rail.w - 40, step - 40), 19, bold, 14, true);
      });
    }
    entries.forEach(({ number, title, page }, j) => {
      const slot = columns[Math.floor(j / perCol)];
      const h = slot.h / perCol, y = slot.y + j % perCol * h;
      const leaf = String(page).padStart(2, '0');
      const right = slot.x + slot.w;
      if (pattern === 'columns') {
        rule(p, box(slot.x, y + 2, slot.w, 2), brand.line);
        const cap = Math.min(53, Math.round(h * .32));
        text(p, number, box(slot.x, y + 8, slot.w - 94, cap), 26, accent, 16);
        text(p, plain(title), box(slot.x, y + cap + 10, slot.w, h - cap - 18), 26, bold, 16, true);
        text(p, leaf, box(right - 92, y + 8, 92, cap), 18, { ...muted, align: 'right' });
      } else {
        const ordinal = pattern === 'rail' ? 76 : 106;
        text(p, number, box(slot.x, y, ordinal, h - 2), 27, accent, 15);
        text(p, plain(title), box(slot.x + ordinal + 12, y, slot.w - ordinal - 117, h - 2), 25, bold, 17, true);
        text(p, leaf, box(right - 88, y, 88, h - 2), 22, { ...muted, align: 'right' });
        rule(p, box(slot.x, y + h - 1, slot.w, 1), brand.line);
      }
    });
    return p;
  });
}

function content(ctx: Context, deck: Deck, item: DeckPage, seen: Set<ReportTable>) {
  switch (item.kind) {
    case 'cover': return [cover(ctx)];
    case 'summary': return [summary(ctx, item)];
    case 'figure': return figures(ctx, item);
    case 'table': return blockPages(ctx, item);
    case 'board': return board(ctx, item);
    case 'actions': return tables(ctx, item.title, ctx.doc.cover.kind, actionSheet(item.items, ctx.t), '', [], 'actions');
    case 'log': {
      const { block, section, title } = item;
      return blockPages(ctx, { kind: 'table', rhythm: 'dense', layout: 'full', section, title,
        table: { block, number: 0, caption: title, source: item.source }, shownRows: 1, totalRows: 1 });
    }
    case 'section': return [anchor(ctx, item.title, item.number, item.description)];
    case 'appendix': return appendices(ctx, deck, item, seen);
    case 'closing': {
      const lead = item.nextStepKind === 'recommendation' ? ctx.t.tr('deck.closingNextSteps') : ctx.t.tr('doc.summary.impact');
      const subtitle = item.nextStep && item.nextStep !== '—' ? lead + '   /   ' + item.nextStep : item.meta;
      return [anchor(ctx, item.title, ctx.doc.cover.kind, subtitle, true)];
    }
    case 'agenda': return agenda(ctx, item.items);
  }
}

// One immutable storyboard enters this compositor. The HTML renderer, print
// preview, PDF pagination and PowerPoint writer all receive these same slots.
// Final page references are calculated after the last chart and row is fit.
export function layoutDeck(deck: Deck, choice: TemplateChoice = 'auto') {
  const { doc, language } = deck;
  const template = selectTemplate(doc.meta.purpose, choice);
  const t = createReportTranslator(language);
  const ctx: Context = { doc, t, zone: doc.meta.timezone || deck.timezone || 'UTC', template };
  const groups = new Map<DeckPage, Page[]>();
  const seen = new Set<ReportTable>();
  const extras = new Set<string>();
  let closing: Page | undefined;
  const translations = new Map<number, number>();
  const appendixStarts = new Map<string, number>();
  let ordinal = 1;
  for (const [i, item] of deck.pages.entries()) {
    const placed = content(ctx, deck, item, seen).flatMap(p => [
      p, ...(p.directories ?? []).flatMap(d => tables(ctx, d.title, p.title || d.title, d.sheet, d.source)),
    ]);
    // Repeat the full text of an abbreviated region once in the reference
    // section, before the closing page. No single-sentence pages between plots.
    for (const p of placed) for (const s of p.overflow.splice(0)) extras.add(s);
    if (item.kind === 'closing') {
      closing = placed[0];
      continue;
    }
    if (!placed.length) {
      translations.set(i + 1, Math.max(1, ordinal - 1));
      continue;
    }
    translations.set(i + 1, ordinal);
    for (const [offset, slide] of placed.entries()) {
      for (const key of slide.appendices ?? []) {
        if (!appendixStarts.has(key)) appendixStarts.set(key, ordinal + offset);
      }
    }
    ordinal += placed.length;
    groups.set(item, placed);
  }
  const pages: Page[] = [];
  for (const [item, placed] of groups) {
    if (item.kind === 'agenda') {
      pages.push(...agenda(ctx, item.items.map(entry => ({
        ...entry, page: appendixStarts.get(entry.number) ?? translations.get(entry.page) ?? 1,
      }))));
    } else pages.push(...placed);
  }
  if (extras.size) {
    const notes = prose(t.tr('blocks.detail'), t.tr('deck.appendixShort'), [...extras]);
    notes.forEach(p => { p.kind = 'appendix'; p.master = 'Evidence'; p.layout = 'notes'; });
    pages.push(...notes);
  }
  if (closing) pages.push(closing);
  const leafGroups = new Map<string, Page[]>();
  for (const p of pages) {
    if (p.appendices?.length !== 1 || p.layout === 'notes') continue;
    const key = p.appendices[0];
    if (!leafGroups.has(key)) leafGroups.set(key, []);
    leafGroups.get(key)!.push(p);
  }
  for (const group of leafGroups.values()) {
    group.forEach((p, i) => {
      if (group.length < 2) return;
      p.items = p.items.filter(item => !(item.kind === 'text' && item.role === 'counter'));
      counter(p, i + 1, group.length);
    });
  }
  pageFurniture(ctx, pages);
  for (const [i, page] of pages.entries()) {
    page.items.forEach((item, j) => {
      if (item.kind === 'figure') item.renderKey = 'deck:' + i + ':' + j;
    });
  }
  checkPages(pages);
  return { pages, t, template, zone: ctx.zone };
}

export function planPptx(doc: ReportDoc, language: string, timezone: string, choice?: TemplateChoice) {
  return layoutDeck(buildDeck(doc, language, timezone), choice);
}

export function chartPlacements(plan: PresentationPlan) {
  return plan.pages.flatMap(p => p.items.flatMap(item =>
    item.kind === 'figure' && !item.figure.svg && item.figure.block.type === 'chart' ? [{
      key: item.renderKey!, block: item.figure.block, width: item.pos.w, height: item.pos.h,
      compact: item.pos.w < 640, chart: item.chart, deckTheme: plan.template.interior.scheme, colors: plan.template.interior.series,
    }] : []));
}
