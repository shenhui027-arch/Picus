import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Button } from '../../../packages/ui/src/controls.js';
import { MissingValue, SkeletonRows } from '../../../packages/ui/src/data.js';
import { ComparisonTable, Disclosure, PropagationGraph, Timeline, TimelineItem } from '../../../packages/ui/src/detail.js';
import { Segmented } from '../../ui/Segmented';
import { TrendComboChart, type TrendMarkArea } from '../../ui';
import { formatDateTime, formatNumber, formatPercent } from '../../lib/format';
import { fetchApmLatency, type ApmLatencyResult } from '../telemetry/apmApi';
import { formatDuration, formatUnit } from '../telemetry/common';
import type { ImpactEntry, IncidentGroup } from './api';
import { EntryEndpoints } from './EntryEndpoints';
import { useIncidentOrigin } from './origin';
import { formatTime } from './time';

function impactPaths(impact: IncidentGroup['impact']) {
  if (!impact) return [];
  return (impact.entries ?? [impact]).filter(e => e.member > 0 && e.path?.length && e.path.every(node => node.trim()));
}

// Paths can converge. Attribute a metric series only once, preserving every route in the graph.
function scopeKey(entry: ImpactEntry) {
  return JSON.stringify([entry.namespace ?? '', entry.environment ?? '', entry.path.at(-1)]);
}

function uniqueEntries(paths: ImpactEntry[]) {
  const scopes = new Map<string, ImpactEntry>();
  for (const path of paths) {
    const key = scopeKey(path);
    const prior = scopes.get(key);
    if (!prior || (!prior.node_id && path.node_id)) scopes.set(key, path);
  }
  return [...scopes.values()];
}

export function impactEntries(impact: IncidentGroup['impact']) {
  return uniqueEntries(impactPaths(impact));
}

const step = 300;

export function redSample(data: Pick<ApmLatencyResult, 'step' | 'series'>, end: number) {
  const read = (key: 'requests' | 'error_rate' | 'p95_ms') => {
    if (data.step !== step) return null;
    const value = data.series[key]?.find(([ms]) => ms === end * 1000)?.[1];
    return value != null && Number.isFinite(value) ? value : null;
  };
  const requests = read('requests');
  return { rps: requests == null ? null : requests / step, errors: read('error_rate'), latency: read('p95_ms') };
}

type Metric = keyof ReturnType<typeof redSample>;

export function redChange(key: Metric, before: number | null, after: number | null) {
  if (before == null || after == null) return null;
  const difference = (after - before) * (key === 'errors' ? 100 : 1);
  return formatNumber(difference, {
    maximumSignificantDigits: 4, signDisplay: 'exceptZero',
    ...(key === 'latency' && { style: 'unit', unit: 'millisecond', unitDisplay: 'short' }),
  });
}

function metrics(entry: ImpactEntry, from: number, to: number) {
  const selector = { service: entry.path.at(-1)!, namespace: entry.namespace, environment: entry.environment };
  return {
    queryKey: ['telemetry', 'apm', 'impact', selector, from, to],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, { start: from, end: to }, { step, summary: false }),
    staleTime: 60_000,
    retry: false,
  };
}

type Sample = ReturnType<typeof redSample>;
const grades = ['multiple', 'single', 'steady', 'insufficient', 'failed'] as const;
type Grade = typeof grades[number];
const thresholds = { minimum: 100, points: 1, percent: 50, delay: 100, drop: 30 };

export function screenImpact(before: Sample, after: Sample) {
  const { minimum, points, percent, delay, drop } = thresholds;
  const enough = before.rps != null && after.rps != null && Math.min(before.rps, after.rps) * step >= minimum;
  const errors = enough && before.errors != null && after.errors != null && after.errors >= before.errors + points / 100;
  const latency = enough && before.latency != null && after.latency != null
    && after.latency >= before.latency + Math.max(delay, before.latency * percent / 100);
  const traffic = before.rps != null && before.rps > 0 && after.rps != null && after.rps <= before.rps * (1 - drop / 100);
  const complete = enough && before.errors != null && after.errors != null && before.latency != null && after.latency != null;
  const grade: Grade = errors && latency ? 'multiple' : errors || latency ? 'single' : complete ? 'steady' : 'insufficient';
  const failures = after.rps == null || after.errors == null ? null : Math.round(after.rps * step * after.errors);
  return { grade, errors, latency, traffic, failures, enough, complete };
}

