import type { Master } from './deckTemplates';
import type { DeckPage } from './reportDeck';
import { DECK_LAYOUT } from './layoutTokens';
import type { OfficeChart } from './exportPlan';
import type { ReportFigure } from './reportDoc';
import { INK_100, type StyledTableCellInput } from './wordStyles';
import { cellInset, pageEnds, tableGrid } from './deckTableLayout';

export type Box = { x: number; y: number; w: number; h: number };
export const box = (x: number, y: number, w: number, h: number): Box => ({ x, y, w, h });
export const field = box(DECK_LAYOUT.marginX, DECK_LAYOUT.bodyY, DECK_LAYOUT.contentWidth, DECK_LAYOUT.bodyHeight);
export const face = 'Microsoft YaHei';
export const monoFace = 'Consolas';

export type TextStyle = { role?: 'kpi' | 'conclusion' | 'source' | 'bottom-strip' | 'footer' | 'title' | 'heading' | 'counter' | 'heatmap'; color?: string; bold?: boolean; mono?: boolean; align?: 'left' | 'right' | 'center' };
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

// Cubic boundaries use relative coordinates inside the band. The two
// controls share the midpoint so both ends meet the node columns level.
export type FlowBand = { kind: 'band'; pos: Box; left: number; right: number; thickness: number; color: string };

export type Content =
  | FlowBand
  | ({ kind: 'text'; text: string; pos: Box; size: number } & TextStyle)
  | { kind: 'rule'; color: string; pos: Box; role?: 'heatmap' }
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
  directories?: { title: string; sheet: Sheet; source: string }[];
  drawings?: { first: number; end: number; pos: Box; key: string; caption: string }[];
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
      !raw.includes('\n')) {
    const target = measure(raw, size, style) / 2;
    // Prefer a clause boundary over a line break inside a CJK word. Do
    // not break decimal values or technical identifiers at punctuation.
    const clauses = Array.from(raw.matchAll(/[，。；！？]|[,.!?;](?=\s)/g), match => {
      const cut = match.index! + 1;
      return [raw.slice(0, cut).trimEnd(), raw.slice(cut).trimStart()];
    }).map(pair => ({ pair, widths: pair.map(line => measure(line, size, style)) }))
      .filter(({ widths }) => widths.every(w => w >= target * .55 && w <= pos.w))
      .sort((a, b) => Math.abs(a.widths[0] - target) - Math.abs(b.widths[0] - target));
    if (clauses.length) lines = clauses[0].pair;
    else if (measure(lines[1], size, style) < pos.w * .51) {
      for (let w = target; w < pos.w; w += size / 2) {
        const pair = linesFor(raw, w, size, style);
        if (pair.length !== 2 || /^[，。、；：,.:;!?）)\]]/.test(pair[1])) continue;
        if (/[A-Za-z0-9_-]$/.test(pair[0]) && /^[A-Za-z0-9_-]/.test(pair[1]) && !raw.includes(pair[0] + ' ')) continue;
        lines = pair;
        break;
      }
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

