import { useCallback, useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Check, ChevronDown, ChevronLeft, ChevronRight, ChevronsLeft, Clock, ExternalLink } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import i18n from '../../i18n';
import { api, ApiError } from '../../lib/api';
import { formatDateTime } from '../../lib/format';
import { fromFieldValue, toFieldValue } from '../../lib/zone';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Button, buttonClass, EmptyState, IconButton, Input, Popover, PopoverContent, PopoverTrigger, Tooltip, type Tone } from '../../ui';

/** What the four monitoring pages share: the time range, time and number formatting, and Grafana links. */

/** A window of time in Unix seconds, as the telemetry API takes it. */
export interface TimeRange {
  start: number;
  end: number;
}

export const defaultRangeSeconds = 60 * 60;

/** `key` names the label in the telemetry namespace (common.ranges.<key>). */
export const rangePresets = [
  { seconds: 5 * 60, key: 'm5' },
  { seconds: 15 * 60, key: 'm15' },
  { seconds: defaultRangeSeconds, key: 'h1' },
  { seconds: 3 * 60 * 60, key: 'h3' },
  { seconds: 6 * 60 * 60, key: 'h6' },
  { seconds: 12 * 60 * 60, key: 'h12' },
  { seconds: 24 * 60 * 60, key: 'h24' },
  { seconds: 2 * 24 * 60 * 60, key: 'd2' },
  { seconds: 7 * 24 * 60 * 60, key: 'd7' },
];

/** An absolute window from `?from=&to=` (Unix seconds); undefined unless both are whole and in order. */
export function fixedRange(from: string | null, to: string | null): TimeRange | undefined {
  if (!from || !to || !/^\d+$/.test(from) || !/^\d+$/.test(to)) return undefined;
  const start = Number(from);
  const end = Number(to);
  return Number.isSafeInteger(start) && Number.isSafeInteger(end) && start < end && end <= 8_640_000_000_000 ? { start, end } : undefined;
}

/** The server refuses a window wider than this. */
export const maxRangeSeconds = 31 * 24 * 60 * 60;

/** The range length from `?range=`, accepted only if it is one the picker offers. */
export function parseRangeSeconds(param: string | null): number {
  const seconds = Number(param);
  return rangePresets.some(preset => preset.seconds === seconds) ? seconds : defaultRangeSeconds;
}

/** The text to show for a failed request: the API's own message (already translated), or a generic one for anything else. */
export function errorMessage(error: unknown): string {
  return error instanceof ApiError ? error.message : i18n.t('common.requestFailed', { ns: 'telemetry' });
}

const unconfiguredCodes = new Set([
  'telemetry.prometheus_not_configured',
  'telemetry.loki_not_configured',
  'telemetry.tempo_not_configured',
  'telemetry.prometheus_url_invalid',
]);

/** Failure state for a telemetry query: adds a direct settings link for admins when a data source is unconfigured. */
export function SourceErrorState({ error, code, title, onRetry }: { error?: unknown; code?: string; title?: string; onRetry: () => void }) {
  const { t } = useTranslation('telemetry');
  const isAdmin = useIsAdmin();
  const errorCode = code ?? (error instanceof ApiError ? error.code : undefined);
  const needsConfig = errorCode !== undefined && unconfiguredCodes.has(errorCode);
  return (
    <EmptyState
      tone="bad"
      title={title ?? errorMessage(error)}
      action={
        <span className="flex flex-wrap items-center gap-2">
          {needsConfig && isAdmin && (
            <Link to="/settings/datasources" className={buttonClass({ size: 'sm' })}>
              {t('common.configureSource')}
            </Link>
          )}
          <Button size="sm" onClick={onRetry}>{t('common.retry')}</Button>
        </span>
      }
    >
      {needsConfig && !isAdmin ? t('common.contactAdmin') : undefined}
    </EmptyState>
  );
}

