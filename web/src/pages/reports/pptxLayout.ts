import type { Master } from './deckTemplates';
import type { DeckPage } from './reportDeck';
import { DECK_LAYOUT } from './layoutTokens';
import type { OfficeChart } from './exportPlan';
import type { ReportFigure } from './reportDoc';
import { INK_100, type StyledTableCellInput } from './wordStyles';

export type Box = { x: number; y: number; w: number; h: number };
export const box = (x: number, y: number, w: number, h: number): Box => ({ x, y, w, h });
export const field = box(DECK_LAYOUT.marginX, DECK_LAYOUT.bodyY, DECK_LAYOUT.contentWidth, DECK_LAYOUT.bodyHeight);
export const face = 'Microsoft YaHei';
export const monoFace = 'Consolas';

export type TextStyle = { role?: 'kpi' | 'conclusion' | 'source' | 'bottom-strip' | 'footer' | 'title' | 'heading' | 'counter'; color?: string; bold?: boolean; mono?: boolean; align?: 'left' | 'right' | 'center' };
export type Sheet = {
  headers: string[];
  rows: StyledTableCellInput[][];
  rightAlignCols?: Set<number>;
  colRatios?: number[];
  note?: string;
  dense?: boolean;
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

export type Content =
  | ({ kind: 'text'; text: string; pos: Box; size: number } & TextStyle)
  | { kind: 'rule'; color: string; pos: Box }
  | { kind: 'event'; color: string; pos: Box }
  | { kind: 'figure'; pos: Box; figure: ReportFigure; chart?: OfficeChart; renderKey?: string }
  | TablePart;

export type Page = {
  master: Master;
  kind: DeckPage['kind'];
  layout?: 'pair' | 'split' | 'full' | 'bottom-strip' | 'timeline-h' | 'timeline-v' | 'statement' | 'metrics' | 'comparison' | 'notes';
  title?: string;
  appendices?: string[];
  items: Content[];
  notes: string[];
  overflow: string[];
};

export function newPage(master: Page['master'], ...notes: string[]): Page {
  return { master, kind: master === 'Evidence' ? 'appendix' : 'table', title: notes[0], items: [], notes: notes.filter(Boolean), overflow: [] };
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
    for (const [word] of paragraph.matchAll(/\([A-Za-z_]+(?:\/[A-Za-z0-9_+-]+)+\)|(?:[A-Za-z0-9_]+(?:[./:+-][A-Za-z0-9_]+)*[%‰]?)|[^\s]\p{M}*|[ \t]+/gu)) {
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
  // Balance two-line headlines. Keep technical labels intact and avoid
  // starting a final line with one isolated character or punctuation mark.
  if ((style.role === 'title' || style.role === 'conclusion') && lines.length === 2 && limit >= 2 &&
      !raw.includes('\n') && measure(lines[1], size, style) < pos.w * .51) {
    const target = measure(raw, size, style) / 2;
    for (let w = target; w < pos.w; w += size / 2) {
      const pair = linesFor(raw, w, size, style);
      if (pair.length !== 2 || /^[，。、；：,.:;!?）)\]]/.test(pair[1])) continue;
      if (/[A-Za-z0-9_-]$/.test(pair[0]) && /^[A-Za-z0-9_-]/.test(pair[1]) && !raw.includes(pair[0] + ' ')) continue;
      lines = pair;
      break;
    }
  }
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
  if (!data.headers.length || !data.rows.length) return results;
  const maxCols = Math.max(2, Math.floor(pos.w / 154));
  for (let start = 1; start < Math.max(2, data.headers.length); start += maxCols - 1) {
    const partStart = results.length;
    const cols = [0, ...data.headers.map((_, i) => i).slice(start, start + maxCols - 1)];
    const size = data.dense || cols.length > 5 || pos.w < 700 ? 16 : 18;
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
      const chunks = Math.ceil(count / maxLines);
      const linesPerChunk = Math.ceil(count / chunks);
      for (let from = 0; from < count; from += linesPerChunk) {
        const repeat = from > 0 && cells[0].length <= maxLines;
        const rowH = 18 + Math.max(repeat ? cells[0].length : 1, Math.min(linesPerChunk, count - from)) * lineHeight;
        if (!part || part.pos.h + rowH > pos.h) {
          part = { kind: 'table', pos: { ...pos, h: headH }, size, rows: [header], widths, heights: [headH], right };
          results.push(part);
        }
        part.rows.push(cols.map((c, j) => ({
          ...row[c],
          text: repeat && j === 0 ? cells[j].join('\n') : cells[j].slice(from, from + linesPerChunk).join('\n'),
        })));
        part.heights.push(rowH);
        part.pos.h += rowH;
      }
    }
    // Avoid an orphan row or a lone identifier tail on the last slide.
    for (let i = results.length - 1; i > partStart; i--) {
      const prev = results[i - 1], last = results[i];
      while (prev.rows.length > 2 && last.rows.length + 1 < prev.rows.length) {
        const h = prev.heights.at(-1)!;
        if (last.pos.h + h > pos.h || Math.abs(prev.pos.h - last.pos.h - 2 * h) >= Math.abs(prev.pos.h - last.pos.h)) break;
        last.rows.splice(1, 0, prev.rows.pop()!);
        last.heights.splice(1, 0, prev.heights.pop()!);
        last.pos.h += h;
        prev.pos.h -= h;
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
