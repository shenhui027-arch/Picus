import { labelVisualLength } from '../../ui/chart/buildOption';
import { consolidateBoards, mergeShortSections, type DeckBoardCell } from './deckBoard';
import { actionsCoveredBySummary, deriveFigureNotes, deriveTableSummaryNotes } from './deckNotes';
import { DECK_TABLE_ROWS, heroKpis, logChunks, previewRows } from './deckRows';
import { blockQuality } from './exportPlan';
import { resolveExportTimezone } from './format';
import { DECK_LAYOUT } from './layoutTokens';
import {
  createReportTranslator, type ReportAppendix, type ReportCover, type ReportDoc, type ReportFigure,
  type ReportKpi, type ReportPoint, type ReportSection, type ReportSectionItem, type ReportSummary, type ReportTable,
} from './reportDoc';
import type { ActionListBlockData, ChartBlockData, ResolvedBlock } from './types';

export const DECK_WIDTH = DECK_LAYOUT.width;
export const DECK_HEIGHT = DECK_LAYOUT.height;

type DeckFigureLayout = 'full' | 'split' | 'bottom-strip' | 'pair';
type DeckTableLayout = 'summary' | 'full';

export type DeckPage =
  | { kind: 'cover'; rhythm: 'anchor'; cover: ReportCover }
  | {
      kind: 'summary';
      rhythm: 'dense';
      conclusion: string;
      points: ReportPoint[];
      impact: string;
      recommendations: string[];
      kpis: ReportKpi[];
      leadFigure?: ReportFigure;
    }
  | { kind: 'agenda'; rhythm: 'anchor'; items: { number: string; title: string; page: number }[] }
  | {
      kind: 'section';
      rhythm: 'anchor';
      number: string;
      title: string;
      description?: string;
    }
  | {
      kind: 'figure';
      rhythm: 'dense';
      layout: DeckFigureLayout;
      title: string;
      section: string;
      figures: ReportFigure[];
      notes: string[];
    }
  | {
      kind: 'table';
      rhythm: 'dense';
      layout: DeckTableLayout;
      title: string;
      section: string;
      table: ReportTable;
      /** Use the same column measurements as the detailed appendix. */
      completeTable?: ReportTable;
      shownRows: number;
      totalRows: number;
      /** A few short key-value facts can use the metric layout. */
      kpis?: ReportKpi[];
      appendixRef?: string;
      completeDetails?: boolean;
      truncated?: boolean;
      summaryNotes?: string[];
    }
  | {
      /** Several small blocks of one section packed onto one slide (see deckBoard.ts). */
      kind: 'board';
      rhythm: 'dense';
      title: string;
      section: string;
      cells: DeckBoardCell[];
    }
  | {
      kind: 'log';
      rhythm: 'dense';
      title: string;
      section: string;
      block: ResolvedBlock;
      source?: string;
      part?: { index: number; total: number };
    }
  | {
      kind: 'actions';
      rhythm: 'dense';
      title: string;
      items: ReportSummary['recommendations'];
    }
  | {
      kind: 'appendix';
      rhythm: 'dense';
      appendix: ReportAppendix;
      items: ReportAppendix['items'];
      more?: { appendix: ReportAppendix; items: ReportAppendix['items'] }[];
    }
  | {
      kind: 'closing';
      rhythm: 'anchor';
      title: string;
      nextStep?: string;
      nextStepKind?: 'recommendation' | 'impact';
      meta: string;
      notice?: string;
    };

export interface Deck {
  doc: ReportDoc;
  details: Map<ReportAppendix['items'][number], ReportTable>;
  language: string;
  pages: DeckPage[];
  /** Footer: report number, unconfirmed notice when draft/unconfirmed; page numbers are positional. */
  footer: { reportNo: string; unconfirmed: boolean; notice?: string };
  timezone?: string;
}

type Translator = ReturnType<typeof createReportTranslator>;
type Chapter = { number: string; title: string; description?: string; pages: DeckPage[] };
type AgendaEntry = Extract<DeckPage, { kind: 'agenda' }>['items'][number];

