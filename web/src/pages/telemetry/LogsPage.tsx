import { Fragment, useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, StatusPill, type Tone } from '../../ui';
import { GrafanaLink, TimeRangePicker, formatNumber, formatTime, rangePresets, useSiteTimezone, useTimeRange, type TimeRange } from './common';
import { fetchFacets, fetchLogs, fetchVolume, logLimit, type LogLine, type VolumeResult } from './logsApi';

const defaultQuery = '{service_name=~".+"}';
const maxBars = 120;
const barAreaHeight = 64;

const errorMessage = (error: unknown) => (error instanceof ApiError ? error.message : '请求失败，请稍后重试');

/** The range length from the URL, accepted only if it is one the picker offers. */
function initialSeconds(param: string | null): number {
  const seconds = Number(param);
  return rangePresets.some(preset => preset.seconds === seconds) ? seconds : 60 * 60;
}

/** An absolute window from `?from=&to=` (Unix seconds); anything but two integers with from < to is ignored. */
function fixedRange(from: string | null, to: string | null): TimeRange | undefined {
  if (!from || !to || !/^\d+$/.test(from) || !/^\d+$/.test(to)) return undefined;
  const start = Number(from);
  const end = Number(to);
  return Number.isSafeInteger(start) && Number.isSafeInteger(end) && start < end ? { start, end } : undefined;
}

const levelTone = (level: string): Tone => (level === 'error' ? 'bad' : level === 'warn' || level === 'warning' ? 'warn' : 'neutral');

interface Bucket {
  time: number;
  error: number;
  warn: number;
  other: number;
}

/**
 * Folds the per-level series into fixed-width time buckets covering the whole range, so a bar's
 * horizontal position matches the time ticks below. Points are Unix milliseconds stamped at the
 * END of their step (Loki count_over_time at t counts (t - step, t]) and aligned to absolute
 * multiples of step, not to range.start. Using the midpoint of that span keeps each point in the
 * bucket it mostly overlaps despite the misalignment. Empty buckets are kept so gaps stay visible.
 */
function toBuckets(volume: VolumeResult, range: TimeRange): Bucket[] {
  const step = Math.max(1, volume.step);
  const count = Math.max(1, Math.min(maxBars, Math.ceil((range.end - range.start) / step)));
  const buckets: Bucket[] = Array.from({ length: count }, (_, i) => ({ time: (range.start + (i + 1) * step) * 1000, error: 0, warn: 0, other: 0 }));
  for (const series of volume.items) {
    const key = series.level === 'error' ? 'error' : series.level === 'warn' || series.level === 'warning' ? 'warn' : 'other';
    for (const [time, n] of series.points) {
      // Loki aligns evaluation times to multiples of step, so the first point can lie mostly before
      // the range; it is dropped instead of being stacked onto the first bar.
      const index = Math.floor((time / 1000 - step / 2 - range.start) / step);
      if (index >= 0) buckets[Math.min(count - 1, index)][key] += n;
    }
  }
  return buckets;
}

function VolumeSection({ query, range }: { query: string; range: TimeRange }) {
  const timeZone = useSiteTimezone();
  const volume = useQuery({
    queryKey: ['telemetry', 'logs', 'volume', query, range.start, range.end],
    queryFn: () => fetchVolume(query, range),
    staleTime: 30_000,
    retry: false,
  });
  const buckets = useMemo(() => (volume.data ? toBuckets(volume.data, range) : []), [volume.data, range.start, range.end]);
  const stepMs = (volume.data?.step ?? 0) * 1000;
  const peak = Math.max(1, ...buckets.map(b => b.error + b.warn + b.other));
  const ticks = [0, 1, 2, 3, 4].map(i => formatTime((range.start + ((range.end - range.start) * i) / 4) * 1000, timeZone, 'minute'));

  return (
    <section aria-label="日志量" className="border-b border-panel-2 py-3.5 pb-2.5 pl-5 pr-7">
      {volume.isError ? (
        <p role="alert" className="text-[13px] text-bad">日志量加载失败：{errorMessage(volume.error)}</p>
      ) : (
        <>
          <div className="flex items-baseline gap-3 text-[13px]">
            <span className="font-semibold tabular-nums">{volume.data ? `${formatNumber(volume.data.count)} 条` : '— 条'}</span>
          </div>
          <div role="img" aria-label="日志量柱状图" className="mt-2 flex items-end gap-[3px]" style={{ height: barAreaHeight }}>
            {buckets.map(bucket => {
              const total = bucket.error + bucket.warn + bucket.other;
              const title = `${formatTime(bucket.time - stepMs, timeZone, 'time')} – ${formatTime(bucket.time, timeZone, 'time')}\n错误 ${bucket.error} · 警告 ${bucket.warn} · 其它 ${bucket.other}`;
              if (total === 0) return <span key={bucket.time} title={title} className="h-0.5 min-w-0.5 flex-1 rounded-t-sm bg-panel-2" />;
              return (
                <span key={bucket.time} title={title} className="flex min-w-0.5 flex-1 flex-col overflow-hidden rounded-t-sm" style={{ height: Math.max(2, (total / peak) * barAreaHeight) }}>
                  {bucket.error > 0 && <span className="bg-bad" style={{ flexGrow: bucket.error }} />}
                  {bucket.warn > 0 && <span className="bg-warn" style={{ flexGrow: bucket.warn }} />}
                  {bucket.other > 0 && <span className="bg-bar" style={{ flexGrow: bucket.other }} />}
                </span>
              );
            })}
          </div>
          <div aria-hidden className="mt-1 flex justify-between text-[11px] tabular-nums text-dim">
            {ticks.map((tick, i) => <span key={i}>{tick}</span>)}
          </div>
        </>
      )}
    </section>
  );
}

