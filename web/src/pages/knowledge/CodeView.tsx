import { useEffect, useMemo, useRef, type MouseEvent, type RefObject } from 'react';
import { TermHighlighted } from './common';

/** Lines are a fixed height, so a line's offset is arithmetic and blocks off screen can skip layout. */
const lineHeight = 20;
/** Lines per block; a block off screen is not laid out or painted (`content-visibility: auto`). */
const blockSize = 200;
/** Lines kept above the marked range when it is scrolled into view. */
const context = 3;

export interface LineRange {
  start: number;
  end: number;
}

/** The identifier under a click, or null when the click was not on one (or ended a selection). */
function wordAt(event: MouseEvent): string | null {
  if (!window.getSelection()?.isCollapsed) return null;
  const doc = document as Document & { caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null };
  const caret = doc.caretPositionFromPoint?.(event.clientX, event.clientY);
  const range = caret ? null : document.caretRangeFromPoint?.(event.clientX, event.clientY);
  const node = caret?.offsetNode ?? range?.startContainer;
  const offset = caret?.offset ?? range?.startOffset ?? 0;
  if (!node || node.nodeType !== Node.TEXT_NODE) return null;
  const text = node.textContent ?? '';
  let start = offset;
  let end = offset;
  while (start > 0 && /[\w$]/.test(text[start - 1])) start--;
  while (end < text.length && /[\w$]/.test(text[end])) end++;
  const word = text.slice(start, end);
  return /^[A-Za-z_$][\w$]+$/.test(word) ? word : null;
}

/** `10-48` or `10` from a URL, as a range of lines; null when it is not one. */
export function parseLines(value: string | null): LineRange | null {
  const match = value ? /^(\d+)(?:-(\d+))?$/.exec(value) : null;
  if (!match) return null;
  const start = Number(match[1]);
  const end = match[2] ? Number(match[2]) : start;
  return start >= 1 && end >= start ? { start, end } : null;
}

/**
 * A source file with line numbers. `lines` is marked as a band and scrolled into view with a few
 * lines above it, inside `scroller` when given (a scrolling panel), otherwise in whatever scrolls
 * the page. Matches of `terms` are marked. `onWord` gets the identifier a click lands on.
 */
export function CodeView({ body, lines, terms = [], scroller, onWord }: { body: string; lines?: LineRange | null; terms?: string[]; scroller?: RefObject<HTMLElement | null>; onWord?: (word: string) => void }) {
  const anchor = useRef<HTMLDivElement>(null);
  const rows = useMemo(() => {
    const all = body.split(/\r?\n/);
    if (all.length > 1 && all[all.length - 1] === '') all.pop();
    return all;
  }, [body]);
  const start = lines?.start ?? 0;
  const end = lines?.end ?? 0;
  const gutter = `${String(rows.length).length + 2}ch`;
  const termsKey = terms.join('\n');

  const blocks = useMemo(() => {
    const words = termsKey === '' ? [] : termsKey.split('\n');
    const out = [];
    for (let first = 0; first < rows.length; first += blockSize) {
      const slice = rows.slice(first, first + blockSize);
      out.push(
        <div key={first} style={{ contentVisibility: 'auto', containIntrinsicBlockSize: `auto ${slice.length * lineHeight}px` }}>
          {slice.map((text, index) => {
            const number = first + index + 1;
            const marked = number >= start && number <= end;
            return (
              <div key={number} className={`flex h-5 ${marked ? 'bg-accent-soft' : ''}`}>
                <span
                  aria-hidden
                  style={{ width: gutter }}
                  className={`sticky left-0 shrink-0 select-none border-r border-line pr-3 text-right tabular-nums ${marked ? 'bg-accent-soft text-accent-fg' : 'bg-code-bg text-dim'}`}
                >
                  {number}
                </span>
                <span className="whitespace-pre pl-3 pr-4">{words.length > 0 ? <TermHighlighted text={text} terms={words} /> : text}</span>
              </div>
            );
          })}
        </div>,
      );
    }
    return out;
  }, [rows, start, end, termsKey, gutter]);

  useEffect(() => {
    if (!anchor.current) return;
    const target = anchor.current;
    const panel = scroller?.current;
    // A range near the top is in view with the page header, unless the file was scrolled past its top.
    if (start <= context + 1 && target.getBoundingClientRect().top >= (panel?.getBoundingClientRect().top ?? 0)) return;
    if (panel) panel.scrollTop = target.getBoundingClientRect().top - panel.getBoundingClientRect().top + panel.scrollTop;
    else target.scrollIntoView({ block: 'start' });
  }, [body, start, scroller]);

  return (
    <div
      className="overflow-x-auto rounded-lg border border-line bg-code-bg font-mono text-xs leading-5 text-code-fg [&_mark]:rounded-none [&_mark]:px-0"
      onClick={
        onWord &&
        (event => {
          const word = wordAt(event);
          if (word) onWord(word);
        })
      }
    >
      <div className="relative w-max min-w-full py-1.5">
        {start > 0 && <div ref={anchor} aria-hidden className="pointer-events-none absolute left-0 h-0 w-0 scroll-mt-2" style={{ top: Math.max(start - 1 - context, 0) * lineHeight }} />}
        {blocks}
      </div>
    </div>
  );
}