export function shouldUseSectionDividers(counts: number[]): boolean {
  return counts.length > 1 && counts.reduce((sum, n) => sum + n, 0) >= 3 * counts.length;
}

// Some earlier fixed versions only have separate lists. New versions preserve
// the snapshot order, including an illustration followed by its source table.
function readingOrder(section: ReportSection): ReportSectionItem[] {
  return section.items ?? [
    ...section.figures.map(figure => ({ kind: 'figure' as const, figure })),
    ...section.tables.map(table => ({ kind: 'table' as const, table })),
    ...section.blocks.map(block => ({ kind: 'block' as const, block })),
  ];
}

function leadFigure(doc: ReportDoc): ReportFigure | undefined {
  let spark: ReportFigure | undefined;
  for (const section of doc.sections) for (const fig of section.figures) {
    const { block } = fig;
    if (!block.data || (block.type !== 'chart' && block.type !== 'sparkline')) continue;
    const quality = blockQuality(block);
    if (quality.state === 'missing' || quality.truncated || quality.partial) continue;
    const data = block.data as ChartBlockData;
    if (block.type === 'sparkline') spark ??= fig;
    if (block.type === 'chart' && (!data.kind || data.kind === 'line' || data.kind === 'area') && data.series?.length) return fig;
  }
  return spark;
}

function actionPlan(doc: ReportDoc, t: Translator) {
  const recs = doc.summary.recommendations;
  const skip = new Set<ResolvedBlock>();
  const retained = new Set<ReportSummary['recommendations'][number]>();
  for (const section of doc.sections) for (const item of readingOrder(section)) {
    if (item.kind !== 'block' || item.block.type !== 'action_list') continue;
    const { block } = item;
    const caption = block.title?.trim();
    if ((!caption || caption === t.tr('blocks.defaultTitle.action_list')) && actionsCoveredBySummary(block, recs)) skip.add(block);
    else if (block.state !== 'missing') {
      // A referenced list keeps its provenance. Do not also restate a row
      // from it as a separate recommendation without any additional facts.
      for (const action of (block.data as ActionListBlockData | undefined)?.items ?? []) {
        const rec = recs.find(r => r.text === action.title?.trim() && r.risk === action.kind && !r.owner && !r.due);
        if (rec) retained.add(rec);
      }
    }
  }
  const visible = recs.filter(r => !retained.has(r));
  const labels = visible.map(rec => {
    const risk = t.tr('doc.summary.risk.' + rec.risk);
    const action = t.isEn ? rec.text + ' (' + risk + ')' : rec.text + '（' + risk + '）';
    return [action, rec.owner, rec.due].filter(Boolean).join(' · ');
  });
  // The summary's speaker notes are not a visible surface. Put every
  // uncovered action, including its risk, on the closing slide or in a table.
  const full = visible.length > 2 || labels.some(s => labelVisualLength(s) > 100);
  return { skip, labels, full: full ? visible : [], closing: full ? '' : labels.join('\n') };
}

function summary(doc: ReportDoc, t: Translator, recommendations: string[]): DeckPage {
  const s = doc.summary;
  const missingTiming = t.tr('pages.postmortem.noReliableTime');
  const repeated = s.conclusion.trim() === doc.cover.title.trim() && (s.points.length > 0 || s.kpis.length > 0);
  return {
    kind: 'summary', rhythm: 'dense', conclusion: repeated ? '' : s.conclusion,
    points: s.points, impact: s.impact, recommendations,
    kpis: s.kpis.filter(kpi => kpi.value !== '—' || kpi.compare === missingTiming).slice(0, 4),
    leadFigure: leadFigure(doc),
  };
}