function FacetsAside({ query, range, onPick }: { query: string; range: TimeRange; onPick: (label: string, value: string) => void }) {
  const facets = useQuery({
    queryKey: ['telemetry', 'logs', 'facets', query, range.start, range.end],
    queryFn: () => fetchFacets(query, range),
    staleTime: 30_000,
    retry: false,
  });
  const groups = (facets.data?.items ?? []).filter(group => group.values.length > 0);

  return (
    <aside aria-label="字段" className="flex max-w-full flex-[1_1_200px] flex-col gap-3.5 border-r border-panel-2 py-4 pl-7 pr-4 text-[13px]">
      {facets.isError ? (
        <p role="alert" className="text-xs leading-5 text-bad">字段统计加载失败：{errorMessage(facets.error)}</p>
      ) : facets.isPending ? (
        <p role="status" className="text-xs text-dim">正在加载</p>
      ) : groups.length === 0 ? (
        <p role="status" className="text-xs leading-5 text-dim">这段时间没有可统计的字段</p>
      ) : (
        groups.map(group => (
          <div key={group.label} className="flex flex-col gap-1">
            <h2 className="text-xs font-semibold leading-[18px] text-dim">{group.title}</h2>
            {group.values.map(item => (
              <button
                key={item.value}
                type="button"
                onClick={() => onPick(group.label, item.value)}
                title={`只看 ${group.title} 为 ${item.value} 的日志`}
                className="flex min-h-[26px] w-full items-center gap-2 rounded text-left hover:bg-panel"
              >
                <span className="min-w-0 flex-1 truncate font-mono text-xs">{item.value}</span>
                <span className="tabular-nums text-dim">{formatNumber(item.count)}</span>
              </button>
            ))}
          </div>
        ))
      )}
    </aside>
  );
}

function LogRow({ line, expanded, onToggle, timeZone }: { line: LogLine; expanded: boolean; onToggle: () => void; timeZone: string | undefined }) {
  const traceId = line.labels.trace_id;
  return (
    <>
      <tr
        tabIndex={0}
        aria-expanded={expanded}
        onClick={onToggle}
        onKeyDown={event => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            onToggle();
          }
        }}
        className={`cursor-pointer border-t border-panel-2 align-top hover:bg-panel-2/40 ${expanded ? 'bg-selected' : ''}`}
      >
        <td className="whitespace-nowrap py-1.5 pl-5 pr-2 text-muted" title={formatTime(line.time, timeZone, 'date')}>{formatTime(line.time, timeZone, 'millis')}</td>
        <td className="px-2 py-1.5">{line.level ? <StatusPill tone={levelTone(line.level)}>{line.level}</StatusPill> : <span className="text-dim">—</span>}</td>
        <td className="whitespace-nowrap px-2 py-1.5 text-muted">
          {line.service || '—'}
          {line.labels.deployment_environment === 'demo' && <span className="ml-1.5"><StatusPill tone="info">演示</StatusPill></span>}
        </td>
        <td className="py-1.5 pl-2 pr-7 [overflow-wrap:anywhere]">{line.line}</td>
      </tr>
      {expanded && (
        <tr className="bg-selected align-top">
          <td colSpan={4} className="py-2 pl-5 pr-7">
            <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-0.5 text-[11px] leading-4">
              {Object.entries(line.labels).map(([key, value]) => (
                <Fragment key={key}>
                  <dt className="text-dim">{key}</dt>
                  <dd className="[overflow-wrap:anywhere]">{value}</dd>
                </Fragment>
              ))}
            </dl>
            {traceId && (
              <Link to={`/traces?trace=${encodeURIComponent(traceId)}`} className="mt-2 inline-block font-sans text-[13px] text-accent-fg hover:underline">
                查看调用链
              </Link>
            )}
          </td>
        </tr>
      )}
    </>
  );
}

