import type { ReportAppendix, ReportCover, ReportDoc, ReportFigure, ReportKpi, ReportPoint, ReportTable } from './reportDoc';

/**
 * The 16:9 deck (docs/设计/报告体系重设计.md §6.3): pages cut from the ReportDoc, section by
 * section, one argument per page. Fixed layouts: cover, summary, agenda, figure, table, appendix.
 * Page titles are assertions (section title or figure takeaway); never two block names joined.
 * At most two content blocks on a page; tables ≤ 8 rows (the rest goes to the appendix, not to
 * further pages); an agenda page after the summary when the deck has ≥ 8 pages.
 * Page: 1280 × 720 logical pixels.
 */

export const DECK_WIDTH = 1280;
export const DECK_HEIGHT = 720;
export const DECK_TABLE_ROWS = 8;

export type DeckPage =
  | { kind: 'cover'; cover: ReportCover }
  | { kind: 'summary'; conclusion: string; points: ReportPoint[]; impact: string; recommendations: string[]; kpis: ReportKpi[] }
  | { kind: 'agenda'; items: { number: string; title: string; page: number }[] }
  | {
      kind: 'figure';
      title: string; // assertion
      section: string; // "1 影响", small, top right
      figures: ReportFigure[]; // one, or two side by side (6 + 6 columns)
      notes: string[]; // ≤ 3 reading notes beside a single figure (8 + 4 columns)
    }
  | { kind: 'table'; title: string; section: string; table: ReportTable; shownRows: number; totalRows: number; appendixRef?: string }
  | { kind: 'appendix'; appendix: ReportAppendix; items: ReportAppendix['items'] }; // split across pages when long

export interface Deck {
  pages: DeckPage[];
  /** Footer: report number, "AI 生成，待人工确认" when unconfirmed; page numbers are positional. */
  footer: { reportNo: string; unconfirmed: boolean };
}

/** Cuts the document into pages. Pure. */
export function buildDeck(doc: ReportDoc, language: string): Deck {
  void doc;
  void language;
  throw new Error('TODO(agy)');
}
