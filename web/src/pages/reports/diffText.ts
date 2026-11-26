export type TextDiffKind = 'equal' | 'removed' | 'added';

export interface SentenceDiffSegment {
  kind: TextDiffKind;
  text: string;
}

export interface PointDiffItem {
  kind: 'equal' | 'added' | 'removed' | 'changed';
  beforeText?: string;
  afterText?: string;
  segments?: SentenceDiffSegment[];
}

const MAX_LCS_SENTENCES = 300;
const MAX_SIMILARITY_DP_CELLS = 2500;
const PAIR_SIMILARITY_THRESHOLD = 0.4;
const SIMILARITY_TOKEN_RE = /[a-z0-9]+|[\u4e00-\u9fff\u3400-\u4dbf\uf900-\ufaff]|[\p{L}\p{N}]+/giu;
const CJK_SENTENCE_END = new Set(['。', '！', '？', '；']);
const ASCII_SENTENCE_END = new Set(['.', '!', '?', ';']);
const TRAILING_CLOSERS = new Set(['"', "'", '”', '’', '」', '』', '）', '】', ')', ']']);

function isAsciiBoundary(text: string, idx: number): boolean {
  const ch = text[idx];
  const prev = idx > 0 ? text[idx - 1] : '';
  const next = idx + 1 < text.length ? text[idx + 1] : '';

  // Keep decimals, version numbers, and IPv4 segments intact (e.g. 7.8, v2.3.1, 10.0.0.1).
  if (ch === '.' && /\d/.test(prev) && /\d/.test(next)) {
    return false;
  }

  let cursor = idx + 1;
  while (cursor < text.length && TRAILING_CLOSERS.has(text[cursor])) {
    cursor += 1;
  }
  return cursor >= text.length || /\s/.test(text[cursor]);
}

function splitSingleParagraph(paragraph: string): string[] {
  const out: string[] = [];
  let start = 0;
  let i = 0;

  while (i < paragraph.length) {
    const ch = paragraph[i];
    const isCjkEnd = CJK_SENTENCE_END.has(ch);
    const isAsciiEnd = ASCII_SENTENCE_END.has(ch) && isAsciiBoundary(paragraph, i);

    if (!isCjkEnd && !isAsciiEnd) {
      i += 1;
      continue;
    }

    let end = i + 1;
    while (end < paragraph.length && TRAILING_CLOSERS.has(paragraph[end])) {
      end += 1;
    }
    while (end < paragraph.length && paragraph[end] === ' ') {
      end += 1;
    }

    const piece = paragraph.slice(start, end);
    if (piece.trim().length > 0) {
      out.push(piece);
    }
    start = end;
    i = end;
  }

  if (start < paragraph.length) {
    const tail = paragraph.slice(start);
    if (tail.trim().length > 0) {
      out.push(tail);
    }
  }
  return out;
}

/**
 * Splits prose into sentence chunks while preserving trailing punctuation and spacing
 * and keeping decimals, versions, and dotted identifiers intact.
 */
export function splitIntoSentences(text: string): string[] {
  if (!text || !text.trim()) return [];
  const paragraphs = text.split(/\r?\n+/);
  const result: string[] = [];
  for (const para of paragraphs) {
    if (!para.trim()) continue;
    result.push(...splitSingleParagraph(para));
  }
  return result;
}

function computeLcsMatches<T>(
  left: readonly T[],
  right: readonly T[],
  keyOf: (item: T) => string,
): Array<[number, number]> {
  const m = left.length;
  const n = right.length;
  const cols = n + 1;
  const dp = new Int32Array((m + 1) * cols);

  for (let i = m - 1; i >= 0; i -= 1) {
    const ki = keyOf(left[i]);
    const rowOffset = i * cols;
    const nextRowOffset = (i + 1) * cols;
    for (let j = n - 1; j >= 0; j -= 1) {
      if (ki === keyOf(right[j])) {
        dp[rowOffset + j] = dp[nextRowOffset + j + 1] + 1;
      } else {
        const down = dp[nextRowOffset + j];
        const rightVal = dp[rowOffset + j + 1];
        dp[rowOffset + j] = down >= rightVal ? down : rightVal;
      }
    }
  }

  const pairs: Array<[number, number]> = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (keyOf(left[i]) === keyOf(right[j])) {
      pairs.push([i, j]);
      i += 1;
      j += 1;
    } else if (dp[(i + 1) * cols + j] >= dp[i * cols + (j + 1)]) {
      i += 1;
    } else {
      j += 1;
    }
  }
  return pairs;
}

