import { REPORT_PALETTE } from './layoutTokens';
import { formatPercent } from '../../lib/format';
// Word (.docx) export built from the same ReportDoc model as the A4 and 16:9 views
// (报告体系重设计 §6.1, PR-G). The `docx` package is loaded lazily so it lives in its own chunk.
import {
  formatPercentLiteral,
  formatAbsDateTime,
  formatMetricValue,
  formatRelativePercent,
  formatSignedDelta,
  formatUnitLabel,
  parseSafeInlineMarkdown,
} from './format';
import {
  buildVersionExportDoc,
  createReportTranslator,
  formatExportFileName,
  prepareDocTimelineEvents,
  reportConfirmation,
  type ReportAppendix,
  type ReportDoc,
  type ReportFigure,
  type ReportSection,
  type ReportTable,
} from './reportDoc';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  KvBlockData,
  LogExcerptBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  TopologyNodeCard,
  ValueRankingItem,
  VersionExport,
  WaterfallBlockData,
} from './types';

import {
  buildPhaseTimeline,
  formatPhaseDuration,
  hasPhaseTimeline,
  isPostmortemPhase,
  resolveEventSourceKey,
  resolvePhaseEventLabel,
} from './blocks/phaseModel';
import {
  isActionItemOverdue,
  isPostmortemActionItemsTable,
  isPostmortemDisposalTable,
} from './blocks/postmortemTables';
type DocxModule = typeof import('docx');
type DocxParagraph = InstanceType<DocxModule['Paragraph']>;
type DocxTable = InstanceType<DocxModule['Table']>;
type DocxTableOfContents = InstanceType<DocxModule['TableOfContents']>;
type DocxTextRun = InstanceType<DocxModule['TextRun']>;
type DocxFileChild = DocxParagraph | DocxTable | DocxTableOfContents;

export interface WordExportOptions {
  /** UI language of the report, used for built-in labels such as 目录 / 图 / 表. */
  language: string;
  timezone?: string;
  /**
   * Renders one figure to a PNG for embedding (about 300 dpi at the printed width).
   * Returns null when the figure cannot be rasterised; the exporter then writes the
   * figure title and takeaway only.
   */
  renderFigure: (figureId: string, widthPx: number) => Promise<Blob | RenderedFigure | null>;
}

/** One series row under a time-series figure, as the A4 view shows it: values already formatted. */
export interface FigureLegendRow {
  name: string;
  last: string;
  peak: string;
  avg: string;
}

/** A rasterised figure with the series table that the A4 view prints under it. */
export interface RenderedFigure {
  png: Blob;
  legend?: FigureLegendRow[];
}

const BODY_FONT = { ascii: 'Calibri', hAnsi: 'Calibri', eastAsia: '等线', cs: 'Calibri' } as const;
const HEADING_FONT = { ascii: 'Calibri', hAnsi: 'Calibri', eastAsia: 'Microsoft YaHei', cs: 'Calibri' } as const;
const MONO_FONT = { ascii: 'Consolas', hAnsi: 'Consolas', eastAsia: 'Microsoft YaHei', cs: 'Consolas' } as const;

const INK_100 = REPORT_PALETTE.text.slice(1).toUpperCase();
const INK_70 = REPORT_PALETTE.muted.slice(1).toUpperCase();
const INK_50 = REPORT_PALETTE.dim.slice(1).toUpperCase();
const LINE_STRONG = REPORT_PALETTE.lineStrong.slice(1).toUpperCase();
const LINE_WEAK = REPORT_PALETTE.line.slice(1).toUpperCase();
const SURFACE_SUB = REPORT_PALETTE.panel2.slice(1).toUpperCase();
const BRAND = REPORT_PALETTE.accent.slice(1).toUpperCase();
const OK = REPORT_PALETTE.ok.slice(1).toUpperCase();
const WARN = REPORT_PALETTE.warn.slice(1).toUpperCase();
const WARN_BG = REPORT_PALETTE.warnSoft.slice(1).toUpperCase();
const BAD = REPORT_PALETTE.danger.slice(1).toUpperCase();
const INFO = REPORT_PALETTE.info.slice(1).toUpperCase();

const FIGURE_PRINT_WIDTH_MM = 160;
const FIGURE_DISPLAY_WIDTH_PX = Math.round((FIGURE_PRINT_WIDTH_MM / 25.4) * 96);
const FIGURE_RASTER_WIDTH_PX = Math.round((FIGURE_PRINT_WIDTH_MM / 25.4) * 300);
const FIGURE_MAX_DISPLAY_HEIGHT_PX = 680;
const A4_CONTENT_WIDTH_MM = 174;

/** Reads pixel dimensions from a PNG IHDR chunk; returns null for invalid or truncated data. */
export function readPngDimensions(bytes: Uint8Array): { width: number; height: number } | null {
  if (bytes.length < 24) return null;
  const sig = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
  for (let i = 0; i < sig.length; i += 1) {
    if (bytes[i] !== sig[i]) return null;
  }
  if (bytes[12] !== 0x49 || bytes[13] !== 0x48 || bytes[14] !== 0x44 || bytes[15] !== 0x52) {
    return null;
  }
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const width = view.getUint32(16, false);
  const height = view.getUint32(20, false);
  if (width <= 0 || height <= 0) return null;
  return { width, height };
}

function normalizeColumnWidths(totalTwips: number, count: number, ratios?: number[]): number[] {
  if (count <= 0) return [];
  if (ratios && ratios.length === count) {
    const sum = ratios.reduce((acc, v) => acc + Math.max(1, v), 0);
    const widths = ratios.map(r => Math.max(360, Math.round((Math.max(1, r) / sum) * totalTwips)));
    const diff = totalTwips - widths.reduce((acc, v) => acc + v, 0);
    widths[widths.length - 1] = Math.max(360, widths[widths.length - 1] + diff);
    return widths;
  }
  const base = Math.floor(totalTwips / count);
  const widths = Array.from({ length: count }, () => base);
  widths[count - 1] += totalTwips - base * count;
  return widths;
}

interface StyledTableCellInput {
  text: string;
  color?: string;
  bold?: boolean;
  mono?: boolean;
}

interface StyledTableOptions {
  headers: string[];
  rows: StyledTableCellInput[][];
  rightAlignCols?: Set<number>;
  colRatios?: number[];
  contentWidthTwips: number;
}

function buildStyledTable(docx: DocxModule, opts: StyledTableOptions): DocxTable {
  const { headers, rows, rightAlignCols, colRatios, contentWidthTwips } = opts;
  const colWidths = normalizeColumnWidths(contentWidthTwips, headers.length, colRatios);

  const headerRow = new docx.TableRow({
    tableHeader: true,
    cantSplit: true,
    children: headers.map((label, idx) => {
      const alignRight = rightAlignCols?.has(idx) ?? false;
      return new docx.TableCell({
        width: { size: colWidths[idx], type: docx.WidthType.DXA },
        shading: { type: docx.ShadingType.CLEAR, fill: SURFACE_SUB },
        verticalAlign: docx.VerticalAlignTable.CENTER,
        margins: { top: 80, bottom: 80, left: 100, right: 100 },
        borders: {
          top: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_STRONG },
          bottom: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_STRONG },
        },
        children: [
          new docx.Paragraph({
            alignment: alignRight ? docx.AlignmentType.RIGHT : docx.AlignmentType.LEFT,
            spacing: { before: 0, after: 0, line: 240 },
            children: [
              new docx.TextRun({
                text: label,
                bold: true,
                size: 18,
                color: INK_70,
                font: HEADING_FONT,
              }),
            ],
          }),
        ],
      });
    }),
  });

  const bodyRows = rows.map(cells =>
    new docx.TableRow({
      cantSplit: true,
      children: headers.map((_, idx) => {
        const cell = cells[idx] ?? { text: '—', color: INK_50 };
        const alignRight = rightAlignCols?.has(idx) ?? false;
        return new docx.TableCell({
          width: { size: colWidths[idx], type: docx.WidthType.DXA },
          verticalAlign: docx.VerticalAlignTable.TOP,
          margins: { top: 70, bottom: 70, left: 100, right: 100 },
          children: [
            new docx.Paragraph({
              alignment: alignRight ? docx.AlignmentType.RIGHT : docx.AlignmentType.LEFT,
              spacing: { before: 0, after: 0, line: 240 },
              children: [
                new docx.TextRun({
                  text: cell.text,
                  bold: cell.bold,
                  size: cell.mono ? 16 : 18,
                  color: cell.color ?? INK_100,
                  font: cell.mono ? MONO_FONT : BODY_FONT,
                }),
              ],
            }),
          ],
        });
      }),
    }),
  );

  return new docx.Table({
    width: { size: contentWidthTwips, type: docx.WidthType.DXA },
    layout: docx.TableLayoutType.FIXED,
    columnWidths: colWidths,
    borders: {
      top: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_STRONG },
      bottom: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_STRONG },
      insideHorizontal: { style: docx.BorderStyle.SINGLE, size: 4, color: LINE_WEAK },
      left: { style: docx.BorderStyle.NONE },
      right: { style: docx.BorderStyle.NONE },
      insideVertical: { style: docx.BorderStyle.NONE },
    },
    rows: [headerRow, ...bodyRows],
  });
}

