import { useCallback, useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ExternalLink } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import i18n from '../../i18n';
import { api, ApiError } from '../../lib/api';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip } from '../../ui';

/** What the four monitoring pages share: the time range, time and number formatting, and Grafana links. */

/** A window of time in Unix seconds, as the telemetry API takes it. */
export interface TimeRange {
  start: number;
  end: number;
}

/** `key` names the label in the telemetry namespace (common.ranges.<key>). */
export const rangePresets = [
  { seconds: 15 * 60, key: 'm15' },
  { seconds: 60 * 60, key: 'h1' },
  { seconds: 6 * 60 * 60, key: 'h6' },
  { seconds: 24 * 60 * 60, key: 'h24' },
];

/** The text to show for a failed request: the API's own message (already translated), or a generic one for anything else. */
export function errorMessage(error: unknown): string {
  return error instanceof ApiError ? error.message : i18n.t('common.requestFailed', { ns: 'telemetry' });
}

/** A grey block standing in for content on first load; the status role gives screen readers the same cue. */
export function Skeleton({ height }: { height: number }) {
  const { t } = useTranslation();
  return <div role="status" aria-label={t('loading')} className="ui-skeleton rounded-lg" style={{ height }} />;
}

/** Radix items cannot have an empty value, so "no filter" travels as this marker. */
const noFilter = '__all__';