function ScreeningNote() {
  const { t } = useTranslation('incidents');
  return (
    <details className="my-1 text-xs text-muted">
      <summary className="cursor-pointer">{t('group.red.ruleLabel')}</summary>
      <p className="my-1">{t('group.red.rules', {
        ...thresholds,
        percent: formatPercent(thresholds.percent, 'percent'),
        drop: formatPercent(thresholds.drop, 'percent'),
      })}</p>
    </details>
  );
}

type RankedEntry = {
  index: number; entry: ImpactEntry; grade: Grade; evidence?: ReturnType<typeof screenImpact>; later?: Grade;
};

export function impactChange(rows: Pick<RankedEntry, 'grade' | 'later'>[], total: number, truncated: boolean) {
  let comparable = 0, before = 0, after = 0, added = 0, cleared = 0;
  for (const { grade, later } of rows) {
    if (!later || grade === 'failed' || grade === 'insufficient' || later === 'failed' || later === 'insufficient') continue;
    comparable++;
    if (grade !== 'steady') before++;
    if (later !== 'steady') after++;
    if (grade === 'steady' && later !== 'steady') added++;
    if (grade !== 'steady' && later === 'steady') cleared++;
  }
  const direction = truncated || comparable < total || !comparable ? 'unknown'
    : after > before ? 'expanded' : after < before ? 'narrowed' : added ? 'shifted' : 'unchanged';
  return { comparable, before, after, added, cleared, direction };
}

function EntryRanking({ entries, start, end, title, total, truncated }: {
  entries: ImpactEntry[]; start: number; end?: number; title: string; total: number; truncated: boolean;
}) {
  const { t } = useTranslation('incidents');
  const client = useQueryClient();
  const check = useQuery({
    queryKey: ['incidents', 'impact-ranking', start, end, entries],
    enabled: false,
    retry: false,
    queryFn: async ({ signal }) => {
      const pending = entries.entries();
      const results: RankedEntry[] = [];
      const compareEnd = end != null && end >= start + step && (end + step) * 1000 <= Date.now();
      async function worker() {
        for (const [index, entry] of pending) {
          if (signal.aborted) return;
          try {
            const data = await client.fetchQuery(metrics(entry, start - step, start + step));
            const baseline = redSample(data, start);
            const evidence = screenImpact(baseline, redSample(data, start + step));
            const row: RankedEntry = { index, entry, grade: evidence.grade, evidence };
            results.push(row);
            if (!compareEnd || signal.aborted || !evidence.complete || data.warnings?.length) continue;
            try {
              const sample = await client.fetchQuery(metrics(entry, end, end + step));
              const later = screenImpact(baseline, redSample(sample, end + step));
              row.later = later.complete && !sample.warnings?.length && sample.source === data.source ? later.grade : 'insufficient';
            } catch {
              row.later = 'failed';
            }
          } catch {
            results.push({ index, entry, grade: 'failed' });
          }
        }
      }
      await Promise.all([worker(), worker()]);
      results.sort((a, b) => grades.indexOf(a.grade) - grades.indexOf(b.grade)
        || (b.evidence?.failures ?? -1) - (a.evidence?.failures ?? -1)
        || a.index - b.index);
      return { results, compareEnd };
    },
  });
  const [now, setNow] = useState(Date.now);
  const readyAt = (start + step) * 1000;
  useEffect(() => {
    if (now >= readyAt) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, readyAt - Date.now()));
    return () => clearTimeout(timer);
  }, [now, readyAt]);
  const rows = check.data?.results;
  const affected = rows?.filter(row => row.grade === 'multiple' || row.grade === 'single').length;
  const unknown = rows?.filter(row => row.grade === 'insufficient' || row.grade === 'failed').length;
  const change = check.data?.compareEnd && impactChange(check.data.results, total, truncated);
  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="m-0 text-sm font-semibold text-fg">{title}</h2>
        <Button size="sm" disabled={now < readyAt || check.isFetching} className="incident-impact-check"
          onClick={() => void check.refetch()}>{t(check.isFetching ? 'group.red.checking' : 'group.red.check')}</Button>
      </div>
      {now < readyAt && <p className="my-1">{t('group.red.wait')}</p>}
      {check.isFetching && !check.data && <SkeletonRows rows={Math.min(entries.length, 3)} label={t('group.red.checking')} />}
      {rows && (
        <>
          <p className="my-2 text-fg tabular-nums" role="status">
            {t('group.red.summary', { checked: rows.length, affected, unknown })}
            {change ? (
              <span className="block">
                <strong>{t(`group.red.direction.${change.direction}`)}</strong>
                {' · '}{t('group.red.comparable', { ...change, total })}
                {change.comparable > 0 && <> · {t('group.red.movement', change)}</>}
              </span>
            ) : end != null && <span className="block text-muted">{t(end < start + step ? 'group.red.overlap' : 'group.red.waitEnd')}</span>}
          </p>
          <ol className="incident-impact-ranking m-0 list-none divide-y divide-line border-y border-line p-0 tabular-nums" aria-busy={check.isFetching}>
            {rows.map(({ entry, grade, evidence, later }) => (
              <li key={scopeKey(entry)} data-grade={grade}>
                <div>
                  <Link className="font-semibold text-accent-fg hover:underline" to={`/services/${entry.node_id}?from=${start - step}&to=${start + step}`}>
                    {entry.path.at(-1)}
                  </Link>
                  <div>{[entry.environment, entry.namespace].filter(Boolean).join(' · ')}</div>
                </div>
                <strong className={grade === 'multiple' || grade === 'single' ? 'text-warn' : 'text-fg'}>{t(`group.red.grade.${grade}`)}</strong>
                <div className="flex flex-wrap gap-x-3">
                  {evidence?.errors && <span>{t('group.red.errors')} ↑</span>}
                  {evidence?.latency && <span>{t('group.red.latency')} ↑</span>}
                  {evidence?.traffic && <span>{t('group.red.rps')} ↓</span>}
                  {evidence && !evidence.complete && <span>{t(evidence.enough ? 'group.red.missing' : 'group.red.tooFew', thresholds)}</span>}
                  {change && <span className="text-fg">{t('group.red.ended')} · {t(`group.red.grade.${later ?? 'insufficient'}`)}</span>}
                </div>
                {evidence?.enough && evidence.failures != null && <span className="text-fg">{t('group.red.failures', { value: formatNumber(evidence.failures) })}</span>}
              </li>
            ))}
          </ol>
          <p className="my-1">{t('group.red.estimateNote')}</p>
          <ScreeningNote />
        </>
      )}
    </div>
  );
}