function buildFooterPageRuns(
  docx: DocxModule,
  template: string,
): DocxTextRun[] {
  const parts = template.split(/(\{\{page\}\}|\{\{pages\}\})/g);
  const runs: DocxTextRun[] = [];
  for (const part of parts) {
    if (!part) continue;
    if (part === '{{page}}') {
      runs.push(
        new docx.TextRun({
          children: [docx.PageNumber.CURRENT],
          size: 16,
          color: INK_70,
          font: BODY_FONT,
        }),
      );
    } else if (part === '{{pages}}') {
      runs.push(
        new docx.TextRun({
          children: [docx.PageNumber.TOTAL_PAGES],
          size: 16,
          color: INK_70,
          font: BODY_FONT,
        }),
      );
    } else {
      runs.push(
        new docx.TextRun({
          text: part,
          size: 16,
          color: INK_50,
          font: BODY_FONT,
        }),
      );
    }
  }
  return runs;
}

function inlineMarkdownRuns(docx: DocxModule, line: string): DocxTextRun[] {
  const tokens = parseSafeInlineMarkdown(line);
  if (tokens.length === 0) return [new docx.TextRun({ text: line })];
  return tokens.map(token => {
    if (token.kind === 'bold') {
      return new docx.TextRun({ text: token.text, bold: true });
    }
    if (token.kind === 'code') {
      return new docx.TextRun({ text: token.text, font: MONO_FONT, size: 19 });
    }
    if (token.kind === 'link') {
      return new docx.TextRun({ text: token.label, color: BRAND });
    }
    return new docx.TextRun({ text: token.text });
  });
}

function toneHex(tone?: string): string {
  switch (tone) {
    case 'ok':
    case 'pass':
    case 'healthy':
    case 'fixed':
    case 'recovered':
      return OK;
    case 'warn':
    case 'warning':
    case 'degraded':
    case 'affected':
    case 'medium':
      return WARN;
    case 'bad':
    case 'fail':
    case 'error':
    case 'fatal':
    case 'critical':
    case 'down':
    case 'unhealthy':
    case 'high':
      return BAD;
    case 'info':
    case 'better':
    case 'accepted':
    case 'low':
      return INFO;
    default:
      return INK_100;
  }
}

function buildCoverElements(
  docx: DocxModule,
  doc: ReportDoc,
  tr: ReturnType<typeof createReportTranslator>['tr'],
  contentWidthTwips: number,
): DocxFileChild[] {
  const out: DocxFileChild[] = [];

  out.push(
    new docx.Paragraph({
      tabStops: [{ type: docx.TabStopType.RIGHT, position: contentWidthTwips }],
      border: {
        left: { style: docx.BorderStyle.SINGLE, size: 18, color: BRAND, space: 6 },
      },
      spacing: { before: 0, after: 180 },
      children: [
        new docx.TextRun({
          text: 'PICUS',
          bold: true,
          size: 19,
          color: BRAND,
          font: MONO_FONT,
        }),
        new docx.TextRun({ children: [new docx.Tab()] }),
        new docx.TextRun({
          text: `${doc.cover.classification} · ${doc.cover.status}`,
          size: 17,
          color: INK_70,
          font: BODY_FONT,
        }),
      ],
    }),
  );

  if (doc.cover.kind !== doc.cover.title) out.push(
    new docx.Paragraph({
      spacing: { before: 40, after: 60 },
      children: [
        new docx.TextRun({
          text: doc.cover.kind,
          bold: true,
          size: 19,
          color: BRAND,
          font: HEADING_FONT,
        }),
      ],
    }),
  );

  out.push(
    new docx.Paragraph({
      spacing: { before: 0, after: 160, line: 340 },
      children: [
        new docx.TextRun({
          text: doc.cover.title,
          bold: true,
          size: 44,
          color: INK_100,
          font: HEADING_FONT,
        }),
      ],
    }),
  );

  const coverNotice = doc.meta.footerNotice || (doc.meta.aiUnconfirmed ? tr('doc.cover.aiUnconfirmed') : '');
  if (coverNotice) {
    out.push(
      new docx.Paragraph({
        shading: { type: docx.ShadingType.CLEAR, fill: WARN_BG },
        border: {
          left: { style: docx.BorderStyle.SINGLE, size: 18, color: WARN, space: 6 },
        },
        spacing: { before: 0, after: 160 },
        children: [
          new docx.TextRun({
            text: coverNotice,
            bold: true,
            size: 18,
            color: WARN,
            font: BODY_FONT,
          }),
        ],
      }),
    );
  }

  const metaEntries: { label: string; value: string; mono?: boolean }[] = [
    { label: tr('doc.cover.object'), value: doc.cover.object, mono: true },
  ];
  if (doc.cover.period) {
    metaEntries.push({
      label: tr('doc.cover.period'),
      value: `${doc.cover.period.start}–${doc.cover.period.end}`,
    });
  }
  metaEntries.push({
    label: tr('doc.cover.reportNo'),
    value: `${doc.cover.reportNo} · ${doc.cover.version}`,
  });
  metaEntries.push({
    label: tr(doc.cover.timestamp.kind === 'published' ? 'doc.cover.publishedAt' : 'doc.cover.generatedAt'),
    value: doc.cover.timestamp.value,
  });
  metaEntries.push({
    label: tr('doc.cover.generatedBy'),
    value: doc.cover.generatedBy,
  });
  const confirmation = reportConfirmation(doc.cover);
  if (doc.cover.review === 'draft') {
    metaEntries.push({
      label: tr('doc.cover.status'),
      value: doc.cover.reviewLabel || tr('doc.cover.review.draft'),
    });
  } else if (confirmation) {
    metaEntries.push({ label: tr('doc.cover.confirmedBy'), value: confirmation });
  }

  const metaWidths = normalizeColumnWidths(contentWidthTwips, 4, [14, 36, 14, 36]);
  const metaRows: InstanceType<DocxModule['TableRow']>[] = [];
  for (let i = 0; i < metaEntries.length; i += 2) {
    const left = metaEntries[i];
    const right = metaEntries[i + 1];
    metaRows.push(
      new docx.TableRow({
        cantSplit: true,
        children: [
          new docx.TableCell({
            width: { size: metaWidths[0], type: docx.WidthType.DXA },
            margins: { top: 55, bottom: 55, left: 40, right: 60 },
            children: [
              new docx.Paragraph({
                spacing: { before: 0, after: 0 },
                children: [new docx.TextRun({ text: left.label, size: 17, color: INK_50 })],
              }),
            ],
          }),
          new docx.TableCell({
            width: { size: metaWidths[1], type: docx.WidthType.DXA },
            margins: { top: 55, bottom: 55, left: 40, right: 120 },
            children: [
              new docx.Paragraph({
                spacing: { before: 0, after: 0 },
                children: [
                  new docx.TextRun({
                    text: left.value,
                    size: 18,
                    color: INK_100,
                    font: left.mono ? MONO_FONT : BODY_FONT,
                  }),
                ],
              }),
            ],
          }),
          new docx.TableCell({
            width: { size: metaWidths[2], type: docx.WidthType.DXA },
            margins: { top: 55, bottom: 55, left: 40, right: 60 },
            children: [
              new docx.Paragraph({
                spacing: { before: 0, after: 0 },
                children: [new docx.TextRun({ text: right?.label ?? '', size: 17, color: INK_50 })],
              }),
            ],
          }),
          new docx.TableCell({
            width: { size: metaWidths[3], type: docx.WidthType.DXA },
            margins: { top: 55, bottom: 55, left: 40, right: 40 },
            children: [
              new docx.Paragraph({
                spacing: { before: 0, after: 0 },
                children: [
                  new docx.TextRun({
                    text: right?.value ?? '',
                    size: 18,
                    color: INK_100,
                    font: right?.mono ? MONO_FONT : BODY_FONT,
                  }),
                ],
              }),
            ],
          }),
        ],
      }),
    );
  }

  out.push(
    new docx.Table({
      width: { size: contentWidthTwips, type: docx.WidthType.DXA },
      layout: docx.TableLayoutType.FIXED,
      columnWidths: metaWidths,
      borders: {
        top: { style: docx.BorderStyle.SINGLE, size: 4, color: LINE_WEAK },
        bottom: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_STRONG },
        insideHorizontal: { style: docx.BorderStyle.SINGLE, size: 4, color: LINE_WEAK },
        left: { style: docx.BorderStyle.NONE },
        right: { style: docx.BorderStyle.NONE },
        insideVertical: { style: docx.BorderStyle.NONE },
      },
      rows: metaRows,
    }),
  );

  return out;
}

