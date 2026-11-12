import { useMemo, type ReactNode } from 'react';
import { useMe, useSystemInfo } from '../../lib/session';
import { docTypeLabel, type DocType, type Highlights } from './api';

const markClass = 'rounded-[3px] bg-mark px-0.5 text-white';

/** A search hit inside text. */
export function Mark({ children }: { children?: ReactNode }) {
  return <mark className={markClass}>{children}</mark>;
}

/**
 * Text with the given ranges marked. Ranges count Unicode code points, so the text is cut
 * with Array.from, never with string.slice (which counts UTF-16 units).
 */
export function Highlighted({ text, ranges }: { text: string; ranges: Highlights }) {
  const chars = Array.from(text);
  const nodes: ReactNode[] = [];
  let cursor = 0;
  for (const [rawStart, rawEnd] of [...ranges].sort((a, b) => a[0] - b[0])) {
    const start = Math.max(rawStart, cursor);
    const end = Math.min(rawEnd, chars.length);
    if (end <= start) continue;
    if (start > cursor) nodes.push(chars.slice(cursor, start).join(''));
    nodes.push(<Mark key={start}>{chars.slice(start, end).join('')}</Mark>);
    cursor = end;
  }
  if (cursor < chars.length) nodes.push(chars.slice(cursor).join(''));
  return <>{nodes}</>;
}

/** A case-insensitive pattern matching any of the search terms, or null when there are none. */
export function termPattern(terms: string[]): RegExp | null {
  const parts = terms.filter(term => term !== '').sort((a, b) => b.length - a.length).map(term => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return parts.length > 0 ? new RegExp(parts.join('|'), 'giu') : null;
}

/** Cuts text into pieces, flagging the ones that match the pattern. */
export function splitByPattern(text: string, pattern: RegExp): { text: string; hit: boolean }[] {
  const pieces: { text: string; hit: boolean }[] = [];
  let cursor = 0;
  for (const match of text.matchAll(pattern)) {
    if (match[0] === '') continue;
    if (match.index > cursor) pieces.push({ text: text.slice(cursor, match.index), hit: false });
    pieces.push({ text: match[0], hit: true });
    cursor = match.index + match[0].length;
  }
  if (cursor < text.length) pieces.push({ text: text.slice(cursor), hit: false });
  return pieces;
}

/** Plain text with every match of the search terms marked. */
export function TermHighlighted({ text, terms }: { text: string; terms: string[] }) {
  const pattern = useMemo(() => termPattern(terms), [terms]);
  if (!pattern) return <>{text}</>;
  return <>{splitByPattern(text, pattern).map((piece, index) => (piece.hit ? <Mark key={index}>{piece.text}</Mark> : piece.text))}</>;
}

const formatters = new Map<string, Intl.DateTimeFormat>();

function formatterFor(timeZone: string | undefined): Intl.DateTimeFormat {
  const key = timeZone ?? '';
  let formatter = formatters.get(key);
  if (!formatter) {
    const options: Intl.DateTimeFormatOptions = { year: 'numeric', month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' };
    try {
      formatter = new Intl.DateTimeFormat('en-GB', { ...options, timeZone });
    } catch {
      formatter = new Intl.DateTimeFormat('en-GB', options);
    }
    formatters.set(key, formatter);
  }
  return formatter;
}

function zonedParts(date: Date, timeZone: string | undefined): Record<string, string> {
  return Object.fromEntries(formatterFor(timeZone).formatToParts(date).map(part => [part.type, part.value]));
}

/** "10 月 20 日", with the year ("2025 年 3 月 18 日") when it is not this year, in the site's time zone. */
function formatDay(iso: string, timeZone: string | undefined, withTime: boolean): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '—';
  const parts = zonedParts(date, timeZone);
  const year = parts.year === zonedParts(new Date(), timeZone).year ? '' : `${parts.year} 年 `;
  const day = `${year}${Number(parts.month)} 月 ${Number(parts.day)} 日`;
  return withTime ? `${day} ${parts.hour}:${parts.minute}` : day;
}

/** Date formatters bound to the site's time zone. */
export function useDateFormat() {
  const timeZone = useSystemInfo().data?.site.timezone;
  return useMemo(
    () => ({
      day: (iso: string) => formatDay(iso, timeZone, false),
      dateTime: (iso: string) => formatDay(iso, timeZone, true),
    }),
    [timeZone],
  );
}

/** What the signed-in user may do with documents. */
export function useKnowledgeAccess() {
  const role = useMe().data?.role;
  return { canImport: role === 'operator' || role === 'admin', canDelete: role === 'admin' };
}

/** The small label for a document type. `strong` is for the selected row of a result list. */
export function TypeBadge({ type, strong = false }: { type: DocType; strong?: boolean }) {
  return <span className={`shrink-0 rounded px-1.5 text-xs font-semibold ${strong ? 'bg-accent-soft text-accent-fg' : 'bg-panel-2 text-muted'}`}>{docTypeLabel[type]}</span>;
}

/** Class names for a link that looks like a secondary button (`<Link>` or `<a>`). */
export const actionLink = 'inline-flex h-8 shrink-0 items-center rounded-lg border border-line-strong px-3 text-[13px] font-medium text-fg hover:bg-panel-2';