function LogTable({ query, range }: { query: string; range: TimeRange }) {
  const timeZone = useSiteTimezone();
  const [expanded, setExpanded] = useState<string | null>(null);
  const logs = useQuery({
    queryKey: ['telemetry', 'logs', 'query', query, range.start, range.end],
    queryFn: () => fetchLogs(query, range),
    staleTime: 30_000,
    retry: false,
  });

  // A new result set invalidates the row identities, so close whatever was open.
  useEffect(() => setExpanded(null), [logs.data]);

  let body;
  if (logs.isError) {
    body = <EmptyState tone="bad" title="查询失败">{errorMessage(logs.error)}</EmptyState>;
  } else if (!logs.data) {
    body = <p role="status" className="px-5 py-6 text-[13px] text-dim">正在查询</p>;
  } else if (logs.data.items.length === 0) {
    body = <EmptyState title="这段时间没有匹配的日志">试试放宽时间范围，或者检查查询语句里的标签和关键词。</EmptyState>;
  } else {
    const items = logs.data.items;
    body = (
      <>
        <table className="w-full min-w-[760px] border-collapse font-mono text-xs leading-5">
          <thead>
            <tr className="text-left font-sans text-dim">
              <th className="py-2 pl-5 pr-2 font-medium">时间</th>
              <th className="p-2 font-medium">级别</th>
              <th className="p-2 font-medium">服务</th>
              <th className="py-2 pl-2 pr-7 font-medium">内容</th>
            </tr>
          </thead>
          <tbody>
            {items.map((line, i) => {
              const id = `${i}-${line.time}`;
              return <LogRow key={id} line={line} timeZone={timeZone} expanded={expanded === id} onToggle={() => setExpanded(expanded === id ? null : id)} />;
            })}
          </tbody>
        </table>
        <p className="px-5 py-3 text-xs text-dim">
          {items.length >= logLimit ? `只显示最近 ${logLimit} 条，缩小时间范围或加过滤条件可以看到更早的` : `显示最近 ${formatNumber(items.length)} 条`}
        </p>
      </>
    );
  }
  return <section aria-label="日志行" className="flex-1 overflow-x-auto">{body}</section>;
}

export function LogsPage() {
  const [params, setParams] = useSearchParams();
  const applied = params.get('q') ?? defaultQuery;
  const fromParam = params.get('from');
  const toParam = params.get('to');
  const fixed = useMemo(() => fixedRange(fromParam, toParam), [fromParam, toParam]);
  const { range, seconds, setSeconds, refresh } = useTimeRange(initialSeconds(params.get('range')), fixed);
  const [draft, setDraft] = useState(applied);

  // Arriving from another page with `?q=` (or going back) replaces whatever was being typed.
  useEffect(() => setDraft(applied), [applied]);

  // Running a query keeps an absolute window (that is what the user arrived with); otherwise it re-anchors the preset to now.
  const run = (query: string) => {
    setParams(fixed ? { q: query, from: String(fixed.start), to: String(fixed.end) } : { q: query, range: String(seconds) });
    refresh();
  };

  // Picking any preset leaves the absolute window: drop from/to and remember the preset instead.
  const changeRange = (value: number) => {
    setSeconds(value);
    setParams({ q: applied, range: String(value) }, { replace: true });
  };

  // Escapes for a LogQL double-quoted string.
  const pick = (label: string, value: string) => run(`${applied} | ${label}="${value.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`);

  return (
    <div className="flex min-w-0 flex-1 flex-col">
      <header className="flex flex-col gap-2.5 border-b border-panel-2 px-7 pb-3 pt-4">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
          <div className="min-w-0 flex-[1_1_320px]">
            <h1 className="text-xl font-semibold leading-7">日志</h1>
            <p className="mt-0.5 text-[13px] leading-5 text-muted">按服务、主机和关键词查日志。</p>
          </div>
          <TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} />
          <GrafanaLink source="loki" query={applied} range={range} />
        </div>
        <form
          className="flex flex-wrap gap-2"
          onSubmit={event => {
            event.preventDefault();
            run(draft);
          }}
        >
          <label className="box-border flex min-h-10 flex-[1_1_420px] items-center gap-2.5 rounded-lg border border-line-strong bg-panel px-3">
            <span className="rounded px-1.5 text-[11px] leading-[18px] text-muted bg-panel-2">LogQL</span>
            <span className="sr-only">查询语句</span>
            <input
              type="text"
              value={draft}
              onChange={event => setDraft(event.target.value)}
              spellCheck={false}
              className="min-w-0 flex-1 border-0 bg-transparent font-mono text-[13px] leading-5 text-fg outline-none"
            />
          </label>
          <Button type="submit" variant="primary" className="px-3.5">运行查询</Button>
        </form>
      </header>

      <div className="flex flex-1 flex-wrap">
        <FacetsAside query={applied} range={range} onPick={pick} />
        <div className="flex min-w-0 flex-[999_1_520px] flex-col">
          <VolumeSection query={applied} range={range} />
          <LogTable query={applied} range={range} />
        </div>
      </div>
    </div>
  );
}