function buildSummaryElements(
  docx: DocxModule,
  doc: ReportDoc,
  tr: ReturnType<typeof createReportTranslator>['tr'],
  contentWidthTwips: number,
): DocxFileChild[] {
  const out: DocxFileChild[] = [];

  out.push(
    new docx.Paragraph({
      heading: docx.HeadingLevel.HEADING_1,
      keepNext: true,
      children: [new docx.TextRun({ text: tr('doc.summary.title') })],
    }),
  );

  const showConclusion =
    Boolean(doc.summary.conclusion) &&
    (doc.summary.conclusion.trim() !== doc.cover.title.trim() ||
      (doc.summary.points.length === 0 && doc.summary.kpis.length === 0));
  if (showConclusion) {
    out.push(
      new docx.Paragraph({
        spacing: { before: 40, after: 100 },
        children: [
          new docx.TextRun({
            text: doc.summary.conclusion,
            bold: true,
            size: 21,
            color: INK_100,
          }),
        ],
      }),
    );
  }

  for (const pt of doc.summary.points) {
    const children: DocxTextRun[] = [
      new docx.TextRun({ text: pt.text, size: 21, color: INK_100 }),
    ];
    if (pt.refs?.length) {
      children.push(
        new docx.TextRun({
          text: ` ${pt.refs.join(', ')}`,
          superScript: true,
          size: 16,
          color: BRAND,
          bold: true,
        }),
      );
    }
    out.push(
      new docx.Paragraph({
        bullet: { level: 0 },
        spacing: { before: 20, after: 40 },
        children,
      }),
    );
  }

  out.push(
    new docx.Paragraph({
      spacing: { before: 80, after: 60 },
      children: [
        new docx.TextRun({
          text: `${tr('doc.summary.impact')}  `,
          bold: true,
          size: 19,
          color: INK_70,
        }),
        new docx.TextRun({
          text: doc.summary.impact,
          size: 19,
          color: INK_100,
        }),
      ],
    }),
  );

  if (doc.summary.recommendations.length === 0) {
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 120 },
        children: [
          new docx.TextRun({
            text: `${tr('doc.summary.recommendations')}  `,
            bold: true,
            size: 19,
            color: INK_70,
          }),
          new docx.TextRun({
            text: tr('doc.summary.noRecommendations'),
            size: 19,
            color: INK_50,
          }),
        ],
      }),
    );
  } else {
    out.push(
      new docx.Paragraph({
        keepNext: true,
        spacing: { before: 40, after: 40 },
        children: [
          new docx.TextRun({
            text: tr('doc.summary.recommendations'),
            bold: true,
            size: 19,
            color: INK_70,
          }),
        ],
      }),
    );
    doc.summary.recommendations.forEach((rec, idx) => {
      const meta = [rec.owner, rec.due].filter(Boolean).join(' · ');
      const runs: DocxTextRun[] = [
        new docx.TextRun({ text: `${idx + 1}. ${rec.text}`, size: 19, color: INK_100 }),
        new docx.TextRun({
          text: `  [${tr(`doc.summary.risk.${rec.risk}`)}]`,
          size: 17,
          color: INK_70,
        }),
      ];
      if (meta) {
        runs.push(
          new docx.TextRun({
            text: `  ${meta}`,
            size: 17,
            color: INK_50,
          }),
        );
      }
      out.push(
        new docx.Paragraph({
          indent: { left: 240 },
          spacing: { before: 20, after: 40 },
          children: runs,
        }),
      );
    });
  }

  if (doc.summary.kpis.length > 0) {
    const kpis = doc.summary.kpis.slice(0, 4);
    const kpiWidths = normalizeColumnWidths(contentWidthTwips, kpis.length);
    out.push(
      new docx.Table({
        width: { size: contentWidthTwips, type: docx.WidthType.DXA },
        layout: docx.TableLayoutType.FIXED,
        columnWidths: kpiWidths,
        borders: {
          top: { style: docx.BorderStyle.SINGLE, size: 8, color: LINE_STRONG },
          bottom: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_WEAK },
          left: { style: docx.BorderStyle.NONE },
          right: { style: docx.BorderStyle.NONE },
          insideHorizontal: { style: docx.BorderStyle.NONE },
          insideVertical: { style: docx.BorderStyle.SINGLE, size: 4, color: LINE_WEAK },
        },
        rows: [
          new docx.TableRow({
            cantSplit: true,
            children: kpis.map((kpi, idx) =>
              new docx.TableCell({
                width: { size: kpiWidths[idx], type: docx.WidthType.DXA },
                shading: { type: docx.ShadingType.CLEAR, fill: SURFACE_SUB },
                margins: { top: 90, bottom: 90, left: 100, right: 100 },
                children: [
                  new docx.Paragraph({
                    spacing: { before: 0, after: 30, line: 220 },
                    children: [new docx.TextRun({ text: kpi.label, size: 17, color: INK_70 })],
                  }),
                  new docx.Paragraph({
                    spacing: { before: 0, after: 30, line: 340 },
                    children: [
                      new docx.TextRun({
                        text: kpi.value,
                        bold: true,
                        size: 36,
                        color: toneHex(kpi.tone),
                        font: HEADING_FONT,
                      }),
                    ],
                  }),
                  new docx.Paragraph({
                    spacing: { before: 0, after: 0, line: 220 },
                    children: [new docx.TextRun({ text: kpi.compare, size: 16, color: INK_50 })],
                  }),
                ],
              }),
            ),
          }),
        ],
      }),
    );
  }

  return out;
}