const recoveryMinutes = [5, 15, 30];

export function relapseAt(initial: Grade, samples: (Grade | undefined)[]) {
  if (initial !== 'multiple' && initial !== 'single') return -1;
  let improved = false;
  return samples.findIndex(grade => {
    if (grade === 'steady') improved = true;
    return improved && (grade === 'multiple' || grade === 'single');
  });
}

function RecoveryTrend({ entry, end, baseline, initial, first }: {
  entry: ImpactEntry; end: number; baseline: Sample; initial: Sample; first: Sample;
}) {
  const { t } = useTranslation('incidents');
  const [now, setNow] = useState(Date.now);
  const cutoffs = recoveryMinutes.map(minutes => end + minutes * 60);
  const next = cutoffs.find(time => time * 1000 > now);
  useEffect(() => {
    if (next == null) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, next * 1000 - Date.now()));
    return () => clearTimeout(timer);
  }, [next]);
  const queries = useQueries({ queries: cutoffs.slice(1).map(to => ({
    ...metrics(entry, to - step, to), enabled: to * 1000 <= now,
  })) });
  const samples = [first, ...queries.map((q, i) => q.data && redSample(q.data, cutoffs[i + 1]))];
  const levels = samples.map(sample => sample && screenImpact(baseline, sample).grade);
  const relapse = relapseAt(screenImpact(baseline, initial).grade, levels);
  const chartDates = [t('group.red.before'), t('group.red.after'), ...recoveryMinutes.map(m => `+${m}m`)];
  const chartSamples: (Sample | undefined)[] = [baseline, initial, ...samples];
  const errorSeries = chartSamples.map(s => (s?.errors == null ? null : Number((s.errors * 100).toFixed(2))));
  const latencySeries = chartSamples.map(s => (s?.latency == null ? null : Number(s.latency.toFixed(1))));
  const hasTrendPoint = errorSeries.some(v => v !== null) || latencySeries.some(v => v !== null);
  return (
    <section className="incident-impact-recovery mt-2 text-xs" data-relapse={relapse >= 0 || undefined}>
      <h4 className="m-0 font-semibold">{t('group.red.trend')}</h4>
      {hasTrendPoint && (
        <div className="my-2">
          <TrendComboChart
            sourceKey={`incident-recovery-${entry.node_id ?? entry.path.at(-1)}-${end}`}
            ariaLabel={t('charts.recoveryTrend')}
            title={t('charts.recoveryTrend')}
            dates={chartDates}
            height={185}
            enableBrush={false}
            markAreas={[{ fromIndex: 1, toIndex: 1, label: t('charts.incidentWindow'), tone: 'bad' }]}
            yAxis={[
              { name: '%', minInterval: 0.1 },
              { name: 'ms', minInterval: 1 },
            ]}
            series={[
              { name: t('charts.errorPct'), type: 'line', yAxisIndex: 0, tone: 'bad', data: errorSeries, showSymbol: true },
              { name: t('charts.p95Ms'), type: 'line', yAxisIndex: 1, tone: 'info', data: latencySeries, dashed: true, showSymbol: true },
            ]}
          />
        </div>
      )}
      <ol className="m-0 list-none divide-y divide-line p-0 tabular-nums">
        {cutoffs.map((to, i) => {
          const query = queries[i - 1];
          const sample = samples[i];
          return (
            <li key={to} className="flex flex-wrap items-baseline gap-x-3 py-1" data-grade={levels[i]}>
              <span>{t('group.red.minute', { value: recoveryMinutes[i] })}</span>
              {sample ? (
                <>
                  <Link className="text-accent-fg hover:underline" to={`/services/${entry.node_id}?from=${to - step}&to=${to}`}>
                    {t(`group.red.grade.${levels[i]}`)}
                  </Link>
                  <span>{t('group.red.errors')} {sample.errors == null ? '—' : formatPercent(sample.errors)}</span>
                  <span>P95 {sample.latency == null ? '—' : formatDuration(sample.latency)}</span>
                  {relapse === i && <strong className="text-warn">{t('group.red.relapse')}</strong>}
                  {Boolean(query?.data?.warnings?.length) && <span>{t('group.red.partial')}</span>}
                </>
              ) : query?.isError ? (
                <button type="button" className="text-accent-fg hover:underline" onClick={() => void query.refetch()}>{t('group.red.retry')}</button>
              ) : <span>{t(to * 1000 > now ? 'group.red.pending' : 'group.red.loading')}</span>}
            </li>
          );
        })}
      </ol>
      <p className="my-1 text-muted">{t('group.red.sampleNote')}</p>
      <ScreeningNote />
    </section>
  );
}

