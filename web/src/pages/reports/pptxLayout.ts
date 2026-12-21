import { DECK_LAYOUT } from './layoutTokens';
import type { OfficeChart } from './exportPlan';
import type { ReportFigure } from './reportDoc';
import { INK_100, type StyledTableCellInput } from './wordStyles';

export type Box = { x: number; y: number; w: number; h: number };
export const box = (x: number, y: number, w: number, h: number): Box => ({ x, y, w, h });
export const field = box(DECK_LAYOUT.marginX, DECK_LAYOUT.bodyY, DECK_LAYOUT.contentWidth, DECK_LAYOUT.bodyHeight);
export const face = 'Microsoft YaHei';
export const monoFace = 'Consolas';

type TextStyle = { color?: string; bold?: boolean; mono?: boolean; align?: 'left' | 'right' | 'center' };
export type Sheet = {
  headers: string[];
  rows: StyledTableCellInput[][];
  rightAlignCols?: Set<number>;
  colRatios?: number[];
  note?: string;
};

export type TablePart = {
  kind: 'table';
  pos: Box;
  rows: StyledTableCellInput[][];
  right: boolean[];
  widths: number[];
  heights: number[];
  size: number;
};

type Content =
  | ({ kind: 'text'; text: string; pos: Box; size: number } & TextStyle)
  | { kind: 'rule'; color: string; pos: Box }
  | { kind: 'event'; color: string; pos: Box }
  | { kind: 'figure'; pos: Box; figure: ReportFigure; chart?: OfficeChart }
  | TablePart;

export type Page = {
  master: 'Cover' | 'Briefing' | 'Evidence' | 'Chapter';
  items: Content[];
  notes: string[];
  overflow: string[];
};

export function newPage(master: Page['master'], ...notes: string[]): Page {
  return { master, items: [], notes: notes.filter(Boolean), overflow: [] };
}