function formatTableBlockForWord(
  tbl: ReportTable,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
): { headers: string[]; rows: StyledTableCellInput[][]; rightAlignCols: Set<number>; colRatios?: number[]; note?: string } | null {
  const { block } = tbl;
  const { tr, lookup } = t;

  if (block.type === 'table') {
    const data = (block.data ?? {}) as TableBlockData;
    const columns = data.columns ?? [];
    const rows = data.rows ?? [];
    if (columns.length === 0 || rows.length === 0) return null;

    const isActionItems = isPostmortemActionItemsTable(block.key, columns);
    const isDisposal = isPostmortemDisposalTable(block.key, columns);

    const numericCols = new Set<number>();
    columns.forEach((col, idx) => {
      if (rows.some(row => typeof row[col.key] === 'number')) {
        numericCols.add(idx);
      }
    });

    const headers = columns.map(col => {
      const pmHeader = isActionItems || isDisposal ? lookup(`pages.postmortem.columns.${col.key}`) : undefined;
      return pmHeader || col.label || lookup(`table.columns.${col.key}`) || col.key;
    });

    const formattedRows: StyledTableCellInput[][] = rows.map(row => {
      const rowStatus = typeof row.status === 'string' ? row.status.toLowerCase() : '';
      const rowSevere =
        rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad';
      const rowWarn = rowStatus === 'degraded' || rowStatus === 'warn' || rowStatus === 'warning';

      return columns.map(col => {
        const val = row[col.key];
        const isMonoCol =
          col.key === 'device_name' ||
          col.key === 'host' ||
          col.key === 'service' ||
          col.key === 'mount' ||
          col.key === 'id';

        if (isActionItems && col.key === 'type' && (val === null || val === undefined || val === '')) {
          return { text: tr('pages.postmortem.noActionType'), color: INK_50 };
        }
        if (val === null || val === undefined || val === '') {
          return { text: '—', color: INK_50 };
        }
        if ((col.key === 'at' || (isDisposal && col.key === 'finished_at')) && (typeof val === 'number' || typeof val === 'string')) {
          return { text: formatAbsDateTime(val, tz) || '—' };
        }
        if (typeof val === 'number') {
          const highlight = (col.key === 'p99_seconds' || col.key === 'error_rate') && (rowSevere || rowWarn);
          const text =
            col.key === 'error_rate'
              ? formatMetricValue(val, val > 1 ? '%' : 'ratio')
              : col.key === 'p99_seconds'
                ? formatMetricValue(val, 's')
                : formatMetricValue(val);
          return {
            text,
            bold: highlight,
            color: highlight ? (rowSevere ? BAD : WARN) : INK_100,
          };
        }
        if (typeof val === 'boolean') {
          return { text: tr(val ? 'table.yes' : 'table.no'), color: val ? OK : INK_70 };
        }

        const str = formatPercentLiteral(String(val));
        const lower = str.toLowerCase();
        if (isActionItems && col.key === 'type') {
          return { text: lookup(`pages.postmortem.actionTypes.${lower}`) ?? str };
        }
        if (isActionItems && col.key === 'due') {
          const overdue = isActionItemOverdue(str, row.status, tz);
          return overdue
            ? { text: `${str} (${tr('pages.postmortem.overdue')})`, color: BAD, bold: true }
            : { text: str };
        }
        if (isDisposal && col.key === 'kind') {
          return { text: lookup(`pages.postmortem.disposalKinds.${lower}`) ?? str };
        }
        if (col.key === 'kind') {
          return { text: lookup(`kinds.${lower}`) ?? lookup(`table.values.${lower}`) ?? tr('table.values.unknown') };
        }
        if (col.key === 'template') {
          return { text: lookup(`templates.titles.${str}`) ?? str };
        }
        if (col.key === 'level') {
          return {
            text: lookup(`table.values.${lower}`) ?? tr('table.values.unknown'),
            color: toneHex(lower),
            bold: lower === 'error' || lower === 'fatal',
          };
        }
        if (col.key === 'status' || col.key === 'previous_status' || col.key === 'change' || col.key === 'severity') {
          const label =
            lookup(`table.values.${lower}`) ??
            lookup(`doc.statuses.${lower}`) ??
            lookup(`evidence.state.${lower}`) ??
            tr('table.values.unknown');
          return { text: label, color: toneHex(lower), bold: lower === 'fail' || lower === 'bad' || lower === 'critical' };
        }
        if (col.key === 'check_id') {
          return { text: lookup(`table.checks.${str}`) ?? str };
        }
        return { text: str, mono: isMonoCol };
      });
    });

    const note =
      block.truncated || (typeof data.total === 'number' && data.total > rows.length)
        ? tr('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })
        : undefined;

    return { headers, rows: formattedRows, rightAlignCols: numericCols, note };
  }

  if (block.type === 'comparison') {
    const data = (block.data ?? {}) as ComparisonBlockData;
    const items = data.items ?? [];
    if (items.length === 0) return null;
    const headers = [
      tr('chart.table.metric'),
      tr('doc.table.before'),
      tr('doc.table.after'),
      tr('blocks.delta'),
    ];
    const formattedRows: StyledTableCellInput[][] = items.map(item => {
      const label =
        lookup(item.label_key ?? (item.label === '观测值' ? 'pages.metrics.observed' : '')) ??
        item.label ??
        '—';
      const beforeText =
        item.before.state === 'missing' || item.before.value === null || item.before.value === undefined
          ? '—'
          : formatMetricValue(item.before.value, item.before.unit, '—');
      const afterText =
        item.after.state === 'missing' || item.after.value === null || item.after.value === undefined
          ? '—'
          : formatMetricValue(item.after.value, item.after.unit, '—');
      const missingDelta = item.state === 'missing' || item.delta === undefined;
      const deltaText = missingDelta
        ? tr('blocks.unknown')
        : item.change !== undefined
          ? `${formatRelativePercent(item.change)} (${formatSignedDelta(item.delta!, item.after.unit || item.before.unit)})`
          : formatSignedDelta(item.delta!, item.after.unit || item.before.unit);
      return [
        { text: label },
        { text: beforeText, color: INK_70 },
        { text: afterText, bold: true },
        { text: deltaText, color: missingDelta ? INK_50 : toneHex(item.tone), bold: !missingDelta },
      ];
    });
    return {
      headers,
      rows: formattedRows,
      rightAlignCols: new Set([1, 2, 3]),
      colRatios: [34, 20, 20, 26],
    };
  }

  if (block.type === 'ranking') {
    const data = (block.data ?? {}) as RankingBlockData;
    const items = data.items ?? [];
    if (items.length === 0) return null;
    const isRca = data.verdict !== undefined || items.some(it => 'ranks' in it || 'object' in it);

    if (isRca) {
      const rcaItems = items as RcaCandidateItem[];
      const headers = [
        '#',
        tr('table.columns.object'),
        tr('table.columns.status'),
        tr('doc.appendix.colDetail'),
      ];
      const formattedRows: StyledTableCellInput[][] = rcaItems.map((item, idx) => {
        const statusKey =
          item.status === 'adopted' ? 'adopted' : item.status === 'excluded' ? 'excluded' : 'undecided';
        const statusColor = statusKey === 'adopted' ? BRAND : statusKey === 'undecided' ? WARN : INK_70;
        const cleanReason = (item.reason ?? '').replace(/\s*\[(?:E\d+|m\d+:E\d+)\]/g, '').trim();
        return [
          { text: String(idx + 1), color: INK_50 },
          { text: item.object || tr('blocks.unknown'), bold: statusKey === 'adopted', mono: true },
          { text: tr(`ranking.${statusKey}`), color: statusColor, bold: statusKey === 'adopted' },
          { text: cleanReason || '—', color: INK_70 },
        ];
      });
      return {
        headers,
        rows: formattedRows,
        rightAlignCols: new Set([0]),
        colRatios: [8, 28, 16, 48],
      };
    }

    const valItems = items as ValueRankingItem[];
    const headers = ['#', tr('table.columns.label'), tr('chart.table.value')];
    const formattedRows: StyledTableCellInput[][] = valItems.map((item, idx) => [
      { text: String(idx + 1), color: INK_50 },
      { text: item.label, mono: true },
      { text: formatMetricValue(item.value, item.unit), bold: idx === 0 },
    ]);
    return {
      headers,
      rows: formattedRows,
      rightAlignCols: new Set([0, 2]),
      colRatios: [10, 64, 26],
    };
  }

  return null;
}

function buildBlockElements(
  docx: DocxModule,
  block: ResolvedBlock,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  contentWidthTwips: number,
): DocxFileChild[] {
  const { tr, lookup } = t;
  const out: DocxFileChild[] = [];
  const data = block.data ?? {};

  if (block.title && block.type !== 'callout') {
    out.push(
      new docx.Paragraph({
        heading: docx.HeadingLevel.HEADING_2,
        keepNext: true,
        children: [new docx.TextRun({ text: block.title })],
      }),
    );
  }

  if (block.type === 'timeline') {
    const tl = data as TimelineBlockData;
    const events = tl.events ?? [];
    if (events.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    if (hasPhaseTimeline(events)) {
      const model = buildPhaseTimeline(events, 12);
      const phaseHeaders = model.segments.map(seg => tr(`pages.postmortem.phases.${seg.phase}`));
      const phaseCells: StyledTableCellInput[] = model.segments.map(seg => {
        if (!seg.present) {
          return { text: tr('pages.postmortem.phaseMissing'), color: INK_50 };
        }
        if (seg.durationMs !== null) {
          return { text: formatPhaseDuration(seg.durationMs, t.isEn), bold: true, color: INK_100 };
        }
        return { text: seg.firstAt !== null ? formatAbsDateTime(seg.firstAt, tz) || '—' : tr('pages.postmortem.phaseMissing'), color: INK_70 };
      });
      out.push(
        buildStyledTable(docx, {
          headers: phaseHeaders,
          rows: [phaseCells],
          contentWidthTwips,
        }),
      );
      if (model.nodes.length > 0) {
        const nodeRows: StyledTableCellInput[][] = model.nodes.map(ev => {
          const rawLabel = ev.label_key ? lookup(ev.label_key) ?? ev.label : ev.label;
          const eventText = resolvePhaseEventLabel(ev, rawLabel, key => tr(key));
          const phaseTag = isPostmortemPhase(ev.phase) ? `[${tr(`pages.postmortem.phases.${ev.phase}`)}] ` : '';
          const sourceText = tr(resolveEventSourceKey(ev.source));
          return [
            { text: formatAbsDateTime(ev.at, tz) || '—', color: INK_70 },
            { text: `${phaseTag}${eventText}`, color: INK_100 },
            { text: sourceText, color: INK_70 },
          ];
        });
        out.push(
          new docx.Paragraph({
            spacing: { before: 80, after: 0 },
            children: [],
          }),
          buildStyledTable(docx, {
            headers: [
              tr('pages.postmortem.columns.at'),
              tr('pages.postmortem.columns.event'),
              tr('pages.postmortem.columns.source'),
            ],
            rows: nodeRows,
            colRatios: [24, 58, 18],
            contentWidthTwips,
          }),
        );
      }
      if (model.omittedNodes > 0 || (tl.omitted ?? 0) > 0) {
        out.push(
          new docx.Paragraph({
            spacing: { before: 40, after: 40 },
            children: [
              new docx.TextRun({
                text: tr('timeline.omitted', { count: model.omittedNodes + (tl.omitted ?? 0) }),
                size: 17,
                color: INK_50,
              }),
            ],
          }),
        );
      }
      return out;
    }
    const fallback = tr('table.values.unknown');
    const resolved = events.map(ev => ({
      at: ev.at,
      kind: ev.kind,
      label:
        (ev.label_key ? lookup(ev.label_key) : undefined) ??
        ev.label ??
        lookup(`timeline.kinds.${ev.kind}`) ??
        fallback,
      ref: ev.ref,
    }));
    const { sameDay, date, rows } = prepareDocTimelineEvents(resolved, tz);
    if (sameDay && date) {
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 40 },
          children: [new docx.TextRun({ text: date, size: 17, color: INK_50 })],
        }),
      );
    }
    for (const row of rows) {
      const countTag = row.count > 1 ? ` ${tr('doc.timeline.repeatCount', { count: row.count })}` : '';
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 40 },
          children: [
            new docx.TextRun({ text: `${row.time}  `, size: 18, color: INK_70, bold: true }),
            new docx.TextRun({ text: `${row.label}${countTag}`, size: 19, color: INK_100 }),
          ],
        }),
      );
    }
    if ((tl.omitted ?? 0) > 0) {
      out.push(
        new docx.Paragraph({
          children: [new docx.TextRun({ text: tr('timeline.omitted', { count: tl.omitted }), size: 17, color: INK_50 })],
        }),
      );
    }
    return out;
  }

  if (block.type === 'kv') {
    const pairs = ((data as KvBlockData).pairs ?? []);
    if (pairs.length === 0) return out;
    const rows: StyledTableCellInput[][] = pairs.map(pair => {
      const label = (pair.label_key ? lookup(pair.label_key) : undefined) ?? pair.key ?? '—';
      const field = pair.field;
      let valText = '—';
      let mono = false;
      if (field && field.state !== 'missing' && field.value !== null && field.value !== undefined && field.value !== '') {
        if (field.pick === 'agreement' && typeof field.value === 'string') {
          valText = lookup(`agreement.${field.value}`) ?? field.value;
        } else if (typeof field.value === 'number') {
          valText = formatMetricValue(field.value, field.unit);
        } else {
          valText = formatPercentLiteral(String(field.value));
          mono = true;
        }
      } else if (pair.text) {
        valText = formatPercentLiteral(pair.text);
        mono = true;
      }
      return [
        { text: label, color: INK_70 },
        { text: valText, mono, color: valText === '—' ? INK_50 : INK_100 },
      ];
    });
    out.push(
      buildStyledTable(docx, {
        headers: [tr('table.columns.name'), tr('chart.table.value')],
        rows,
        colRatios: [34, 66],
        contentWidthTwips,
      }),
    );
    return out;
  }

  if (block.type === 'checklist') {
    const items = (data as ChecklistBlockData).items ?? [];
    if (items.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    for (const item of items) {
      const result = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
      const refutation = block.key === 'verification';
      const badge = tr(`${refutation ? 'refutation' : 'checklist'}.${result}`);
      const text = (item.label_key ? lookup(item.label_key) : undefined) ?? item.text ?? '';
      if (!text.trim()) continue;
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 40 },
          children: [
            new docx.TextRun({
              text: `[${badge}] `,
              bold: true,
              size: 18,
              color: refutation ? (result === 'fail' ? WARN : INK_70) : result === 'pass' ? OK : result === 'fail' ? BAD : WARN,
            }),
            new docx.TextRun({ text: text.trim(), size: 19, color: result === 'unknown' ? INK_70 : INK_100 }),
            ...(item.refs ?? []).map(ref => new docx.TextRun({ text: ` [${ref}]`, size: 17, color: BRAND })),
          ],
        }),
      );
    }
    return out;
  }

  if (block.type === 'text') {
    const body = ((data as TextBlockData).body ?? '').trim();
    if (!body) return out;
    for (const rawLine of body.split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line) continue;
      if (line.startsWith('### ') || line.startsWith('## ') || line.startsWith('# ')) {
        const headingText = line.replace(/^#{1,3}\s+/, '').trim();
        out.push(
          new docx.Paragraph({
            heading: docx.HeadingLevel.HEADING_3,
            keepNext: true,
            children: [new docx.TextRun({ text: headingText })],
          }),
        );
      } else if (line.startsWith('- ') || line.startsWith('* ')) {
        out.push(
          new docx.Paragraph({
            bullet: { level: 0 },
            spacing: { before: 20, after: 40 },
            children: inlineMarkdownRuns(docx, line.slice(2).trim()),
          }),
        );
      } else {
        out.push(
          new docx.Paragraph({
            spacing: { before: 20, after: 60 },
            children: inlineMarkdownRuns(docx, line),
          }),
        );
      }
    }
    return out;
  }

  if (block.type === 'action_list') {
    const items = ((data as ActionListBlockData).items ?? []);
    if (items.length === 0) return out;
    for (const item of items) {
      const kind = item.kind === 'read_only' || item.kind === 'approval' ? item.kind : 'manual';
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: item.command ? 20 : 50 },
          children: [
            new docx.TextRun({
              text: `[${tr(`actions.kind.${kind}`)}] `,
              bold: true,
              size: 18,
              color: kind === 'read_only' ? OK : kind === 'approval' ? WARN : INK_70,
            }),
            new docx.TextRun({ text: item.title, size: 19, color: INK_100 }),
          ],
        }),
      );
      if (item.command) {
        out.push(
          new docx.Paragraph({
            indent: { left: 280 },
            spacing: { before: 0, after: 60 },
            children: [new docx.TextRun({ text: item.command, font: MONO_FONT, size: 17, color: INK_70 })],
          }),
        );
      }
    }
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 80 },
        children: [new docx.TextRun({ text: tr('actions.advisoryNotice'), size: 17, color: INK_50 })],
      }),
    );
    return out;
  }

  if (block.type === 'scorecard') {
    const sc = data as ScorecardBlockData;
    const scoreText = typeof sc.score === 'number' && !Number.isNaN(sc.score) ? `${Math.round(sc.score)} / 100` : tr('scorecard.insufficient');
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 60 },
        children: [
          new docx.TextRun({
            text: scoreText,
            bold: true,
            size: 28,
            color: typeof sc.score === 'number' ? (sc.score >= 85 ? OK : sc.score >= 60 ? WARN : BAD) : INK_50,
          }),
        ],
      }),
    );
    const dims = sc.dimensions ?? [];
    if (dims.length > 0) {
      out.push(
        buildStyledTable(docx, {
          headers: [tr('table.columns.category'), tr('chart.table.value')],
          rows: dims.map(d => [
            { text: lookup(`scorecard.dimensions.${d.key}`) ?? d.key },
            { text: formatPercent(d.score, 'percent') },
          ]),
          rightAlignCols: new Set([1]),
          colRatios: [65, 35],
          contentWidthTwips,
        }),
      );
    }
    return out;
  }

  if (block.type === 'waterfall') {
    const wf = data as WaterfallBlockData;
    const rows = wf.rows ?? [];
    if (rows.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    const isRanges = wf.pick === 'ranges';
    out.push(
      buildStyledTable(docx, {
        headers: [tr('waterfall.operation'), tr('chart.table.value')],
        rows: rows.map(row => {
          const name = isRanges
            ? row.label || row.service || String(row.id ?? '')
            : [row.service, row.operation || row.label].filter(Boolean).join(' · ');
          const isBad = row.status === 'error' || row.status === 'bad';
          return [
            { text: name || '—', mono: true, color: isBad ? BAD : INK_100 },
            { text: formatMetricValue(row.duration_ms, 'ms'), color: isBad ? BAD : INK_100, bold: isBad },
          ];
        }),
        rightAlignCols: new Set([1]),
        colRatios: [76, 24],
        contentWidthTwips,
      }),
    );
    return out;
  }

  if (block.type === 'log_excerpt') {
    const le = data as LogExcerptBlockData;
    const lines = le.lines ?? [];
    if (lines.length === 0) {
      out.push(new docx.Paragraph({ children: [new docx.TextRun({ text: tr('blocks.missingData'), color: INK_50 })] }));
      return out;
    }
    for (const entry of lines) {
      const prefix = [
        entry.at !== undefined ? formatAbsDateTime(entry.at, tz) : '',
        entry.level ? (lookup(`table.values.${entry.level.toLowerCase()}`) ?? entry.level) : '',
        entry.service || entry.host || '',
      ]
        .filter(Boolean)
        .join(' · ');
      out.push(
        new docx.Paragraph({
          shading: { type: docx.ShadingType.CLEAR, fill: SURFACE_SUB },
          spacing: { before: 10, after: 20, line: 220 },
          children: [
            ...(prefix ? [new docx.TextRun({ text: `${prefix}  `, font: MONO_FONT, size: 16, color: INK_50 })] : []),
            new docx.TextRun({ text: entry.line ?? '', font: MONO_FONT, size: 16, color: INK_100 }),
          ],
        }),
      );
    }
    return out;
  }

  if (block.type === 'callout') {
    const c = data as CalloutBlockData;
    const color = toneHex(c.tone);
    if (block.title) {
      out.push(
        new docx.Paragraph({
          heading: docx.HeadingLevel.HEADING_3,
          keepNext: true,
          border: { left: { style: docx.BorderStyle.SINGLE, size: 18, color, space: 6 } },
          children: [new docx.TextRun({ text: block.title, color: INK_100 })],
        }),
      );
    }
    for (const pt of c.points ?? []) {
      out.push(
        new docx.Paragraph({
          bullet: { level: 0 },
          spacing: { before: 10, after: 40 },
          children: [new docx.TextRun({ text: pt, size: 19, color: INK_70 })],
        }),
      );
    }
    return out;
  }

  if (block.type === 'stats') {
    const items = ((data as StatsBlockData).items ?? []);
    if (items.length === 0) return out;
    out.push(
      buildStyledTable(docx, {
        headers: [tr('chart.table.metric'), tr('chart.table.value')],
        rows: items.map(it => [
          { text: (it.label_key ? lookup(it.label_key) : undefined) ?? it.label ?? it.pick },
          {
            text:
              it.state === 'missing' || it.value === null || it.value === undefined
                ? '—'
                : formatMetricValue(it.value, it.unit),
          },
        ]),
        rightAlignCols: new Set([1]),
        colRatios: [65, 35],
        contentWidthTwips,
      }),
    );
    return out;
  }

  if (block.type === 'ranking') {
    const verdict = (data as RankingBlockData).verdict;
    const message = verdict === 'insufficient_evidence' ? 'pages.conclusion.insufficient_evidence' : 'blocks.missingData';
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 40 },
        children: [new docx.TextRun({ text: tr(message), size: 19, color: INK_50 })],
      }),
    );
    return out;
  }

  return out;
}

