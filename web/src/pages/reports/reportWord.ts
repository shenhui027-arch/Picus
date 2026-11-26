// Word (.docx) export built from the same ReportDoc model as the A4 and 16:9 views
// (报告体系重设计 §6.1, PR-G). The `docx` package is loaded lazily so it lives in its own chunk.
import type { ReportDoc } from './reportDoc';

export interface WordExportOptions {
  /** UI language of the report, used for built-in labels such as 目录 / 图 / 表. */
  language: string;
  timezone?: string;
  /**
   * Renders one figure to a PNG for embedding (about 300 dpi at the printed width).
   * Returns null when the figure cannot be rasterised; the exporter then writes the
   * figure title and takeaway only.
   */
  renderFigure: (figureId: string, widthPx: number) => Promise<Blob | null>;
}

/**
 * Builds the .docx: cover, executive summary, styled heading levels (Heading 1–3),
 * tables, PNG figures with captions, a TOC field (updated by Word on open),
 * header / footer with page numbers and classification.
 */
export async function buildReportDocx(doc: ReportDoc, options: WordExportOptions): Promise<Blob> {
  const docx = await import('docx');
  // TODO(agy): implement per brief; keep this signature.
  void docx;
  void doc;
  void options;
  throw new Error('not implemented');
}