/** A grey block standing in for content on first load; the status role gives screen readers the same cue. */
export function Skeleton({ height }: { height: number }) {
  const { t } = useTranslation();
  return <div role="status" aria-label={t('loading')} className="ui-skeleton rounded-lg" style={{ height }} />;
}

/**
 * The page's time range: a preset length ending at the moment of the last refresh. The end only
 * moves on `refresh()`, so query keys built from `range` stay stable between refreshes. When
 * `initialSeconds` comes from the URL and changes on navigation, internal state follows it.
 */
export function useTimeRange(initialSeconds = defaultRangeSeconds, fixed?: TimeRange) {
  const [prevInitial, setPrevInitial] = useState(initialSeconds);
  const [seconds, setSecondsState] = useState(initialSeconds);
  const [end, setEnd] = useState(() => Math.floor(Date.now() / 1000));
  if (initialSeconds !== prevInitial) {
    setPrevInitial(initialSeconds);
    setSecondsState(initialSeconds);
    setEnd(Math.floor(Date.now() / 1000));
  }
  const refresh = useCallback(() => setEnd(Math.floor(Date.now() / 1000)), []);
  const setSeconds = useCallback((value: number) => {
    setSecondsState(value);
    setEnd(Math.floor(Date.now() / 1000));
  }, []);
  // A fixed window (a link from a trace, say) wins over the preset until the caller drops it;
  // depending on its numbers rather than the object keeps the range stable across renders.
  const fixedStart = fixed?.start;
  const fixedEnd = fixed?.end;
  const range = useMemo<TimeRange>(
    () => (fixedStart !== undefined && fixedEnd !== undefined ? { start: fixedStart, end: fixedEnd } : { start: end - seconds, end }),
    [seconds, end, fixedStart, fixedEnd],
  );
  return { range, seconds, setSeconds, refresh };
}

/**
 * Calls `refresh` every `seconds` (0 = never). Ticks while the tab is hidden are skipped so a
 * forgotten tab does not keep querying Prometheus, and coming back to a tab that missed a cycle
 * refreshes at once instead of showing stale data until the next tick.
 */
export function useAutoRefresh(refresh: () => void, seconds: number) {
  useEffect(() => {
    if (seconds <= 0) return;
    const period = seconds * 1000;
    let last = Date.now();
    const run = () => {
      last = Date.now();
      refresh();
    };
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') run();
    }, period);
    const onVisibility = () => {
      if (document.visibilityState === 'visible' && Date.now() - last > period) run();
    };
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [refresh, seconds]);
}

/** `start=…&end=…` plus any other parameters, ready to append after `?`. Empty values are left out. */
export function queryString(range: TimeRange | null, extra: Record<string, string | number | undefined> = {}): string {
  const params = new URLSearchParams();
  if (range) {
    params.set('start', String(range.start));
    params.set('end', String(range.end));
  }
  for (const [key, value] of Object.entries(extra)) {
    if (value !== undefined && value !== '') params.set(key, String(value));
  }
  return params.toString();
}

/**
 * The time box of a filter bar: the recent presets, and — where the page passes `onFixed` — an
 * absolute window typed in the site's time zone.
 */
