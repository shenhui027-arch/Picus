import { useCallback, useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ExternalLink } from 'lucide-react';
import { api } from '../../lib/api';
import { useSystemInfo } from '../../lib/session';
import { FilterBox } from '../../ui';

/** What the four monitoring pages share: the time range, time and number formatting, and Grafana links. */

/** A window of time in Unix seconds, as the telemetry API takes it. */
export interface TimeRange {
  start: number;
  end: number;
}

export const rangePresets = [
  { seconds: 15 * 60, label: '最近 15 分钟' },
  { seconds: 60 * 60, label: '最近 1 小时' },
  { seconds: 6 * 60 * 60, label: '最近 6 小时' },
  { seconds: 24 * 60 * 60, label: '最近 24 小时' },
];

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

/** The 时间 box of a filter bar. */
export function TimeRangePicker({ seconds, onChange, fixed }: { seconds: number; onChange: (seconds: number) => void; fixed?: TimeRange }) {
  const timeZone = useSiteTimezone();
  return (
    <FilterBox label="时间">
      <select
        aria-label="时间范围"
        value={fixed ? 'fixed' : seconds}
        onChange={event => {
          if (event.target.value !== 'fixed') onChange(Number(event.target.value));
        }}
        className="cursor-pointer bg-transparent text-fg outline-none"
      >
        {fixed && (
          <option value="fixed" className="bg-panel">
            {formatTime(fixed.start * 1000, timeZone, 'date')} – {formatTime(fixed.end * 1000, timeZone, 'date')}
          </option>
        )}
        {rangePresets.map(preset => (
          <option key={preset.seconds} value={preset.seconds} className="bg-panel">{preset.label}</option>
        ))}
      </select>
    </FilterBox>
  );
}

/** The site's time zone as the server reports it; the browser's own until that has loaded. */
export function useSiteTimezone(): string | undefined {
  return useSystemInfo().data?.site.timezone;
}

/** Formats Unix milliseconds in the site's time zone: `time` 02:40:58, `millis` 02:40:58.214, `minute` 02:40, `date` 11-12 02:40:58. */
export function formatTime(ms: number, timeZone: string | undefined, style: 'time' | 'millis' | 'minute' | 'date' = 'time'): string {
  const options: Intl.DateTimeFormatOptions = { timeZone, hour12: false, hour: '2-digit', minute: '2-digit' };
  if (style !== 'minute') options.second = '2-digit';
  if (style === 'millis') options.fractionalSecondDigits = 3;
  if (style === 'date') Object.assign(options, { month: '2-digit', day: '2-digit' });
  return new Intl.DateTimeFormat('zh-CN', options).format(new Date(ms)).replace(/\//g, '-');
}

/** 38 毫秒 / 4.20 秒 / 2.5 分钟. */
export function formatDuration(ms: number): string {
  if (ms < 1) return `${ms.toFixed(2)} 毫秒`;
  if (ms < 1000) return `${Math.round(ms)} 毫秒`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(2)} 秒`;
  return `${(ms / 60_000).toFixed(1)} 分钟`;
}

/** 1,284 with the site's grouping; at most `digits` decimals. */
export function formatNumber(value: number, digits = 0): string {
  return value.toLocaleString('zh-CN', { maximumFractionDigits: digits });
}

/** A ratio between 0 and 1 as a percentage: 0.124 → 12.4%, 0.0002 → 0.02%. */
export function formatPercent(ratio: number): string {
  const percent = ratio * 100;
  return `${percent.toFixed(percent >= 10 ? 1 : 2).replace(/\.?0+$/, '') || '0'}%`;
}

/** Values in a metric panel's unit, short enough for an axis tick. */
export function formatUnit(value: number, unit: string): string {
  switch (unit) {
    case 'percent':
      return `${formatNumber(value, 1)}%`;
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
      return `${value < 0 ? '-' : ''}${formatNumber(scaled, scaled >= 100 ? 0 : 1)} ${steps[step]}${unit === 'bytes_per_second' ? '/s' : ''}`;
    }
    default:
      return formatNumber(value, 2);
  }
}

interface TelemetryConfig {
  grafana_url: string;
}

/** Where Grafana is reachable from the browser; an empty address means it is not configured. */
export function useTelemetryConfig() {
  return useQuery({ queryKey: ['telemetry', 'config'], queryFn: () => api<TelemetryConfig>('/telemetry/config'), staleTime: 5 * 60_000 });
}

export type GrafanaSource = 'prometheus' | 'loki' | 'tempo';

/**
 * The address of Grafana Explore showing this query over this range. `query` is PromQL, LogQL,
 * or for Tempo a TraceQL query or a trace ID. The data source uids are fixed by the bundled stack.
 */
export function grafanaExploreUrl(grafanaUrl: string, source: GrafanaSource, query: string, range: TimeRange): string {
  const datasource = { type: source, uid: source };
  const target = source === 'tempo' ? { refId: 'A', datasource, queryType: 'traceql', query } : { refId: 'A', datasource, expr: query, queryType: 'range', range: true };
  const panes = { picus: { datasource: source, queries: [target], range: { from: String(range.start * 1000), to: String(range.end * 1000) } } };
  return `${grafanaUrl}/explore?schemaVersion=1&orgId=1&panes=${encodeURIComponent(JSON.stringify(panes))}`;
}

/**
 * 「在 Grafana 打开」: a link to Explore in a new tab. Without a configured Grafana address it is
 * shown disabled and says why. `compact` renders the icon alone, for a panel's corner; `size="sm"`
 * matches the small buttons inside a panel header.
 */
export function GrafanaLink({ source, query, range, compact = false, size = 'md', label = '在 Grafana 打开' }: { source: GrafanaSource; query: string; range: TimeRange; compact?: boolean; size?: 'sm' | 'md'; label?: string }) {
  const grafanaUrl = useTelemetryConfig().data?.grafana_url ?? '';
  const shape = compact
    ? 'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-dim'
    : `inline-flex shrink-0 items-center gap-1.5 rounded-lg border border-line-strong bg-panel text-[13px] font-medium text-fg ${size === 'sm' ? 'h-7 px-2.5' : 'h-[34px] px-3'}`;
  const content = compact ? <ExternalLink size={14} aria-hidden /> : label;
  if (!grafanaUrl) {
    return (
      <span aria-disabled="true" aria-label={compact ? label : undefined} title="没有配置 Grafana 的对外地址（PICUS_GRAFANA_PUBLIC_URL）" className={`${shape} cursor-not-allowed opacity-60`}>
        {content}
      </span>
    );
  }
  return (
    <a href={grafanaExploreUrl(grafanaUrl, source, query, range)} target="_blank" rel="noreferrer" aria-label={compact ? label : undefined} title={compact ? label : undefined} className={`${shape} ${compact ? 'hover:text-fg' : 'hover:bg-panel-2'}`}>
      {content}
    </a>
  );
}