/** Computes a sentence-level diff between two text strings. */
export function diffSentences(before: string, after: string): SentenceDiffSegment[] {
  const bTrim = before.trim();
  const aTrim = after.trim();
  if (!bTrim && !aTrim) return [];
  if (!bTrim) {
    return splitIntoSentences(after).map(text => ({ kind: 'added', text }));
  }
  if (!aTrim) {
    return splitIntoSentences(before).map(text => ({ kind: 'removed', text }));
  }
  if (bTrim === aTrim) {
    return [{ kind: 'equal', text: after }];
  }

  const left = splitIntoSentences(before);
  const right = splitIntoSentences(after);
  if (left.length === 0 && right.length === 0) return [];
  if (left.length > MAX_LCS_SENTENCES || right.length > MAX_LCS_SENTENCES) {
    return [
      { kind: 'removed', text: before },
      { kind: 'added', text: after },
    ];
  }

  const matches = computeLcsMatches(left, right, s => s.trim());
  const segments: SentenceDiffSegment[] = [];
  let bi = 0;
  let ai = 0;

  for (const [mi, mj] of matches) {
    while (bi < mi) {
      segments.push({ kind: 'removed', text: left[bi] });
      bi += 1;
    }
    while (ai < mj) {
      segments.push({ kind: 'added', text: right[ai] });
      ai += 1;
    }
    segments.push({ kind: 'equal', text: right[mj] });
    bi = mi + 1;
    ai = mj + 1;
  }

  while (bi < left.length) {
    segments.push({ kind: 'removed', text: left[bi] });
    bi += 1;
  }
  while (ai < right.length) {
    segments.push({ kind: 'added', text: right[ai] });
    ai += 1;
  }

  return segments;
}

function tokenizeForSimilarity(text: string): string[] {
  return text.toLowerCase().match(SIMILARITY_TOKEN_RE) ?? [];
}

function textSimilarity(leftText: string, rightText: string): number {
  const leftTokens = tokenizeForSimilarity(leftText);
  const rightTokens = tokenizeForSimilarity(rightText);
  if (leftTokens.length === 0 || rightTokens.length === 0) return 0;

  const counts = new Map<string, number>();
  for (const token of leftTokens) {
    counts.set(token, (counts.get(token) ?? 0) + 1);
  }
  let overlap = 0;
  for (const token of rightTokens) {
    const remaining = counts.get(token) ?? 0;
    if (remaining > 0) {
      overlap += 1;
      counts.set(token, remaining - 1);
    }
  }
  return (2 * overlap) / (leftTokens.length + rightTokens.length);
}

function hasSharedSentence(leftText: string, rightText: string): boolean {
  const leftSentences = splitIntoSentences(leftText).map(s => s.trim()).filter(Boolean);
  if (leftSentences.length === 0) return false;
  const rightSet = new Set(splitIntoSentences(rightText).map(s => s.trim()).filter(Boolean));
  return leftSentences.some(s => rightSet.has(s));
}

function pairScore(leftText: string, rightText: string): number {
  const sim = textSimilarity(leftText, rightText);
  if (sim >= PAIR_SIMILARITY_THRESHOLD) return sim;
  if (hasSharedSentence(leftText, rightText)) {
    return PAIR_SIMILARITY_THRESHOLD + sim * 0.5;
  }
  return 0;
}

/** Finds order-preserving similar pairs inside an unmatched LCS gap. */
function alignSimilarGap(
  left: readonly string[],
  right: readonly string[],
  bStart: number,
  bEnd: number,
  aStart: number,
  aEnd: number,
): Array<[number, number]> {
  const m = bEnd - bStart;
  const n = aEnd - aStart;
  if (m <= 0 || n <= 0) return [];

  if (m * n > MAX_SIMILARITY_DP_CELLS) {
    const pairs: Array<[number, number]> = [];
    const limit = Math.min(m, n);
    for (let k = 0; k < limit; k += 1) {
      if (pairScore(left[bStart + k], right[aStart + k]) >= PAIR_SIMILARITY_THRESHOLD) {
        pairs.push([bStart + k, aStart + k]);
      }
    }
    return pairs;
  }

  const cols = n + 1;
  const dp = new Float64Array((m + 1) * cols);
  const scores = new Float64Array(m * n);
  for (let i = 0; i < m; i += 1) {
    for (let j = 0; j < n; j += 1) {
      scores[i * n + j] = pairScore(left[bStart + i], right[aStart + j]);
    }
  }

  for (let i = m - 1; i >= 0; i -= 1) {
    for (let j = n - 1; j >= 0; j -= 1) {
      const skipLeft = dp[(i + 1) * cols + j];
      const skipRight = dp[i * cols + (j + 1)];
      let best = skipLeft >= skipRight ? skipLeft : skipRight;
      const score = scores[i * n + j];
      if (score > 0) {
        const take = score + dp[(i + 1) * cols + (j + 1)];
        if (take > best) best = take;
      }
      dp[i * cols + j] = best;
    }
  }

  const pairs: Array<[number, number]> = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    const score = scores[i * n + j];
    if (score > 0 && Math.abs(dp[i * cols + j] - (score + dp[(i + 1) * cols + (j + 1)])) < 1e-9) {
      pairs.push([bStart + i, aStart + j]);
      i += 1;
      j += 1;
    } else if (dp[(i + 1) * cols + j] >= dp[i * cols + (j + 1)]) {
      i += 1;
    } else {
      j += 1;
    }
  }
  return pairs;
}