/** A labelled drop-down for the filter bars. An option with value '' means "no filter". */
export function FilterSelect({ label, value, onChange, options }: { label: string; value: string; onChange: (value: string) => void; options: { value: string; label: string }[] }) {
  return (
    <div className="inline-flex items-center gap-2">
      <span className="text-[13px] text-dim">{label}</span>
      <div className="min-w-[150px]">
        <Select value={value === '' ? noFilter : value} onValueChange={next => onChange(next === noFilter ? '' : next)}>
          <SelectTrigger aria-label={label}><SelectValue /></SelectTrigger>
          <SelectContent>
            {options.map(option => (
              <SelectItem key={option.value || noFilter} value={option.value === '' ? noFilter : option.value}>{option.label}</SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    </div>
  );
}

/**
 * The page's time range: a preset length ending at the moment of the last refresh. The end only
 * moves on `refresh()`, so query keys built from `range` stay stable between refreshes.
 */
export function useTimeRange(initialSeconds = 60 * 60, fixed?: TimeRange) {
  const [seconds, setSecondsState] = useState(initialSeconds);
  const [end, setEnd] = useState(() => Math.floor(Date.now() / 1000));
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

/** The time box of a filter bar. */
export function TimeRangePicker({ seconds, onChange, fixed }: { seconds: number; onChange: (seconds: number) => void; fixed?: TimeRange }) {
  const { t } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  const options = [
    ...(fixed ? [{ value: 'fixed', label: `${formatTime(fixed.start * 1000, timeZone, 'date')} – ${formatTime(fixed.end * 1000, timeZone, 'date')}` }] : []),
    ...rangePresets.map(preset => ({ value: String(preset.seconds), label: t(`common.ranges.${preset.key}`) })),
  ];
  return (
    <FilterSelect
      label={t('common.time')}
      value={fixed ? 'fixed' : String(seconds)}
      onChange={value => {
        if (value !== 'fixed') onChange(Number(value));
      }}
      options={options}
    />
  );
}

/** The site's time zone as the server reports it; the browser's own until that has loaded. */
export function useSiteTimezone(): string | undefined {
  return useSystemInfo().data?.site.timezone;
}

/** Formats Unix milliseconds in the site's time zone: `time` 02:40:58, `millis` 02:40:58.214, `minute` 02:40, `date` month and day plus 02:40:58 (ordered by language). */
export function formatTime(ms: number, timeZone: string | undefined, style: 'time' | 'millis' | 'minute' | 'date' = 'time'): string {
  // A 24-hour clock in every language; hourCycle avoids the "24:00" that hour12: false can produce.
  const options: Intl.DateTimeFormatOptions = { hourCycle: 'h23', hour: '2-digit', minute: '2-digit' };
  if (style !== 'minute') options.second = '2-digit';
  if (style === 'millis') options.fractionalSecondDigits = 3;
  if (style === 'date') Object.assign(options, { month: '2-digit', day: '2-digit' });
  return formatDateTime(ms, timeZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone, options);
}

/** A length with its unit in the current language: 38 ms / 4.20 s / 2.5 min in English, the Chinese unit names in Chinese. */
export function formatDuration(ms: number): string {
  const unit = (value: number, name: 'millisecond' | 'second' | 'minute', digits: number) =>
    formatNumber(value, { style: 'unit', unit: name, unitDisplay: 'short', minimumFractionDigits: digits, maximumFractionDigits: digits });
  if (ms < 1) return unit(ms, 'millisecond', 2);
  if (ms < 1000) return unit(Math.round(ms), 'millisecond', 0);
  if (ms < 60_000) return unit(ms / 1000, 'second', 2);
  return unit(ms / 60_000, 'minute', 1);
}

/** A ratio between 0 and 1 as a percentage: 0.124 → 12.4%, 0.0002 → 0.02%. */
export function formatPercent(ratio: number): string {
  return formatNumber(ratio, { style: 'percent', maximumFractionDigits: ratio >= 0.1 ? 1 : 2 });
}

/** Values in a metric panel's unit, short enough for an axis tick. */
export function formatUnit(value: number, unit: string): string {
  switch (unit) {
    case 'percent':
      return formatNumber(value / 100, { style: 'percent', maximumFractionDigits: 1 });
    case 'seconds':
      return formatDuration(value * 1000);
    case 'bytes':
    case 'bytes_per_second': {
      const steps = ['B', 'KB', 'MB', 'GB', 'TB'];
      let scaled = Math.abs(value);
      let step = 0;
      while (scaled >= 1024 && step < steps.length - 1) {
        scaled /= 1024;
        step += 1;
      }
      return `${value < 0 ? '-' : ''}${formatNumber(scaled, { maximumFractionDigits: scaled >= 100 ? 0 : 1 })} ${steps[step]}${unit === 'bytes_per_second' ? '/s' : ''}`;
    }
    default:
      return formatNumber(value, { maximumFractionDigits: 2 });
  }
}

export type GrafanaSource = 'prometheus' | 'loki' | 'tempo';

/** How Grafana Explore names one of Picus's data sources. */
interface ExploreRef {
  uid: string;
  type: string;
  org_id: number;
}

interface TelemetryConfig {
  grafana_url: string;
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
export function grafanaExploreUrl(grafanaUrl: string, ref: ExploreRef, source: GrafanaSource, query: string, range: TimeRange): string {
  const datasource = { type: ref.type, uid: ref.uid };
  const target = source === 'tempo' ? { refId: 'A', datasource, queryType: 'traceql', query } : { refId: 'A', datasource, expr: query, queryType: 'range', range: true };
  const panes = { picus: { datasource: ref.uid, queries: [target], range: { from: String(range.start * 1000), to: String(range.end * 1000) } } };
  return `${grafanaUrl}/explore?schemaVersion=1&orgId=${ref.org_id}&panes=${encodeURIComponent(JSON.stringify(panes))}`;
}

/**
 * "Open in Grafana": a link to Explore in a new tab. Without a configured Grafana address it is
 * shown disabled and a tooltip says why. `compact` renders the icon alone, for a panel's corner;
 * `size="sm"` matches the small buttons inside a panel header.
 */
export function GrafanaLink({ source, query, range, compact = false, size = 'md', label }: { source: GrafanaSource; query: string; range: TimeRange; compact?: boolean; size?: 'sm' | 'md'; label?: string }) {
  const { t } = useTranslation('telemetry');
  const config = useTelemetryConfig().data;
  const grafanaUrl = config?.grafana_url ?? '';
  const ref = config?.explore[source] ?? null;
  const text = label ?? t('common.grafana.open');
  const shape = compact
    ? 'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-dim motion-fast transition-colors'
    : `inline-flex shrink-0 items-center gap-1.5 rounded-lg border border-line-strong bg-panel text-[13px] font-medium text-fg motion-fast transition-colors ${size === 'sm' ? 'h-7 px-2.5' : 'h-[34px] px-3'}`;
  const content = compact ? <ExternalLink size={14} aria-hidden /> : text;
  if (!grafanaUrl || !ref) {
    return (
      <Tooltip content={t(grafanaUrl ? 'common.grafana.notInGrafana' : 'common.grafana.notConfigured')}>
        <span role="link" tabIndex={0} aria-disabled="true" aria-label={compact ? text : undefined} className={`${shape} cursor-not-allowed opacity-60`}>
          {content}
        </span>
      </Tooltip>
    );
  }
  const link = (
    <a href={grafanaExploreUrl(grafanaUrl, ref, source, query, range)} target="_blank" rel="noreferrer" aria-label={compact ? text : undefined} className={`${shape} ${compact ? 'hover:text-fg' : 'hover:bg-panel-2'}`}>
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
