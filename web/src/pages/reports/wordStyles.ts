import { REPORT_PALETTE } from './layoutTokens';
import { parseSafeInlineMarkdown } from './format';

export type DocxModule = typeof import('docx');
type DocxParagraph = InstanceType<DocxModule['Paragraph']>;
type DocxTable = InstanceType<DocxModule['Table']>;
type DocxTableOfContents = InstanceType<DocxModule['TableOfContents']>;
export type DocxTextRun = InstanceType<DocxModule['TextRun']>;
export type DocxFileChild = DocxParagraph | DocxTable | DocxTableOfContents;

export const BODY_FONT = { ascii: 'Calibri', hAnsi: 'Calibri', eastAsia: '等线', cs: 'Calibri' } as const;
export const HEADING_FONT = { ascii: 'Calibri', hAnsi: 'Calibri', eastAsia: 'Microsoft YaHei', cs: 'Calibri' } as const;
export const MONO_FONT = { ascii: 'Consolas', hAnsi: 'Consolas', eastAsia: 'Microsoft YaHei', cs: 'Consolas' } as const;

export const INK_100 = REPORT_PALETTE.text.slice(1).toUpperCase();
export const INK_70 = REPORT_PALETTE.muted.slice(1).toUpperCase();
export const INK_50 = REPORT_PALETTE.dim.slice(1).toUpperCase();
export const LINE_STRONG = REPORT_PALETTE.lineStrong.slice(1).toUpperCase();
export const LINE_WEAK = REPORT_PALETTE.line.slice(1).toUpperCase();
export const SURFACE_SUB = REPORT_PALETTE.panel2.slice(1).toUpperCase();
export const BRAND = REPORT_PALETTE.accent.slice(1).toUpperCase();
export const OK = REPORT_PALETTE.ok.slice(1).toUpperCase();
export const WARN = REPORT_PALETTE.warn.slice(1).toUpperCase();
export const WARN_BG = REPORT_PALETTE.warnSoft.slice(1).toUpperCase();
export const BAD = REPORT_PALETTE.danger.slice(1).toUpperCase();
const INFO = REPORT_PALETTE.info.slice(1).toUpperCase();

export function normalizeColumnWidths(totalTwips: number, count: number, ratios?: number[]): number[] {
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

export interface StyledTableCellInput {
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

export function buildStyledTable(docx: DocxModule, opts: StyledTableOptions): DocxTable {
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

export function inlineMarkdownRuns(docx: DocxModule, line: string): DocxTextRun[] {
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

export function toneHex(tone?: string): string {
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