/**
 * Aligns paragraphs by LCS and runs sentence-level diff on paired modified paragraphs,
 * so changing one sentence in a multi-paragraph block highlights only that sentence.
 */
export function diffParagraphs(before: string, after: string): SentenceDiffSegment[][] {
  const left = before.split(/\r?\n+/).filter(p => p.trim().length > 0);
  const right = after.split(/\r?\n+/).filter(p => p.trim().length > 0);
  if (left.length === 0 && right.length === 0) return [];
  if (left.length > MAX_LCS_SENTENCES || right.length > MAX_LCS_SENTENCES) {
    return [diffSentences(before, after)];
  }

  const matches = computeLcsMatches(left, right, p => p.trim());
  const paragraphs: SentenceDiffSegment[][] = [];

  const flushGap = (bStart: number, bEnd: number, aStart: number, aEnd: number) => {
    const similarPairs = alignSimilarGap(left, right, bStart, bEnd, aStart, aEnd);
    let pBi = bStart;
    let pAi = aStart;
    for (const [mi, mj] of similarPairs) {
      while (pBi < mi) {
        paragraphs.push([{ kind: 'removed', text: left[pBi] }]);
        pBi += 1;
      }
      while (pAi < mj) {
        paragraphs.push([{ kind: 'added', text: right[pAi] }]);
        pAi += 1;
      }
      const segs = diffSentences(left[mi], right[mj]);
      if (segs.length > 0) paragraphs.push(segs);
      pBi = mi + 1;
      pAi = mj + 1;
    }
    while (pBi < bEnd) {
      paragraphs.push([{ kind: 'removed', text: left[pBi] }]);
      pBi += 1;
    }
    while (pAi < aEnd) {
      paragraphs.push([{ kind: 'added', text: right[pAi] }]);
      pAi += 1;
    }
  };

  let bi = 0;
  let ai = 0;
  for (const [mi, mj] of matches) {
    flushGap(bi, mi, ai, mj);
    paragraphs.push([{ kind: 'equal', text: right[mj] }]);
    bi = mi + 1;
    ai = mj + 1;
  }
  flushGap(bi, left.length, ai, right.length);
  return paragraphs;
}

/** Aligns bullet lists and computes sentence-level diffs for paired modified items. */
export function diffPointList(
  beforePoints: string[] | undefined,
  afterPoints: string[] | undefined,
): PointDiffItem[] {
  const left = (beforePoints ?? []).filter(p => p.trim().length > 0);
  const right = (afterPoints ?? []).filter(p => p.trim().length > 0);
  if (left.length === 0 && right.length === 0) return [];

  const matches =
    left.length > MAX_LCS_SENTENCES || right.length > MAX_LCS_SENTENCES
      ? []
      : computeLcsMatches(left, right, p => p.trim());

  const items: PointDiffItem[] = [];
  const flushGap = (bStart: number, bEnd: number, aStart: number, aEnd: number) => {
    const similarPairs = alignSimilarGap(left, right, bStart, bEnd, aStart, aEnd);
    let pBi = bStart;
    let pAi = aStart;
    for (const [mi, mj] of similarPairs) {
      while (pBi < mi) {
        items.push({ kind: 'removed', beforeText: left[pBi] });
        pBi += 1;
      }
      while (pAi < mj) {
        items.push({ kind: 'added', afterText: right[pAi] });
        pAi += 1;
      }
      const beforeText = left[mi];
      const afterText = right[mj];
      items.push({
        kind: 'changed',
        beforeText,
        afterText,
        segments: diffSentences(beforeText, afterText),
      });
      pBi = mi + 1;
      pAi = mj + 1;
    }
    while (pBi < bEnd) {
      items.push({ kind: 'removed', beforeText: left[pBi] });
      pBi += 1;
    }
    while (pAi < aEnd) {
      items.push({ kind: 'added', afterText: right[pAi] });
      pAi += 1;
    }
  };

  let bi = 0;
  let ai = 0;
  for (const [mi, mj] of matches) {
    flushGap(bi, mi, ai, mj);
    items.push({ kind: 'equal', beforeText: left[mi], afterText: right[mj] });
    bi = mi + 1;
    ai = mj + 1;
  }
  flushGap(bi, left.length, ai, right.length);
  return items;
}

export function hasSentenceChanges(segments: SentenceDiffSegment[]): boolean {
  return segments.some(s => s.kind !== 'equal');
}