function EntryMetrics({ entry, start, end, timezone }: { entry: ImpactEntry; start: number; end?: number; timezone?: string }) {
  const { t } = useTranslation('incidents');
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<'start' | 'end'>('start');
  const compareEnd = end != null && mode === 'end';
  const anchor = compareEnd ? end : start;
  const service = entry.path.at(-1)!;
  const [now, setNow] = useState(Date.now);
  const readyAt = (anchor + step) * 1000;
  const complete = readyAt <= now;
  useEffect(() => {
    if (!open || complete) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, readyAt - Date.now()));
    return () => clearTimeout(timer);
  }, [open, complete, readyAt]);
  const base = useQuery({ ...metrics(entry, start - step, start + step), enabled: open && complete });
  const later = useQuery({ ...metrics(entry, anchor, anchor + step), enabled: open && complete && compareEnd && base.isSuccess });
  const comparison = compareEnd ? later : base;
  const failed = base.isError ? base : comparison.isError ? comparison : null;
  const before = base.data && redSample(base.data, start);
  const after = comparison.data && redSample(comparison.data, anchor + step);
  const source = (label: string, from: number) => {
    const to = from + step;
    const period = [from, to].map(seconds => formatDateTime(seconds * 1000, timezone,
      { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })).join('–');
    const date = formatDateTime(from * 1000, timezone, { month: '2-digit', day: '2-digit' });
    return (
      <Link className="text-accent-fg hover:underline" to={`/services/${entry.node_id}?from=${from}&to=${to}`}
        title={t('group.red.source', { service, date, period })}>
        {label}<br />{compareEnd && <>{date}<br /></>}{period}
      </Link>
    );
  };
  const row = (key: Metric, format: (value: number) => string) => {
    const left = before?.[key] ?? null;
    const right = after?.[key] ?? null;
    const value = redChange(key, left, right);
    return {
      key, label: t(`group.red.${key}`),
      before: left == null ? null : format(left),
      after: right == null ? null : format(right),
      change: value == null ? null : key === 'errors' ? t('group.red.points', { value }) : key === 'rps' ? `${value}/s` : value,
    };
  };
  const rows = [row('rps', value => formatUnit(value, 'rps')), row('errors', formatPercent), row('latency', formatDuration)];
  const mergedPoints = (() => {
    const byTs = new Map<number, { err: number | null; p95: number | null }>();
    const absorb = (data: ApmLatencyResult | undefined) => {
      if (!data) return;
      for (const [ts, val] of data.series.error_rate ?? []) {
        const entryPt = byTs.get(ts) ?? { err: null, p95: null };
        entryPt.err = val != null && Number.isFinite(val) ? Number((val * 100).toFixed(2)) : null;
        byTs.set(ts, entryPt);
      }
      for (const [ts, val] of data.series.p95_ms ?? []) {
        const entryPt = byTs.get(ts) ?? { err: null, p95: null };
        entryPt.p95 = val != null && Number.isFinite(val) ? Number(val.toFixed(1)) : null;
        byTs.set(ts, entryPt);
      }
    };
    absorb(base.data);
    if (compareEnd) absorb(later.data);
    const ordered = [...byTs.entries()].sort((a, b) => a[0] - b[0]);
    if (ordered.length < 2) return null;
    const winStartMs = start * 1000;
    const winEndMs = (end ?? start + step) * 1000;
    const fromIndex = ordered.findIndex(([ts]) => ts >= winStartMs);
    let toIndex = -1;
    for (let i = ordered.length - 1; i >= 0; i--) {
      if (ordered[i][0] <= winEndMs) {
        toIndex = i;
        break;
      }
    }
    const markAreas: TrendMarkArea[] = fromIndex >= 0 && toIndex >= fromIndex
      ? [{ fromIndex, toIndex, label: t('charts.incidentWindow'), tone: 'bad' }]
      : [];
    return {
      dates: ordered.map(([ts]) => formatDateTime(ts, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })),
      errors: ordered.map(([, v]) => v.err),
      p95: ordered.map(([, v]) => v.p95),
      markAreas,
    };
  })();
  return (
    <Disclosure title={t('group.red.title')} open={open} onOpenChange={setOpen}>
      {end != null && (
        <Segmented label={t('group.red.interval')} value={compareEnd ? 'end' : 'start'} onChange={setMode}
          options={[{ value: 'start', label: t('group.red.after') }, { value: 'end', label: t('group.red.ended') }]} />
      )}
      {!complete ? <p className="my-1">{t(compareEnd ? 'group.red.waitEnd' : 'group.red.wait')}</p> : failed ? (
        <button type="button" className="block text-accent-fg hover:underline" onClick={() => void failed.refetch()}>{t('group.red.retry')}</button>
      ) : !before || !after ? <p className="my-1" role="status">{t('group.red.loading')}</p> : (
        <>
          {mergedPoints && (mergedPoints.errors.some(v => v !== null) || mergedPoints.p95.some(v => v !== null)) && (
            <div className="my-2">
              <TrendComboChart
                sourceKey={`incident-impact-${entry.node_id ?? service}-${start}-${compareEnd ? 'end' : 'start'}`}
                ariaLabel={t('group.red.title')}
                dates={mergedPoints.dates}
                height={180}
                enableBrush={false}
                markAreas={mergedPoints.markAreas}
                yAxis={[
                  { name: '%', minInterval: 0.1 },
                  { name: 'ms', minInterval: 1 },
                ]}
                series={[
                  { name: t('charts.errorPct'), type: 'line', yAxisIndex: 0, tone: 'bad', data: mergedPoints.errors, showSymbol: true },
                  { name: t('charts.p95Ms'), type: 'line', yAxisIndex: 1, tone: 'info', data: mergedPoints.p95, dashed: true, showSymbol: true },
                ]}
              />
            </div>
          )}
          <ComparisonTable aria-label={t('group.red.title')} metric={t('group.red.metric')}
            before={source(t('group.red.before'), start - step)}
            after={source(t(compareEnd ? 'group.red.ended' : 'group.red.after'), anchor)}
            change={t('group.red.change')} missing={<MissingValue label={t('group.red.missing')} />} rows={rows} />
          <div className="flex flex-wrap gap-x-3 text-xs text-muted">
            {comparison.data?.source && <span>{comparison.data.source}</span>}
            {rows.some(item => item.change == null) && <span>{t('group.red.incomplete')}</span>}
            {Boolean(base.data?.warnings?.length || comparison.data?.warnings?.length) && <span>{t('group.red.partial')}</span>}
          </div>
          {open && !compareEnd && <EntryEndpoints entry={entry} start={start} />}
          {compareEnd && open && base.data && (
            <RecoveryTrend key={end} entry={entry} end={end} baseline={before} initial={redSample(base.data, start + step)} first={after} />
          )}
        </>
      )}
    </Disclosure>
  );
}