// Only use a complete sheet for measurement. A shorter preview owns all
// displayed values, styles and column labels, including continuation pages.
export function tableParts(data: Sheet, pos: Box, overflow: string[], reference?: Sheet): TablePart[] {
  if (!data.headers.length || !data.rows.length) return [];
  const basis = reference && reference.headers.length === data.headers.length &&
    reference.headers.every((label, i) => label === data.headers[i]) ? reference : data;
  const { size, groups } = tableGrid(basis, pos.w, measure);
  const lineHeight = Math.ceil(size * 1.58);
  const deferred = new Set<number>();
  const headers = groups.map(({ cols, widths }) => cols.map((c, j) => {
    const label = data.headers[c];
    const lines = linesFor(label, widths[j] - cellInset, size, { bold: true });
    if (lines.length <= 3) return { text: lines.join('\n'), bold: true };
    // A long heading is printed in full on a continuation, once per column.
    if (!deferred.has(c)) overflow.push('#' + (c + 1) + '  ' + label);
    deferred.add(c);
    return { text: '#' + (c + 1), bold: true };
  }));
  const headH = 20 + lineHeight * Math.max(...headers.flat().map(cell => cell.text.split('\n').length));
  const maxLines = Math.max(1, Math.floor((pos.h - headH - 18) / lineHeight));
  // Wrap once at the actual column widths. A long value in one horizontal
  // panel sets the same row boundary in the neighbouring panels too.
  const widthsByColumn: number[] = [];
  for (const { cols, widths } of groups) cols.forEach((c, j) => { widthsByColumn[c] = widths[j]; });
  const rows: Sheet['rows'] = [];
  const heights: number[] = [];
  const repeatedKeys = new Set<number>();
  const continuations = new Set<number>();
  for (const row of data.rows) {
    const cells = widthsByColumn.map((width, c) => linesFor(row[c].text, width - cellInset, size, row[c]));
    const count = Math.max(1, ...cells.map(cell => cell.length));
    const perChunk = Math.ceil(count / Math.ceil(count / maxLines));
    const repeatKey = cells[0].length <= maxLines;
    for (let from = 0; from < count; from += perChunk) {
      if (from > 0) {
        continuations.add(rows.length);
        if (repeatKey) repeatedKeys.add(rows.length);
      }
      const lines = cells.map((cell, c) => repeatKey && c === 0 ? cell : cell.slice(from, from + perChunk));
      heights.push(18 + Math.max(1, ...lines.map(chunk => chunk.length)) * lineHeight);
      rows.push(lines.map((chunk, c) => ({ ...row[c], text: chunk.join('\n') })));
    }
  }
  const results: TablePart[] = [];
  let start = 0;
  for (const end of pageEnds(heights, pos.h - headH)) {
    const h = headH + heights.slice(start, end).reduce((a, b) => a + b, 0);
    const portion = rows.slice(start, end);
    for (const [i, { cols, widths }] of groups.entries()) {
      // Do not emit a sheet containing only repeated keys if another panel
      // carries the continuation of a single unusually long cell.
      if (groups.length > 1 && portion.every((row, k) =>
        continuations.has(start + k) && (i > 0 || repeatedKeys.has(start + k) || !row[0].text) &&
        cols.slice(1).every(c => !row[c].text))) continue;
      results.push({
        kind: 'table', pos: { ...pos, h }, size, widths, heights: [headH, ...heights.slice(start, end)],
        right: cols.map(c => data.rightAlignCols?.has(c) ?? false),
        rows: [headers[i], ...portion.map(row => cols.map(c => row[c]))],
      });
    }
    start = end;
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
      if (item.kind === 'band') {
        const { left, right, thickness } = item;
        if (![left, right, thickness].every(Number.isFinite) || Math.min(left, right) < 0 ||
            thickness <= 0 || Math.max(left, right) + thickness > h + 0.01) fail('flow band geometry');
        continue;
      }
      if (item.kind === 'rule') continue;
      if (occupied.some(b => x < b.x + b.w - 0.01 && x + w > b.x + 0.01 && y < b.y + b.h - 0.01 && y + h > b.y + 0.01)) fail('overlap');
      occupied.push(item.pos);
      if (item.kind === 'text' && item.text.split('\n').some(line => measure(line, item.size, item) > w + 1)) fail('text overflow');
      if (item.kind === 'table' && (item.rows.some(row => row.length !== item.widths.length) ||
          item.rows.length !== item.heights.length ||
          [...item.widths, ...item.heights].some(n => !Number.isFinite(n) || n <= 0) ||
          Math.abs(item.widths.reduce((a, b) => a + b, 0) - w) > 0.01 ||
          Math.abs(item.heights.reduce((a, b) => a + b, 0) - h) > 0.01)) fail('table geometry');
    }
    if (!occupied.length) fail('empty slide');
  }
}