function contentOf(section: ReportSection, t: Translator, zone: string, skip: Set<ResolvedBlock>,
  linkDetails: (table: ReportTable, received: number, complete: boolean) => string): Chapter {
  // The source finding belongs to its figure. Navigation names the subject
  // of the whole section, including other figures with different takeaways.
  const navigation = section.navigationTitle || section.title;
  const label = section.number + '   /   ' + navigation;
  const items = readingOrder(section);
  const pages: DeckPage[] = [];
  const narrow = (fig: ReportFigure) => fig.block.width === 'half' || fig.block.width === 'one-third';
  let lead = section.lead;
  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    if (item.kind === 'figure') {
      const { figure } = item, next = items[i + 1];
      if (narrow(figure) && next?.kind === 'figure' && narrow(next.figure)) {
        pages.push({ kind: 'figure', rhythm: 'dense', layout: 'pair', title: navigation || figure.caption,
          section: label, figures: [figure, next.figure], notes: [] });
        i++;
      } else {
        const title = figure.caption || section.title;
        const notes = deriveFigureNotes(figure, lead, title, t);
        lead = [];
        pages.push({ kind: 'figure', rhythm: 'dense', layout: !notes.length ? 'full' : notes.length <= 2 ? 'bottom-strip' : 'split',
          title, section: label, figures: [figure], notes });
      }
      continue;
    }

    const table = item.kind === 'table' ? item.table : {
      number: 0, block: item.block, caption: item.block.takeaway || item.block.title || section.title, source: item.source,
    };
    const { block, caption } = table;
    if (skip.has(block)) continue;
    if (block.type === 'log_excerpt' && block.state !== 'missing') {
      const chunks = logChunks(block);
      chunks.forEach((chunk, index) => {
        pages.push({ kind: 'log', rhythm: 'dense', section: label, block: chunk, source: table.source,
          title: index ? caption + t.tr('deck.continuedSuffix') : caption,
          part: chunks.length > 1 ? { index: index + 1, total: chunks.length } : undefined });
      });
      continue;
    }

    const title = caption || section.title;
    const { received, incomplete, ...preview } = previewRows(table, t, zone);
    const hasDetails = received > preview.shownRows;
    const kpis = !incomplete && !hasDetails ? heroKpis(table, t, zone) : undefined;
    // Compute findings on the received table, never on the first few rows.
    const notes = incomplete || kpis || !preview.shownRows || ['timeline', 'text', 'scorecard', 'callout'].includes(block.type)
      ? [] : deriveTableSummaryNotes(table, title, section.lead, preview.totalRows, t);
    pages.push({ kind: 'table', rhythm: 'dense', title, section: label, ...preview,
      layout: notes.length ? 'summary' : 'full', kpis, summaryNotes: notes.length ? notes : undefined,
      completeTable: hasDetails ? table : undefined,
      appendixRef: hasDetails ? linkDetails(table, received, preview.completeDetails) : undefined });
  }
  return { number: section.number, title: navigation, description: section.lead[0],
    pages: consolidateBoards(pages, navigation || label, label) };
}

// Each overflow table has one stable reference to its original structured
// data. Ordinary appendices can share a group; the compositor measures them.
function appendixGroups(doc: ReportDoc, details: Deck['details'], letter: ReportAppendix['letter'], title: string) {
  const list = doc.appendices.filter(a => a.items.length).map(a => ({ ...a }));
  if (details.size) {
    const items = [...details.keys()];
    const existing = list.find(a => a.letter === letter);
    if (existing) existing.items = [...existing.items, ...items];
    else list.push({ letter, title, items });
  }
  const groups: Extract<DeckPage, { kind: 'appendix' }>[] = [];
  const starts: AgendaEntry[] = [];
  let previousOrdinary = false;
  for (const appendix of list.sort((a, b) => a.letter.localeCompare(b.letter))) {
    const ordinary = !details.size || appendix.letter !== letter;
    const entry = { appendix, items: appendix.items };
    if (ordinary && previousOrdinary) {
      const prev = groups.at(-1)!;
      (prev.more ??= []).push(entry);
    } else groups.push({ kind: 'appendix', rhythm: 'dense', ...entry });
    starts.push({ number: appendix.letter, title: appendix.title, page: groups.length - 1 });
    previousOrdinary = ordinary;
  }
  return { groups, starts };
}

