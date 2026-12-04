import { useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { dayKey, formatDateTime } from '../../lib/format';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import { buttonClass, SkeletonRows, type Tone } from '../../ui';
import { type DocType, type Highlights, type IndexState, type KnowledgeDocument, type RepoStatus } from './api';
import { splitByTerms } from './termRanges';

const markClass = 'rounded-[3px] bg-mark px-0.5 text-fg';

export const indexTone: Record<IndexState, Tone> = { off: 'neutral', unavailable: 'bad', building: 'info', partial: 'warn', ready: 'ok' };
export const repoTone: Record<RepoStatus, Tone> = { pending: 'neutral', syncing: 'info', ok: 'ok', partial: 'warn', failed: 'bad' };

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

/** Plain text with every match of the search terms marked. */
export function TermHighlighted({ text, terms }: { text: string; terms: string[] }) {
  return <>{splitByTerms(text, terms).map((piece, index) => (piece.hit ? <Mark key={index}>{piece.text}</Mark> : piece.text))}</>;
}

/** Date formatters bound to the site's time zone and the chosen language. */
export function useDateFormat() {
  const siteZone = useTimezone();
  return useMemo(() => {
    const timeZone = siteZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
    return {
      // The year is left out for dates in the current year, to keep list rows short.
      day: (iso: string) => {
        const thisYear = formatDateTime(Date.now(), timeZone, { year: 'numeric' });
        const sameYear = formatDateTime(iso, timeZone, { year: 'numeric' }) === thisYear;
        return formatDateTime(iso, timeZone, { month: 'short', day: 'numeric', year: sameYear ? undefined : 'numeric' });
      },
      dateTime: (iso: string) => formatDateTime(iso, timeZone, { dateStyle: 'medium', timeStyle: 'short' }),
      // A calendar day (YYYY-MM-DD) names no moment, so no time zone may move it.
      calendarDay: (ymd: string) => formatDateTime(`${ymd}T00:00:00Z`, 'UTC', { dateStyle: 'medium' }),
      today: () => dayKey(Date.now(), timeZone),
    };
  }, [siteZone]);
}

/** Whether a document is due for review; release notes follow their source and never are. */
export const needsReview = (doc: Pick<KnowledgeDocument, 'needs_review' | 'repo_id'>) => doc.needs_review && doc.repo_id == null;

/** What the signed-in user may do with documents. */
export function useKnowledgeAccess() {
  const operator = useCanOperate();
  const isAdmin = useIsAdmin();
  return { canImport: operator, canEdit: operator, canDelete: isAdmin, canManageRepos: isAdmin };
}

/**
 * Why a repository could not be reached or synced: the reason code in words, then the server's
 * own wording (`detail`, may be empty) in small mono type. Codes come with or without the
 * `knowledge.` prefix.
 */
export function RepoReason({ code, detail, className = '' }: { code: string; detail?: string; className?: string }) {
  useTranslation(); // re-render on a change of language
  const full = code === '' ?'knowledge.repo_sync_failed' : code.includes('.') ? code : `knowledge.${code}`;
  return (
    <span className={`break-words ${className}`}>
      {errorText(full, null, code)}
      {detail && <span className="ml-1.5 break-all font-mono text-[11px] opacity-75">{detail}</span>}
    </span>
  );
}

/** The small label for a document type. `strong` is for the selected row of a result list. */
export function TypeBadge({ type, strong = false }: { type: DocType; strong?: boolean }) {
  const { t } = useTranslation('knowledge');
  return <span className={`shrink-0 rounded px-1.5 text-xs font-semibold ${strong ? 'bg-accent-soft text-accent-fg' : 'bg-panel-2 text-muted'}`}>{t(`type.${type}`)}</span>;
}

/** The URL's query string with some keys changed; an empty value removes the key. */
export function withParams(current: URLSearchParams, changes: Record<string, string | undefined>): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(changes)) {
    if (value === undefined) continue;
    if (value === '') next.delete(key);
    else next.set(key, value);
  }
  return next;
}

/** A document's service and environment as quiet tags after its path line; nothing when neither is set. */
export function AttrTags({ doc, spaced = true }: { doc: Pick<KnowledgeDocument, 'service' | 'environment'>; spaced?: boolean }) {
  const { t } = useTranslation('knowledge');
  const tags = (['service', 'environment'] as const).filter(key => doc[key] !== '');
  return (
    <>
      {tags.map(key => (
        <span key={key} className={`${spaced ? 'ml-1.5 ' : ''}inline-block max-w-full truncate rounded bg-panel-2 px-1.5 align-top font-sans text-xs leading-[18px] text-muted`}>
          <span className="sr-only">{t(`attrs.${key}`)} </span>
          {doc[key]}
        </span>
      ))}
    </>
  );
}

/** Class names for a link that looks like a secondary button (`<Link>` or `<a>`). */
export const actionLink = buttonClass();

/** A stand-in for rows that are still loading; the first load of a list or panel only. */
export function RowsSkeleton({ rows = 4 }: { rows?: number }) {
  const { t } = useTranslation('knowledge');
  return <SkeletonRows rows={rows} label={t('common:loading')} />;
}
