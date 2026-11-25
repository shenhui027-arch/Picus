import type { ReportDoc } from './reportDoc';

/**
 * The A4 document rendering of a ReportDoc (docs/设计/报告体系重设计.md §6 A4): named cover page,
 * summary, numbered sections with figure and table captions and sources, appendices; running
 * header, footer and "第 X / Y 页" through CSS page margin boxes (print.css), a fixed-position
 * fallback without page numbers on older engines. Used by print, PDF and offline HTML.
 */
export function ReportDocumentView({ doc }: { doc: ReportDoc }) {
  void doc;
  return null; // TODO(agy)
}