/** Plan the narrative in snapshot order. The compositor owns physical pagination. */
export function buildDeck(doc: ReportDoc, language: string, timezone?: string): Deck {
  const zone = resolveExportTimezone(doc.meta.timezone, timezone);
  const t = createReportTranslator(language);
  const actions = actionPlan(doc, t);
  const details: Deck['details'] = new Map();
  const letter = doc.appendices.some(a => a.letter === 'B') ? 'D' : 'B';
  let incompleteDetails = false;
  let detailPages = 0;
  const linkDetails = (table: ReportTable, received: number, complete: boolean) => {
    incompleteDetails ||= !complete;
    detailPages += Math.ceil(received / DECK_TABLE_ROWS);
    const id = table.number ? 'T' + table.number : 'R' + (details.size + 1);
    details.set({ id, title: table.caption, body: '' }, table);
    return t.tr('doc.appendix.prefix', { letter });
  };
  const chapters = doc.sections.map(s => contentOf(s, t, zone, actions.skip, linkDetails)).filter(s => s.pages.length);
  const dividers = shouldUseSectionDividers(chapters.map(s => s.pages.length));
  if (!dividers) mergeShortSections(chapters);

  const pages: DeckPage[] = [
    { kind: 'cover', rhythm: 'anchor', cover: doc.cover },
    summary(doc, t, actions.full.length ? [] : actions.labels),
  ];
  // Storyboard ordinals include the agenda slot. The compositor translates
  // these starts once after fitting charts, tables and appendix groups.
  const agenda: AgendaEntry[] = [];
  for (const { number, title, description, pages: body } of chapters) {
    agenda.push({ number, title, page: pages.length + (body.length ? 2 : 1) });
    // A section page earns its space only when it introduces a substantial
    // chapter and adds information beyond the first evidence headline.
    const repeats = (value: string) => body.some(p => 'title' in p && p.title.trim() === value.trim());
    const hasLead = description && description.trim() !== title.trim() && !repeats(description);
    if (dividers && ((body.length >= 5 && !repeats(title)) || (body.length >= 3 && hasLead))) {
      pages.push({ kind: 'section', rhythm: 'anchor', number, title, description });
    }
    pages.push(...body);
  }
  if (actions.full.length) {
    const title = t.tr('deck.actionsTitle');
    agenda.push({ number: String(doc.sections.length + 1), title, page: pages.length + 2 });
    pages.push({ kind: 'actions', rhythm: 'dense', title, items: actions.full });
  }
  const title = t.tr(incompleteDetails ? 'blocks.detail' : 'deck.appendixFullTables');
  const { groups, starts } = appendixGroups(doc, details, letter, title);
  const firstAppendix = pages.length + 2;
  pages.push(...groups);
  const nextStep = actions.closing || doc.summary.impact;
  const footer = { reportNo: doc.cover.reportNo, unconfirmed: doc.meta.aiUnconfirmed, notice: doc.meta.footerNotice };
  pages.push({
    kind: 'closing', rhythm: 'anchor', title: doc.summary.conclusion || doc.cover.title,
    nextStep, nextStepKind: actions.closing ? 'recommendation' : 'impact',
    meta: [doc.cover.reportNo, doc.cover.version, doc.cover.timestamp.value].join(' · '), notice: footer.notice,
  });

  // A long appendix still needs navigation, even though the storyboard
  // stores just one binding per original table.
  const extraPages = doc.appendices.reduce((count, a) => count + Math.max(0, Math.ceil(a.items.length / DECK_TABLE_ROWS) - 1),
    Math.max(0, detailPages - 1));
  if (pages.length + extraPages >= 8) {
    if (agenda.length + starts.length > 8 && starts.length) {
      agenda.push({ number: t.tr('deck.appendixShort'), title: starts.map(a => a.title).join(' · '), page: firstAppendix });
    } else {
      for (const item of starts) agenda.push({ ...item, page: firstAppendix + item.page });
    }
    pages.splice(2, 0, { kind: 'agenda', rhythm: 'anchor', items: agenda });
  }
  return { doc, details, language, pages, footer, timezone: zone };
}