function buildAppendixElements(
  docx: DocxModule,
  app: ReportAppendix,
  isFirst: boolean,
  t: ReturnType<typeof createReportTranslator>,
  contentWidthTwips: number,
): DocxFileChild[] {
  const { tr } = t;
  const out: DocxFileChild[] = [];

  out.push(
    new docx.Paragraph({
      heading: docx.HeadingLevel.HEADING_1,
      pageBreakBefore: isFirst,
      keepNext: true,
      children: [
        new docx.TextRun({
          text: `${tr('doc.appendix.prefix', { letter: app.letter })}  `,
          color: BRAND,
          bold: true,
        }),
        new docx.TextRun({ text: app.title }),
      ],
    }),
  );

  if (app.letter === 'A') {
    if (app.items.some(item => !item.query)) {
      out.push(
        new docx.Paragraph({
          spacing: { before: 0, after: 60 },
          children: [new docx.TextRun({ text: tr('doc.appendix.noQueryNote'), size: 17, color: INK_50 })],
        }),
      );
    }
    out.push(
      buildStyledTable(docx, {
        headers: [
          tr('doc.appendix.colId'),
          tr('doc.appendix.colSource'),
          tr('doc.appendix.colWindow'),
          tr('doc.appendix.colQuery'),
        ],
        rows: app.items.map(item => [
          { text: item.id, color: INK_70 },
          { text: `${item.title}\n${item.body}` },
          { text: item.window || '—', color: INK_70 },
          { text: item.query || '—', mono: Boolean(item.query), color: item.query ? INK_100 : INK_50 },
        ]),
        colRatios: [10, 28, 22, 40],
        contentWidthTwips,
      }),
    );
  } else {
    out.push(
      buildStyledTable(docx, {
        headers: [
          tr('doc.appendix.colId'),
          app.letter === 'B' ? tr('doc.appendix.colStatus') : tr('doc.appendix.colItem'),
          app.letter === 'B' ? tr('doc.appendix.colFinding') : tr('doc.appendix.colDetail'),
        ],
        rows: app.items.map(item => [
          { text: item.id, color: INK_70 },
          { text: item.title, color: INK_70 },
          { text: item.body },
        ]),
        colRatios: [12, 28, 60],
        contentWidthTwips,
      }),
    );
  }

  return out;
}