type GroupImpactProps = {
  impact: IncidentGroup['impact'];
  current: number;
  group?: IncidentGroup | null;
  timezone?: string;
  resolved?: string | null;
  manual?: boolean;
  firing?: number;
  signalResolved?: boolean;
};

export function GroupImpact({ impact, current, group, timezone, resolved, manual, firing, signalResolved }: GroupImpactProps) {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const [othersOpen, setOthersOpen] = useState(false);
  const [graphOpen, setGraphOpen] = useState(false);
  const [visible, setVisible] = useState(6);
  const paths = impactPaths(impact);
  const entries = uniqueEntries(paths);
  const title = t(impact?.truncated ? 'group.impactAtLeast' : 'group.impactCount', { count: entries.length });
  const eligible = entries.filter(entry => entry.node_id != null && entry.node_id > 0 && entry.environment?.trim() && entry.namespace?.trim());
  const start = group && Math.floor(Date.parse(group.started_at) / 1000);
  const end = group?.ended_at ? Math.floor(Date.parse(group.ended_at) / 1000) : undefined;
  const ended = end != null && start != null && end >= start ? end : undefined;
  const stamp = (iso: string) => <time dateTime={iso} title={formatDateTime(iso, timezone)}>{formatTime(iso, timezone)}</time>;
  const renderEntry = (entry: ImpactEntry) => {
    const { path, node_id: node, member } = entry;
    const label = t('group.impactMember', { id: member });
    return (
      <div className="incident-impact-entry space-y-1 py-2" key={scopeKey(entry)}>
        <div className="flex flex-wrap items-baseline gap-x-3">
          <h3 className="m-0 text-sm font-semibold text-fg">{path.at(-1)}</h3>
          <span>{path.length === 1 ? t('group.impactDirect') : t('group.impactRelated')}</span>
          {current === member ? <span>{label} · {t('group.current')}</span> : (
            <Link to={`/incidents/${member}`} state={origin} className="text-accent-fg hover:underline">{label}</Link>
          )}
          {node != null && node > 0 && <Link to={`/topology?node=${node}`} className="text-accent-fg hover:underline">{t('detail.topology')}</Link>}
        </div>
        {(entry.namespace || entry.environment) && <div>{[entry.environment, entry.namespace].filter(Boolean).join(' · ')}</div>}
        {path.length > 1 && (
          <div className="incident-impact-path">
            {node != null && node > 0 ? (
              <>
                {current === member ? <strong className="text-fg">{path[0]}</strong> : (
                  <Link className="text-accent-fg hover:underline" to={`/incidents/${member}`} state={origin}>{path[0]}</Link>
                )}
                {' → '}{path.length > 2 && path.slice(1, -1).join(' → ') + ' → '}
                <Link className="font-semibold text-accent-fg hover:underline" to={`/topology?node=${node}`}>{path.at(-1)}</Link>
              </>
            ) : path.join(' → ')}
          </div>
        )}
        {node != null && node > 0 && start != null && start > step && (
          <EntryMetrics entry={entry} start={start} end={ended} timezone={timezone} />
        )}
      </div>
    );
  };
  const recoveryTimeline = group && (
    <>
      <Timeline>
        <TimelineItem time={stamp(group.started_at)}>{t('group.started')}</TimelineItem>
        {resolved && <TimelineItem time={stamp(resolved)}>{t(manual ? 'group.marked' : 'group.resolved')}</TimelineItem>}
        {signalResolved && resolved && <TimelineItem>{t('group.signalResolved')}</TimelineItem>}
        {firing != null && firing > 0 && <TimelineItem><span className="text-warn">{t('group.firingAlerts', { count: firing })}</span></TimelineItem>}
        <TimelineItem time={group.ended_at && stamp(group.ended_at)}>{t(group.ended_at ? 'group.ended' : 'group.ongoing')}</TimelineItem>
      </Timeline>
      {group.ended_at && <p className="mb-0 mt-2">{t('group.metricCaution')}</p>}
    </>
  );
  if (entries.length === 0) {
    return (
      <div id="incident-impact" tabIndex={-1} aria-label={t('group.impactPath')} className="scroll-mt-4 px-0.5 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span>{t('group.impactUnknown')}</span>
          {impact?.truncated && <span>{t('group.impactTruncated')}</span>}
          {group && (
            <details className="group/rec min-w-0">
              <summary className="cursor-pointer list-none text-muted transition-colors hover:text-fg [&::-webkit-details-marker]:hidden">
                <span>{t('group.recovery')} · </span>
                {group.ended_at ? (
                  <>{t('group.groupEnded')} · {stamp(group.ended_at)}</>
                ) : t('group.ongoing')}
              </summary>
              <div className="mt-2 border-l border-line pl-3">
                {recoveryTimeline}
              </div>
            </details>
          )}
        </div>
      </div>
    );
  }
  return (
    <section id="incident-impact" tabIndex={-1} aria-label={t('group.impactPath')} className="ui-panel incident-impact scroll-mt-4 space-y-2 p-4 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
      {eligible.length > 0 && start != null && start > step
        ? <EntryRanking entries={eligible} start={start} end={ended} title={title} total={entries.length} truncated={!!impact?.truncated} />
        : <h2 className="m-0 text-sm font-semibold text-fg">{title}</h2>}
      {eligible.length < entries.length && <p className="m-0">{t('group.red.unscoped', { count: entries.length - eligible.length })}</p>}
      {paths.some(({ path }) => path.length > 1) && <p className="m-0">{t('group.impactDirection')}</p>}
      {paths.length > 1 && (
        <details className="incident-impact-graph" onToggle={event => setGraphOpen(event.currentTarget.open)}>
          <summary className="cursor-pointer text-accent-fg">{t('group.graph')} · {paths.length}</summary>
          {graphOpen && <PropagationGraph aria-label={t('group.graph')}
            previousLabel={t('group.graphPrev')} nextLabel={t('group.graphNext')}
            pathLabel={index => t('group.graphPath', { index })} sharedLabel={count => t('group.graphShared', { count })}
            paths={paths.map(({ member, node_id: node, path, environment, namespace }, index) => ({
              key: JSON.stringify([member, node, path, index]),
              nodes: path.map((name, i) => {
                const entry = i === path.length - 1 && node != null && node > 0;
                const key = entry ? `entry:${node}` : JSON.stringify([environment, namespace, name]);
                const label = entry ? <Link to={`/topology?node=${node}`}>{name}</Link>
                  : i === 0 && member !== current ? <Link to={`/incidents/${member}`} state={origin}>{name}</Link> : name;
                return { key, label };
              }),
            }))} />}
        </details>
      )}
      {renderEntry(entries[0])}
      {entries.length > 1 && (
        <Disclosure title={t('group.impactMore', { count: entries.length - 1 })} open={othersOpen} onOpenChange={setOthersOpen}>
          {othersOpen && entries.slice(1, visible).map(renderEntry)}
          {othersOpen && entries.length > visible && (
            <Button size="sm" onClick={() => setVisible(n => n + 5)}>{t('group.moreEntries')}</Button>
          )}
        </Disclosure>
      )}
      <p className="m-0">{t('group.impactHint')}</p>
      {impact?.truncated && <p className="m-0">{t('group.impactTruncated')}</p>}
      {group && (
        <Disclosure title={t('group.recovery')} summary={group.ended_at ? (
          <>{t('group.groupEnded')} · {stamp(group.ended_at)}</>
        ) : t('group.ongoing')}>
          {recoveryTimeline}
        </Disclosure>
      )}
    </section>
  );
}
