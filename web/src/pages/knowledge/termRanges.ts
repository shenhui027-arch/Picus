/**
 * Finds the search terms in a text, by the same rules as the server's index: text is folded
 * (full-width ASCII to half-width, lower case) without changing its length, CJK terms match
 * anywhere, and other terms only match at the start of a word, including camelCase words.
 */

const cjk = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u;
const alnum = /[\p{L}\p{N}]/u;
const lower = /\p{Ll}/u;
const upper = /\p{Lu}/u;

/** Folds each UTF-16 unit to one unit, so offsets in the result are offsets in the original. */
function fold(text: string): string {
  let out = '';
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    const char = code >= 0xff01 && code <= 0xff5e ? String.fromCharCode(code - 0xfee0) : text[i];
    if (code === 0x3000) out += ' ';
    else {
      const folded = char.toLowerCase();
      out += folded.length === 1 ? folded : char;
    }
  }
  return out;
}

/** The character that ends right before offset `at`, whole even when it is a surrogate pair. */
function charBefore(text: string, at: number): string {
  const code = text.charCodeAt(at - 1);
  return code >= 0xdc00 && code <= 0xdfff && at >= 2 ? text.slice(at - 2, at) : text[at - 1];
}

function charAt(text: string, at: number): string {
  const point = text.codePointAt(at);
  return point === undefined ? '' : String.fromCodePoint(point);
}

function isWordChar(char: string): boolean {
  return alnum.test(char) && !cjk.test(char);
}

function startsWord(text: string, at: number): boolean {
  if (at === 0) return true;
  const previous = charBefore(text, at);
  if (!isWordChar(previous)) return true;
  const current = charAt(text, at);
  if (lower.test(previous) && upper.test(current)) return true;
  if (upper.test(previous) && upper.test(current)) {
    const next = charAt(text, at + current.length);
    return next !== '' && lower.test(next);
  }
  return false;
}

/** Half-open [start, end) UTF-16 ranges of `text` that match any of `terms` (already folded), merged. */
export function findTermRanges(text: string, terms: string[]): [number, number][] {
  const folded = fold(text);
  const ranges: [number, number][] = [];
  for (const term of terms) {
    if (term === '') continue;
    const anywhere = cjk.test(term);
    for (let at = folded.indexOf(term); at !== -1; at = folded.indexOf(term, at + 1)) {
      if (anywhere || startsWord(text, at)) ranges.push([at, at + term.length]);
    }
  }
  ranges.sort((a, b) => a[0] - b[0]);
  const merged: [number, number][] = [];
  for (const range of ranges) {
    const last = merged[merged.length - 1];
    if (last && range[0] <= last[1]) last[1] = Math.max(last[1], range[1]);
    else merged.push([range[0], range[1]]);
  }
  return merged;
}

/** Cuts text into pieces, flagging the ones that match a term. */
export function splitByTerms(text: string, terms: string[]): { text: string; hit: boolean }[] {
  const pieces: { text: string; hit: boolean }[] = [];
  let cursor = 0;
  for (const [start, end] of findTermRanges(text, terms)) {
    if (start > cursor) pieces.push({ text: text.slice(cursor, start), hit: false });
    pieces.push({ text: text.slice(start, end), hit: true });
    cursor = end;
  }
  if (cursor < text.length) pieces.push({ text: text.slice(cursor), hit: false });
  return pieces;
}