async function buildSectionElements(
  docx: DocxModule,
  section: ReportSection,
  isFirstSection: boolean,
  t: ReturnType<typeof createReportTranslator>,
  tz: string,
  options: WordExportOptions,
  contentWidthTwips: number,
): Promise<DocxFileChild[]> {
  const { tr } = t;
  const out: DocxFileChild[] = [];

  out.push(
    new docx.Paragraph({
      heading: docx.HeadingLevel.HEADING_1,
      pageBreakBefore: isFirstSection,
      keepNext: true,
      children: [
        new docx.TextRun({ text: `${section.number}  `, color: BRAND, bold: true }),
        new docx.TextRun({ text: section.title }),
      ],
    }),
  );

  for (const line of section.lead) {
    out.push(
      new docx.Paragraph({
        spacing: { before: 20, after: 80 },
        children: [new docx.TextRun({ text: line, size: 21, color: INK_70 })],
      }),
    );
  }

  for (const fig of section.figures) {
    out.push(...(await buildFigureElements(docx, fig, tr, options, contentWidthTwips)));
  }

  for (const tbl of section.tables) {
    const parsed = formatTableBlockForWord(tbl, t, tz);
    out.push(
      new docx.Paragraph({
        keepNext: true,
        spacing: { before: 140, after: 40 },
        children: [
          new docx.TextRun({ text: `${tr('doc.table.prefix', { number: tbl.number })}  `, bold: true, size: 21, color: BRAND }),
          new docx.TextRun({ text: tbl.caption, bold: true, size: 21, color: INK_100 }),
        ],
      }),
    );
    if (parsed) {
      out.push(
        buildStyledTable(docx, {
          headers: parsed.headers,
          rows: parsed.rows,
          rightAlignCols: parsed.rightAlignCols,
          colRatios: parsed.colRatios,
          contentWidthTwips,
        }),
      );
      if (parsed.note) {
        out.push(
          new docx.Paragraph({
            spacing: { before: 30, after: 20 },
            children: [new docx.TextRun({ text: parsed.note, size: 17, color: INK_50 })],
          }),
        );
      }
    } else {
      out.push(
        new docx.Paragraph({
          spacing: { before: 20, after: 60 },
          children: [new docx.TextRun({ text: tr('blocks.emptyTable'), size: 19, color: INK_50 })],
        }),
      );
    }
    if (tbl.source) {
      out.push(
        new docx.Paragraph({
          spacing: { before: 40, after: 120 },
          children: [new docx.TextRun({ text: tbl.source, size: 17, color: INK_50 })],
        }),
      );
    }
  }

  for (const block of section.blocks) {
    out.push(...buildBlockElements(docx, block, t, tz, contentWidthTwips));
  }

  return out;
}