export function TimeRangePicker({ seconds, onChange, fixed, onFixed }: {
  seconds: number;
  onChange: (seconds: number) => void;
  fixed?: TimeRange;
  onFixed?: (range: TimeRange) => void;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone() ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  const [open, setOpen] = useState(false);
  const [from, setFrom] = useState('');
  const [to, setTo] = useState('');
  // Shared date fields work in minutes. Preserve seconds for narrow trace windows.
  const field = (at: number) => `${toFieldValue(at * 1000, timeZone)}:${String(at % 60).padStart(2, '0')}`;
  const timestamp = (value: string) => {
    const iso = fromFieldValue(value, timeZone);
    return iso ? Date.parse(iso) / 1000 + Number(value.slice(17, 19)) : NaN;
  };
  // Opening fills the fields with the window on screen, so a tweak starts from what is shown.
  const toggle = (next: boolean) => {
    if (next) {
      const now = Math.floor(Date.now() / 1000);
      const shown = fixed ?? { start: now - seconds, end: now };
      setFrom(field(shown.start));
      setTo(field(shown.end));
    }
    setOpen(next);
  };
  const start = timestamp(from);
  const end = timestamp(to);
  const problem = Number.isNaN(start) || Number.isNaN(end) ? 'invalid' : start >= end ? 'order' : end - start > maxRangeSeconds ? 'wide' : null;
  const preset = rangePresets.find(item => item.seconds === seconds);
  const sameDay = fixed && field(fixed.start).slice(0, 10) === field(fixed.end).slice(0, 10);
  const label = fixed
    ? `${formatTime(fixed.start * 1000, timeZone, 'date')} – ${formatTime(fixed.end * 1000, timeZone, sameDay ? 'time' : 'date')}`
    : t(`common.ranges.${preset?.key ?? 'h1'}`);

  return (
    <Popover open={open} onOpenChange={toggle}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={`${t('common.time')}: ${label}`}
          className="motion-fast inline-flex h-[var(--control-height)] min-w-0 max-w-full items-center justify-between gap-2 rounded-[var(--picus-radius)] border border-line-strong bg-field px-2.5 text-[13px] text-fg transition-colors hover:border-dim data-[state=open]:border-accent-fg"
        >
          <Clock size={14} aria-hidden className="shrink-0 text-dim" />
          <span className="truncate tabular-nums" title={label}>{label}</span>
          <ChevronDown size={14} aria-hidden className="motion-fast shrink-0 text-dim transition-transform [[data-state=open]>&]:rotate-180" />
        </button>
      </PopoverTrigger>
      <PopoverContent align="end" className={`flex max-h-[var(--radix-popover-content-available-height)] overflow-y-auto p-0 ${onFixed ? 'w-[min(500px,calc(100vw-16px))] max-[480px]:flex-col' : 'w-44'}`}>
        {onFixed && (
          <form
            className="flex min-w-0 flex-auto flex-col gap-3 border-panel-2 p-3.5 max-[480px]:border-b min-[481px]:border-r"
            onSubmit={event => {
              event.preventDefault();
              if (problem) return;
              onFixed({ start, end });
              setOpen(false);
            }}
          >
            <p className="m-0 text-[13px] font-medium text-fg">{t('common.customRange')}</p>
            <label className="flex flex-col gap-1 text-xs text-muted">
              {t('common.rangeFrom')}
              <Input type="datetime-local" step={1} value={from} onChange={event => setFrom(event.target.value)} className="tabular-nums" />
            </label>
            <label className="flex flex-col gap-1 text-xs text-muted">
              {t('common.rangeTo')}
              <Input type="datetime-local" step={1} value={to} onChange={event => setTo(event.target.value)} className="tabular-nums" />
            </label>
            <p className={`m-0 min-h-4 text-xs ${problem ? 'text-bad-text' : 'text-dim'}`} role={problem ? 'alert' : undefined}>
              {problem ? t(`common.rangeProblem.${problem}`) : timeZone}
            </p>
            <Button type="submit" variant="primary" size="sm" disabled={!!problem} className="self-start">{t('common.applyRange')}</Button>
          </form>
        )}
        <ul className={`m-0 grid w-44 shrink-0 list-none gap-px p-1.5 ${onFixed ? 'max-[480px]:w-full max-[480px]:grid-cols-2' : ''}`}>
          {rangePresets.map(item => {
            const active = !fixed && item.seconds === seconds;
            return (
              <li key={item.key}>
                <button
                  type="button"
                  aria-pressed={active}
                  onClick={() => {
                    onChange(item.seconds);
                    setOpen(false);
                  }}
                  className={`motion-fast flex w-full items-center justify-between rounded-md px-2.5 py-1.5 text-left text-[13px] transition-colors hover:bg-panel-2 ${active ? 'text-fg' : 'text-muted hover:text-fg'}`}
                >
                  {t(`common.ranges.${item.key}`)}
                  {active && <Check size={13} aria-hidden className="text-accent" />}
                </button>
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}

/**
 * Pages of a list the server hands out newest first, each answer carrying the cursor of the next
 * (older) page. The cursors seen so far are kept, so going back is instant and exact. Any change
 * to `resetKey` (the query, the window, the page size) starts again from the first page.
 */
export function useCursorPages(resetKey: string) {
  const [state, setState] = useState({ key: resetKey, cursors: [''], page: 0 });
  let current = state;
  if (state.key !== resetKey) {
    current = { key: resetKey, cursors: [''], page: 0 };
    setState(current);
  }
  const { page, cursors } = current;
  return {
    page,
    cursor: cursors[page] ?? '',
    next: (cursor: string) =>
      setState(prev => ({ ...prev, cursors: [...prev.cursors.slice(0, prev.page + 1), cursor], page: prev.page + 1 })),
    prev: () => setState(prev => ({ ...prev, page: Math.max(0, prev.page - 1) })),
    first: () => setState(prev => ({ ...prev, page: 0 })),
  };
}

/** The foot of a paged list: the page size on the left, the way through the pages on the right. */
export function Pager({ page, nextCursor, onPrev, onNext, onFirst, size, sizes, onSize, busy = false }: {
  page: number;
  /** '' when this is the last page. */
  nextCursor: string;
  onPrev: () => void;
  onNext: (cursor: string) => void;
  onFirst: () => void;
  size: number;
  sizes: number[];
  onSize: (size: number) => void;
  busy?: boolean;
}) {
  const { t } = useTranslation('telemetry');
  return (
    <nav aria-label={t('common.pager.label')} className="flex shrink-0 items-center justify-between gap-3 border-t border-panel-2 px-3 py-1.5 text-xs text-dim">
      <span className="inline-flex items-center gap-1.5">
        {t('common.pager.size')}
        <span role="group" aria-label={t('common.pager.size')} className="inline-flex items-center rounded-md border border-line bg-bg/60 p-0.5 text-[11px]">
          {sizes.map(option => (
            <button
              key={option}
              type="button"
              aria-pressed={size === option}
              onClick={() => onSize(option)}
              className={`motion-fast rounded px-1.5 py-0.5 tabular-nums transition-colors ${size === option ? 'bg-panel-2 font-medium text-fg' : 'text-dim hover:text-fg'}`}
            >
              {option}
            </button>
          ))}
        </span>
      </span>
      <span className={`motion-base inline-flex items-center gap-0.5 transition-opacity ${busy ? 'opacity-60' : ''}`}>
        {page > 1 && (
          <IconButton label={t('common.pager.first')} onClick={onFirst} disabled={busy} className="!size-6">
            <ChevronsLeft size={14} aria-hidden />
          </IconButton>
        )}
        <IconButton label={t('common.pager.prev')} onClick={onPrev} disabled={busy || page === 0} className="!size-6">
          <ChevronLeft size={14} aria-hidden />
        </IconButton>
        <span aria-live="polite" className="min-w-14 text-center tabular-nums text-muted">{t('common.pager.page', { page: page + 1 })}</span>
        <IconButton label={t('common.pager.next')} onClick={() => onNext(nextCursor)} disabled={busy || !nextCursor} className="!size-6">
          <ChevronRight size={14} aria-hidden />
        </IconButton>
      </span>
    </nav>
  );
}

/** Re-exported from `lib/session` for existing telemetry callers. */
export { useTimezone as useSiteTimezone } from '../../lib/session';

export const isErrorLevel = (level: string) => {
  const l = level.toLowerCase();
  return l === 'error' || l === 'fatal' || l === 'critical';
};
export const isWarnLevel = (level: string) => {
  const l = level.toLowerCase();
  return l === 'warn' || l === 'warning';
};
export const logLevelTone = (level: string): Tone => (isErrorLevel(level) ? 'bad' : isWarnLevel(level) ? 'warn' : 'neutral');

/** Formats Unix milliseconds in the site's time zone: `time` 02:40:58, `millis` 02:40:58.214, `minute` 02:40, `date` month and day plus 02:40:58 (ordered by language). */
export function formatTime(ms: number, timeZone: string | undefined, style: 'time' | 'millis' | 'minute' | 'date' = 'time'): string {
  // A 24-hour clock in every language; hourCycle avoids the "24:00" that hour12: false can produce.
  const options: Intl.DateTimeFormatOptions = { hourCycle: 'h23', hour: '2-digit', minute: '2-digit' };
  if (style !== 'minute') options.second = '2-digit';
  if (style === 'millis') options.fractionalSecondDigits = 3;
  if (style === 'date') Object.assign(options, { month: '2-digit', day: '2-digit' });
  return formatDateTime(ms, timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone, options);
}

const numberFormatters = new Map<string, Intl.NumberFormat>();

function cachedNumber(value: number, options?: Intl.NumberFormatOptions): string {
  const key = `${i18n.language}:${options ? JSON.stringify(options) : ''}`;
  let formatter = numberFormatters.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(i18n.language, options);
    numberFormatters.set(key, formatter);
  }
  return formatter.format(value);
}

/** A length with its unit in the current language: 420 µs / 38 ms / 4.20 s / 2.5 min. */
export function formatDuration(ms: number): string {
  const unit = (value: number, name: 'microsecond' | 'millisecond' | 'second' | 'minute', digits: number) =>
    cachedNumber(value, { style: 'unit', unit: name, unitDisplay: 'short', minimumFractionDigits: digits, maximumFractionDigits: digits });
  const abs = Math.abs(ms);
  if (abs === 0) return unit(0, 'millisecond', 0);
  if (abs < 0.01) return unit(Math.round(ms * 1000), 'microsecond', 0);
  if (abs < 1) return unit(ms, 'millisecond', 2);
  if (abs < 1000) return unit(Math.round(ms), 'millisecond', 0);
  if (abs < 60_000) return unit(ms / 1000, 'second', 2);
  return unit(ms / 60_000, 'minute', 1);
}

/** A ratio between 0 and 1 as a percentage: 0.124 → 12.4%, 0.0002 → 0.02%. */
export function formatPercent(ratio: number): string {
  return cachedNumber(ratio, { style: 'percent', maximumFractionDigits: ratio >= 0.1 ? 1 : 2 });
}

/** Values in a metric panel's unit, short enough for an axis tick. */
export function formatUnit(value: number, unit: string): string {
  switch (unit) {
    case 'percent':
      return cachedNumber(value / 100, { style: 'percent', maximumFractionDigits: 1 });
    case 'ratio':
      return cachedNumber(value, { style: 'percent', maximumFractionDigits: 2 });
    case 'seconds':
      return formatDuration(value * 1000);
    case 'ms':
      return formatDuration(value);
    case 'rps':
      return `${cachedNumber(value, { maximumFractionDigits: value >= 100 ? 0 : value >= 10 ? 1 : 2 })}/s`;
    case 'apdex':
      return cachedNumber(value, { minimumFractionDigits: 2, maximumFractionDigits: 3 });
    case 'count':
      return cachedNumber(Math.round(value), { maximumFractionDigits: 0 });
    case 'bytes':
    case 'bytes_per_second': {
      const steps = ['B', 'KB', 'MB', 'GB', 'TB'];
      let scaled = Math.abs(value);
      let step = 0;
      while (scaled >= 1024 && step < steps.length - 1) {
        scaled /= 1024;
        step += 1;
      }
      return `${value < 0 ? '-' : ''}${cachedNumber(scaled, { maximumFractionDigits: scaled >= 100 ? 0 : 1 })} ${steps[step]}${unit === 'bytes_per_second' ? '/s' : ''}`;
    }
    default:
      return cachedNumber(value, { maximumFractionDigits: 2 });
  }
}

type GrafanaSource = 'prometheus' | 'loki' | 'tempo';

/** How Grafana Explore names one of Picus's data sources. */
interface ExploreRef {
  uid: string;
  type: string;
  org_id: number;
}

export interface TraceMetricNames {
  span_requests: string;
  graph_requests: string;
  service_label: string;
  status_label: string;
  inbound_matcher: string;
}

export interface TelemetryConfig {
  trace_metrics?: TraceMetricNames | null;
  grafana_url: string;
  profiling?: '' | 'pyroscope' | 'parca';
  loki_service_label?: string;
  /** null for a source the configured Grafana cannot show. */
  explore: Record<GrafanaSource, ExploreRef | null>;
}

/** Where Grafana is reachable from the browser and how it names Picus's data sources. */
export function useTelemetryConfig() {
  return useQuery({ queryKey: ['telemetry', 'config'], queryFn: () => api<TelemetryConfig>('/telemetry/config'), staleTime: 5 * 60_000 });
}

/**
 * The address of Grafana Explore showing this query over this range. `query` is PromQL, LogQL,
 * or for Tempo a TraceQL query or a trace ID.
 */
function grafanaExploreUrl(grafanaUrl: string, ref: ExploreRef, source: GrafanaSource, query: string, range: TimeRange): string {
  const datasource = { type: ref.type, uid: ref.uid };
  const target = source === 'tempo' ? { refId: 'A', datasource, queryType: 'traceql', query } : { refId: 'A', datasource, expr: query, queryType: 'range', range: true };
  const panes = { picus: { datasource: ref.uid, queries: [target], range: { from: String(range.start * 1000), to: String(range.end * 1000) } } };
  return `${grafanaUrl}/explore?schemaVersion=1&orgId=${ref.org_id}&panes=${encodeURIComponent(JSON.stringify(panes))}`;
}

type GrafanaLinkProps = { source: GrafanaSource; query: string; range: TimeRange; compact?: boolean; size?: 'sm' | 'md'; label?: string };

/**
 * "Open in Grafana": a link to Explore in a new tab. Hidden when Grafana isn't configured or the
 * target datasource has no Grafana reference.
 */
export function GrafanaLink(props: GrafanaLinkProps) {
  return <GrafanaExploreLink {...props} config={useTelemetryConfig().data} />;
}

/** Lists can share one configuration subscription across all Explore links. */
export function GrafanaExploreLink({ config, source, query, range, compact = false, size = 'md', label }: GrafanaLinkProps & { config?: TelemetryConfig }) {
  const { t } = useTranslation('telemetry');
  const grafanaUrl = config?.grafana_url ?? '';
  const ref = config?.explore[source] ?? null;
  if (!grafanaUrl || !ref) {
    return null;
  }
  const text = label ?? t('common.grafana.open');
  const content = compact ? <ExternalLink size={14} aria-hidden /> : text;
  const enabledShape = compact
    ? 'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-dim motion-fast transition-colors hover:text-fg'
    : buttonClass({ size });
  const link = (
    <a href={grafanaExploreUrl(grafanaUrl, ref, source, query, range)} target="_blank" rel="noreferrer" aria-label={compact ? text : undefined} className={enabledShape}>
      {content}
    </a>
  );
  return compact ? <Tooltip content={text}>{link}</Tooltip> : link;
}

/** A time range in Unix seconds as the ISO window the assistant takes. */
export function rangeToIso(range: TimeRange): { from: string; to: string } | undefined {
  // toISOString throws on an invalid date, which would blank the page.
  const from = new Date(range.start * 1000);
  const to = new Date(range.end * 1000);
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) return undefined;
  return { from: from.toISOString(), to: to.toISOString() };
}