// Work in the same 1280 × 720 units as the preview. Measure actual glyphs,
// leaving room for Office's font substitutions and different kerning.
const widths = new Map<string, number>();
let context: CanvasRenderingContext2D | null | undefined;
function emWidth(char: string, mono: boolean): number {
  const key = (mono ? 'm' : 's') + char;
  const cached = widths.get(key);
  if (cached !== undefined) return cached;
  if (context === undefined) context = typeof document === 'undefined' ? null : document.createElement('canvas').getContext('2d');
  let width: number;
  if (context) {
    context.font = '100px "' + (mono ? monoFace : face) + '"';
    width = context.measureText(char).width / 100;
  } else {
    width = /[^\x00-\xff]/u.test(char) ? 1 : mono ? 0.6
      : /[ilI .,;!'|:]/.test(char) ? 0.32 : /[MW@%]/.test(char) ? 0.96 : /[A-Z]/.test(char) ? 0.72 : 0.6;
  }
  widths.set(key, width);
  return width;
}

export function measure(text: string, size: number, style: TextStyle = {}): number {
  let result = 0;
  for (const c of text) result += emWidth(c, !!style.mono);
  return result * size * (style.bold ? 1.1 : 1.06);
}

export function linesFor(text: string, width: number, size: number, style: TextStyle = {}): string[] {
  const result: string[] = [];
  for (const paragraph of text.replace(/\r\n?/g, '\n').split('\n')) {
    let line = '', used = 0;
    function flush() {
      result.push(line.trimEnd());
      line = '';
      used = 0;
    }
    for (const [word] of paragraph.matchAll(/[A-Za-z0-9_]+|\S|[ \t]+/gu)) {
      const len = measure(word, size, style);
      if (used && used + len > width) flush();
      if (len > width) {
        // No whitespace in many trace IDs. Break them without adding hyphens,
        // dropping bytes or splitting a surrogate pair.
        for (const char of word) {
          const step = measure(char, size, style);
          if (used && used + step > width) flush();
          used += step;
          line += char;
        }
      } else if (used || word.trim()) {
        used += len;
        line += word;
      }
    }
    if (line || !paragraph.trim()) flush();
  }
  return result;
}

export function text(page: Page, raw: string, pos: Box, size: number, style: TextStyle = {}, min = size, repeated = false) {
  if (!raw.trim()) return;
  let lines = linesFor(raw, pos.w, size, style);
  while (size > min && lines.length * size * 1.32 > pos.h) {
    size--;
    lines = linesFor(raw, pos.w, size, style);
  }
  const limit = Math.max(1, Math.floor(pos.h / (size * 1.32)));
  if (lines.length > limit) {
    if (!repeated) page.overflow.push(raw);
    lines = lines.slice(0, limit);
    const last = Array.from(lines[limit - 1]);
    while (last.length && measure(last.join('') + '…', size, style) > pos.w) last.pop();
    lines[limit - 1] = last.join('') + '…';
  }
  page.items.push({ kind: 'text', pos, text: lines.join('\n'), size, color: INK_100, ...style });
}

export function rule(page: Page, pos: Box, color: string) {
  page.items.push({ kind: 'rule', pos, color });
}

// Repeat the identifying column when a table is too wide. A very long heading
// is printed in full on a continuation, never allowed to swallow the data.
export function tableParts(data: Sheet, pos: Box, overflow: string[]): TablePart[] {
  const results: TablePart[] = [];
  const maxCols = Math.max(2, Math.floor(pos.w / 154));
  for (let start = 1; start < Math.max(2, data.headers.length); start += maxCols - 1) {
    const cols = [0, ...data.headers.map((_, i) => i).slice(start, start + maxCols - 1)];
    const size = cols.length > 5 || pos.w < 700 ? 16 : 18;
    const weights = cols.map(c => {
      if (data.colRatios) return data.colRatios[c];
      let longest = measure(data.headers[c], size, { bold: true });
      for (const row of data.rows) longest = Math.max(longest, measure(row[c].text, size, row[c]));
      return Math.min(460, Math.max(80, longest));
    });
    const sum = weights.reduce((s, w) => s + w, 0);
    const base = Math.min(90, pos.w / cols.length / 2);
    const widths = weights.map(w => base + (pos.w - base * cols.length) * w / sum);
    const header = cols.map((c, j) => {
      const label = data.headers[c];
      const lines = linesFor(label, widths[j] - 26, size, { bold: true });
      if (lines.length > 3) overflow.push('#' + (c + 1) + '  ' + label);
      return { text: lines.length > 3 ? '#' + (c + 1) : lines.join('\n'), bold: true };
    });
    const lineHeight = Math.ceil(size * 1.58);
    const headH = 20 + lineHeight * Math.max(...header.map(cell => cell.text.split('\n').length));
    const maxLines = Math.max(1, Math.floor((pos.h - headH - 18) / lineHeight));
    const right = cols.map(c => data.rightAlignCols?.has(c) ?? false);
    let part: TablePart | undefined;
    for (const row of data.rows) {
      const cells = cols.map((c, j) => linesFor(row[c].text, widths[j] - 26, size, row[c]));
      const count = Math.max(1, ...cells.map(lines => lines.length));
      for (let from = 0; from < count; from += maxLines) {
        const repeat = from > 0 && cells[0].length <= maxLines;
        const rowH = 18 + Math.max(repeat ? cells[0].length : 1, Math.min(maxLines, count - from)) * lineHeight;
        if (!part || part.pos.h + rowH > pos.h) {
          part = { kind: 'table', pos: { ...pos, h: headH }, size, rows: [header], widths, heights: [headH], right };
          results.push(part);
        }
        part.rows.push(cols.map((c, j) => ({
          ...row[c],
          text: repeat && j === 0 ? cells[j].join('\n') : cells[j].slice(from, from + maxLines).join('\n'),
        })));
        part.heights.push(rowH);
        part.pos.h += rowH;
      }
    }
  }
  return results;
}

// Reject a broken layout before passing it to the Office writer. Rules are
// decoration, not content; no two content boxes may cover one another.
export function checkPages(pages: Page[]) {
  for (const [index, page] of pages.entries()) {
    const occupied: Box[] = [];
    const fail = (reason: string) => { throw new Error('PPTX ' + (index + 1) + ' / ' + reason); };
    if (page.overflow.length) fail('unplaced text');
    for (const item of page.items) {
      const { x, y, w, h } = item.pos;
      if (![x, y, w, h].every(Number.isFinite) || x < 0 || y < 0 || w <= 0 || h <= 0 ||
          x + w > DECK_LAYOUT.width + 0.01 || y + h > DECK_LAYOUT.height + 0.01) fail('outside canvas');
      if (item.kind === 'rule') continue;
      if (occupied.some(b => x < b.x + b.w - 0.01 && x + w > b.x + 0.01 && y < b.y + b.h - 0.01 && y + h > b.y + 0.01)) fail('overlap');
      occupied.push(item.pos);
      if (item.kind === 'text' && item.text.split('\n').some(line => measure(line, item.size, item) > w + 1)) fail('text overflow');
      if (item.kind === 'table' && (item.rows.some(row => row.length !== item.widths.length) ||
          item.rows.length !== item.heights.length || Math.abs(item.heights.reduce((a, b) => a + b, 0) - h) > 0.1)) fail('table geometry');
    }
    if (!occupied.length) fail('empty slide');
  }
}