async function buildFigureElements(
  docx: DocxModule,
  fig: ReportFigure,
  tr: ReturnType<typeof createReportTranslator>['tr'],
  options: WordExportOptions,
  contentWidthTwips: number,
): Promise<DocxFileChild[]> {
  const out: DocxFileChild[] = [];
  const figureId = fig.block.key || `figure-${fig.number}`;

  out.push(
    new docx.Paragraph({
      keepNext: true,
      spacing: { before: 140, after: fig.subcaption ? 20 : 60 },
      children: [
        new docx.TextRun({
          text: `${tr('doc.figure.prefix', { number: fig.number })}  `,
          bold: true,
          size: 21,
          color: BRAND,
        }),
        new docx.TextRun({
          text: fig.caption,
          bold: true,
          size: 21,
          color: INK_100,
        }),
      ],
    }),
  );

  if (fig.subcaption) {
    out.push(
      new docx.Paragraph({
        keepNext: true,
        spacing: { before: 0, after: 60 },
        children: [new docx.TextRun({ text: fig.subcaption, size: 18, color: INK_70 })],
      }),
    );
  }

  let pngBlob: Blob | null = null;
  let legend: FigureLegendRow[] = [];
  try {
    const rendered = await options.renderFigure(figureId, FIGURE_RASTER_WIDTH_PX);
    if (rendered instanceof Blob) pngBlob = rendered;
    else if (rendered) {
      pngBlob = rendered.png;
      legend = rendered.legend ?? [];
    }
  } catch {
    pngBlob = null;
  }

  if (pngBlob && pngBlob.size > 0) {
    const pngBytes = new Uint8Array(await pngBlob.arrayBuffer());
    const dims = readPngDimensions(pngBytes);
    const displayWidth = FIGURE_DISPLAY_WIDTH_PX;
    const rawHeight = dims
      ? Math.round(displayWidth * (dims.height / dims.width))
      : Math.round(displayWidth * (66 / 174));
    const displayHeight = Math.max(40, Math.min(FIGURE_MAX_DISPLAY_HEIGHT_PX, rawHeight));
    out.push(
      new docx.Paragraph({
        alignment: docx.AlignmentType.CENTER,
        keepNext: true,
        spacing: { before: 20, after: 40 },
        children: [
          new docx.ImageRun({
            type: 'png',
            data: pngBytes,
            transformation: { width: displayWidth, height: displayHeight },
          }),
        ],
      }),
    );
    if (legend.length > 0) {
      out.push(
        buildStyledTable(docx, {
          headers: [tr('chart.legend.series'), tr('chart.legend.last'), tr('chart.legend.peak'), tr('chart.legend.avg')],
          rows: legend.map(row => [
            { text: row.name, color: INK_70 },
            { text: row.last, bold: true, color: INK_100 },
            { text: row.peak, color: INK_70 },
            { text: row.avg, color: INK_70 },
          ]),
          rightAlignCols: new Set([1, 2, 3]),
          colRatios: [0.46, 0.18, 0.18, 0.18],
          contentWidthTwips,
        }),
      );
    }
  }

  out.push(
    new docx.Paragraph({
      spacing: { before: 20, after: 140 },
      children: [new docx.TextRun({ text: fig.source, size: 17, color: INK_50 })],
    }),
  );

  return out;
}

/**
 * Builds the .docx: cover, executive summary, styled heading levels (Heading 1–3),
 * tables, PNG figures with captions, a TOC field (updated by Word on open),
 * header / footer with page numbers and classification.
 */
export async function buildReportDocx(doc: ReportDoc, options: WordExportOptions): Promise<Blob> {
  const docx = await import('docx');
  const t = createReportTranslator(options.language || 'zh-CN');
  const { tr, lookup } = t;
  const tz = options.timezone || 'UTC';
  const contentWidthTwips = Math.round(docx.convertMillimetersToTwip(A4_CONTENT_WIDTH_MM));

  const shortHeaderTitle = doc.meta.header.split(' · ')[0] || doc.cover.title;
  const headerRight = `${doc.cover.classification} · ${doc.cover.status}`;
  const footerNotice = doc.meta.footerNotice || (doc.meta.aiUnconfirmed ? tr('doc.cover.aiUnconfirmed') : '');
  const footerLeft = [
    doc.cover.classification,
    'Picus',
    doc.cover.reportNo,
    doc.cover.version,
    ...(footerNotice ? [footerNotice] : []),
  ]
    .filter(Boolean)
    .join(' · ');
  const pageTemplate =
    lookup('doc.meta.pageOfTotal') ??
    (t.isEn ? 'Page {{page}} of {{pages}}' : '第 {{page}} 页 / 共 {{pages}} 页');

  const createFooter = () =>
    new docx.Footer({
      children: [
        new docx.Paragraph({
          tabStops: [{ type: docx.TabStopType.RIGHT, position: contentWidthTwips }],
          border: {
            top: { style: docx.BorderStyle.SINGLE, size: 4, color: LINE_WEAK, space: 4 },
          },
          spacing: { before: 0, after: 0 },
          children: [
            new docx.TextRun({ text: footerLeft, size: 16, color: INK_50, font: BODY_FONT }),
            new docx.TextRun({ children: [new docx.Tab()] }),
            ...buildFooterPageRuns(docx, pageTemplate),
          ],
        }),
      ],
    });

  const children: DocxFileChild[] = [
    ...buildCoverElements(docx, doc, tr, contentWidthTwips),
    ...buildSummaryElements(docx, doc, tr, contentWidthTwips),
  ];

  if (doc.sections.length > 0) {
    children.push(
      new docx.Paragraph({
        keepNext: true,
        spacing: { before: 200, after: 80 },
        children: [
          new docx.TextRun({
            text: tr('doc.summary.toc'),
            bold: true,
            size: 23,
            color: INK_100,
            font: HEADING_FONT,
          }),
        ],
      }),
      new docx.TableOfContents(tr('doc.summary.toc'), {
        hyperlink: true,
        headingStyleRange: '1-3',
      }),
    );
  }

  for (let i = 0; i < doc.sections.length; i += 1) {
    children.push(
      ...(await buildSectionElements(docx, doc.sections[i], i === 0, t, tz, options, contentWidthTwips)),
    );
  }

  for (let i = 0; i < doc.appendices.length; i += 1) {
    children.push(...buildAppendixElements(docx, doc.appendices[i], i === 0, t, contentWidthTwips));
  }

  const document = new docx.Document({
    title: doc.cover.title,
    subject: doc.cover.kind,
    creator: doc.cover.generatedBy || 'Picus',
    description: doc.summary.conclusion,
    features: {
      updateFields: true,
    },
    styles: {
      default: {
        document: {
          run: { font: BODY_FONT, size: 21, color: INK_100 },
          paragraph: { spacing: { line: 300, after: 100 } },
        },
        heading1: {
          run: { font: HEADING_FONT, size: 30, bold: true, color: INK_100 },
          paragraph: {
            spacing: { before: 300, after: 120 },
            keepNext: true,
            keepLines: true,
            border: {
              top: { style: docx.BorderStyle.SINGLE, size: 6, color: LINE_STRONG, space: 6 },
            },
          },
        },
        heading2: {
          run: { font: HEADING_FONT, size: 23, bold: true, color: INK_100 },
          paragraph: {
            spacing: { before: 200, after: 80 },
            keepNext: true,
            keepLines: true,
          },
        },
        heading3: {
          run: { font: HEADING_FONT, size: 21, bold: true, color: INK_70 },
          paragraph: {
            spacing: { before: 140, after: 60 },
            keepNext: true,
            keepLines: true,
          },
        },
        caption: {
          run: { font: HEADING_FONT, size: 19, bold: true, color: INK_100 },
        },
      },
    },
    sections: [
      {
        properties: {
          titlePage: true,
          page: {
            size: {
              width: Math.round(docx.convertMillimetersToTwip(210)),
              height: Math.round(docx.convertMillimetersToTwip(297)),
            },
            margin: {
              top: Math.round(docx.convertMillimetersToTwip(22)),
              bottom: Math.round(docx.convertMillimetersToTwip(20)),
              left: Math.round(docx.convertMillimetersToTwip(18)),
              right: Math.round(docx.convertMillimetersToTwip(18)),
              header: Math.round(docx.convertMillimetersToTwip(10)),
              footer: Math.round(docx.convertMillimetersToTwip(10)),
            },
          },
        },
        headers: {
          first: new docx.Header({ children: [new docx.Paragraph({})] }),
          default: new docx.Header({
            children: [
              new docx.Paragraph({
                tabStops: [{ type: docx.TabStopType.RIGHT, position: contentWidthTwips }],
                border: {
                  bottom: { style: docx.BorderStyle.SINGLE, size: 4, color: LINE_WEAK, space: 4 },
                },
                spacing: { before: 0, after: 0 },
                children: [
                  new docx.TextRun({ text: shortHeaderTitle, size: 16, color: INK_50, font: BODY_FONT }),
                  new docx.TextRun({ children: [new docx.Tab()] }),
                  new docx.TextRun({ text: headerRight, size: 16, color: INK_50, font: BODY_FONT }),
                ],
              }),
            ],
          }),
        },
        footers: {
          first: createFooter(),
          default: createFooter(),
        },
        children,
      },
    ],
  });

  return docx.Packer.toBlob(document);
}

function escapeXml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function renderTopologyToSvg(
  data: TopologyBlockData,
  width: number,
): { svg: string; width: number; height: number } | null {
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  if (nodes.length === 0) return null;

  const byHop = new Map<number, TopologyNodeCard[]>();
  for (const node of nodes) {
    const hop = node.hops ?? 0;
    const list = byHop.get(hop) ?? [];
    list.push(node);
    byHop.set(hop, list);
  }
  const hops = [...byHop.keys()].sort((a, b) => a - b);
  const maxRows = Math.max(1, ...hops.map(h => byHop.get(h)!.length));
  const rowH = 56;
  const padY = 20;
  const height = Math.max(160, padY * 2 + maxRows * rowH);
  const colW = width / Math.max(1, hops.length);
  const cardW = Math.min(200, Math.max(110, colW - 36));
  const cardH = 34;

  const pos = new Map<string, { x: number; y: number; w: number; h: number; node: TopologyNodeCard }>();
  hops.forEach((hop, colIdx) => {
    const list = byHop.get(hop)!;
    const totalH = list.length * rowH;
    const startY = (height - totalH) / 2 + (rowH - cardH) / 2;
    list.forEach((node, rowIdx) => {
      const x = colIdx * colW + (colW - cardW) / 2;
      const y = startY + rowIdx * rowH;
      pos.set(String(node.id), { x, y, w: cardW, h: cardH, node });
    });
  });

  const edgeSvg = edges
    .map(edge => {
      const from = pos.get(edge.from);
      const to = pos.get(edge.to);
      if (!from || !to) return '';
      const x1 = from.x + from.w;
      const y1 = from.y + from.h / 2;
      const x2 = to.x;
      const y2 = to.y + to.h / 2;
      const d = `M${x1} ${y1} C${(x1 + x2) / 2} ${y1}, ${(x1 + x2) / 2} ${y2}, ${x2} ${y2}`;
      const stroke = edge.state === 'bad' ? `#${BAD}` : edge.state === 'warn' ? `#${WARN}` : REPORT_PALETTE.lineStrong;
      return `<path d="${d}" fill="none" stroke="${stroke}" stroke-width="${edge.state === 'bad' ? 2.2 : 1.5}" />`;
    })
    .join('');

  const nodeSvg = [...pos.entries()]
    .map(([id, box]) => {
      const { node } = box;
      const bad = node.status === 'bad' || node.status === 'down';
      const warn = node.status === 'warn' || node.status === 'degraded';
      const stroke = bad ? `#${BAD}` : node.highlight ? `#${BRAND}` : warn ? `#${WARN}` : `#${LINE_STRONG}`;
      const fill = bad ? REPORT_PALETTE.badSoft : '#FFFFFF';
      const dot = bad ? `#${BAD}` : warn ? `#${WARN}` : `#${OK}`;
      const maxChars = Math.max(8, Math.floor((box.w - 28) / 7));
      const label = node.name.length > maxChars ? `${node.name.slice(0, maxChars - 1)}…` : node.name;
      const sw = id === data.center || node.highlight ? 2 : 1.25;
      return `<rect x="${box.x}" y="${box.y}" width="${box.w}" height="${box.h}" rx="6" fill="${fill}" stroke="${stroke}" stroke-width="${sw}" />` +
        `<circle cx="${box.x + 12}" cy="${box.y + box.h / 2}" r="4" fill="${dot}" />` +
        `<text x="${box.x + 22}" y="${box.y + box.h / 2 + 4}" fill="#${INK_100}" font-size="12" font-family="Consolas, 'Microsoft YaHei', sans-serif">${escapeXml(label)}</text>`;
    })
    .join('');

  const svg = [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}">`,
    `<rect width="${width}" height="${height}" fill="#FFFFFF" />`,
    edgeSvg,
    nodeSvg,
    '</svg>',
  ].join('');

  return { svg, width, height };
}

/** Builds a Word (.docx) export from a VersionExport snapshot and triggers browser download. */
export async function downloadReportWord(
  data: VersionExport,
  opts?: { templateKey?: string; language?: string },
): Promise<void> {
  const lang = opts?.language || data.language || 'zh-CN';
  const doc = buildVersionExportDoc(data, lang, opts?.templateKey);
  const { lookup } = createReportTranslator(lang);

  const figureMap = new Map<string, ReportFigure>();
  for (const section of doc.sections) {
    for (const fig of section.figures) {
      figureMap.set(fig.block.key || `figure-${fig.number}`, fig);
    }
  }

  const resolveSliceLabel = (key?: string, label?: string) => {
    if (key === 'pass' || key === 'warn' || key === 'fail' || key === 'nodata') {
      return lookup(`pages.inspection.${key}`) ?? lookup(`table.values.${key}`) ?? label ?? key;
    }
    if (key) return lookup(`table.values.${key}`) ?? label ?? key;
    return label || '—';
  };

  const renderFigure = async (figureId: string, widthPx: number): Promise<RenderedFigure | null> => {
    const fig = figureMap.get(figureId);
    if (!fig) return null;
    try {
      const { svgToPngBlob } = await import('./exportPanel');
      const logicalW = Math.max(420, Math.round(widthPx / 2));

      if (fig.block.type === 'chart' || fig.block.type === 'sparkline') {
        const { renderSingleChartSvg } = await import('./blocks/chart/ssrChart');
        const logicalH =
          fig.block.type === 'sparkline' ? 220 : Math.round(logicalW * (66 / 174));
        const rendered = await renderSingleChartSvg((fig.block.data ?? {}) as ChartBlockData, {
          theme: 'light',
          mode: 'print-a4',
          width: logicalW,
          height: logicalH,
          timezone: data.timezone,
          language: lang,
          resolveSliceLabel,
        });
        if (!rendered) return null;
        const png = await svgToPngBlob(rendered.svg, rendered.width, rendered.height, 2);
        const chart = (fig.block.data ?? {}) as ChartBlockData;
        const timeSeries = rendered.kind === 'line' || rendered.kind === 'area';
        // The A4 view prints the series table under every time-series chart; Word carries the same values.
        const legend = timeSeries
          ? rendered.visuals.map(vis => {
              const unitTag = chart.axis_units ? formatUnitLabel(vis.unit) : '';
              const value = (v: number | null) => (v === null ? '—' : formatMetricValue(v, vis.unit));
              return {
                name: unitTag ? `${vis.name} (${unitTag})` : vis.name,
                last: value(vis.lastValue),
                peak: value(vis.maxValue),
                avg: value(vis.avgValue),
              };
            })
          : [];
        return { png, legend };
      }

      if (fig.block.type === 'topology') {
        const topoSvg = renderTopologyToSvg((fig.block.data ?? {}) as TopologyBlockData, logicalW);
        if (!topoSvg) return null;
        return { png: await svgToPngBlob(topoSvg.svg, topoSvg.width, topoSvg.height, 2) };
      }
    } catch {
      return null;
    }
    return null;
  };

  const blob = await buildReportDocx(doc, {
    language: lang,
    timezone: data.timezone,
    renderFigure,
  });

  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = formatExportFileName(doc, 'docx');
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
}
