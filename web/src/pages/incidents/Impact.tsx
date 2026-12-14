import { useQuery } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { ComparisonTable, Disclosure, Timeline, TimelineItem } from '../../../packages/ui/src/detail.js';
import { Segmented } from '../../ui/Segmented';
import { formatDateTime, formatNumber } from '../../lib/format';
import { fetchApmLatency, type ApmLatencyResult } from '../telemetry/apmApi';
import { formatDuration, formatPercent, formatUnit } from '../telemetry/common';
import type { ImpactEntry, IncidentGroup } from './api';
import { useIncidentOrigin } from './origin';
import { formatTime } from './time';

export function impactEntries(impact: IncidentGroup['impact']) {
  if (!impact) return [];
  return (impact.entries ?? [impact]).filter(e => e.member > 0 && e.path?.length && e.path.every(node => node.trim()));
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

function EntryMetrics({ entry, start, end, timezone }: { entry: ImpactEntry; start: number; end?: number; timezone?: string }) {
  const { t } = useTranslation('incidents');
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<'start' | 'end'>('start');
  const compareEnd = end != null && mode === 'end';
  const anchor = compareEnd ? end : start;
  const selector = { service: entry.path.at(-1)!, namespace: entry.namespace, environment: entry.environment };
  const [now, setNow] = useState(Date.now);
  const readyAt = (anchor + step) * 1000;
  const complete = readyAt <= now;
  useEffect(() => {
    if (!open || complete) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, readyAt - Date.now()));
    return () => clearTimeout(timer);
  }, [open, complete, readyAt]);
  const metrics = (from: number, to: number) => ({
    queryKey: ['telemetry', 'apm', 'impact', selector, from, to],
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, { start: from, end: to }, { step, summary: false }),
    staleTime: 60_000,
    retry: false,
  });
  const base = useQuery({ ...metrics(start - step, start + step), enabled: open && complete });
  const later = useQuery({ ...metrics(anchor, anchor + step), enabled: open && complete && compareEnd && base.isSuccess });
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
        title={t('group.red.source', { service: selector.service, date, period })}>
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
          <ComparisonTable aria-label={t('group.red.title')} metric={t('group.red.metric')}
            before={source(t('group.red.before'), start - step)}
            after={source(t(compareEnd ? 'group.red.ended' : 'group.red.after'), anchor)}
            change={t('group.red.change')} missing={<MissingValue label={t('group.red.missing')} />} rows={rows} />
          <div className="flex flex-wrap gap-x-3 text-xs text-muted">
            {comparison.data?.source && <span>{comparison.data.source}</span>}
            {rows.some(item => item.change == null) && <span>{t('group.red.incomplete')}</span>}
            {Boolean(base.data?.warnings?.length || comparison.data?.warnings?.length) && <span>{t('group.red.partial')}</span>}
          </div>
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
};

export function GroupImpact({ impact, current, group, timezone, resolved, manual }: GroupImpactProps) {
  const { t } = useTranslation('incidents');
  const origin = useIncidentOrigin();
  const [othersOpen, setOthersOpen] = useState(false);
  const entries = impactEntries(impact);
  const start = group && Math.floor(Date.parse(group.started_at) / 1000);
  const ended = group?.ended_at ? Math.floor(Date.parse(group.ended_at) / 1000) : undefined;
  const stamp = (iso: string) => <time dateTime={iso} title={formatDateTime(iso, timezone)}>{formatTime(iso, timezone)}</time>;
  const renderEntry = (entry: ImpactEntry) => {
    const { path, node_id: node, member } = entry;
    const label = t('group.impactMember', { id: member });
    return (
      <div className="incident-impact-entry space-y-1 py-1" key={node ?? JSON.stringify([member, path])}>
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
          <EntryMetrics entry={entry} start={start} end={ended != null && ended >= start ? ended : undefined} timezone={timezone} />
        )}
      </div>
    );
  };
  return (
    <section aria-label={t('group.impactPath')} className="incident-impact space-y-1 py-1 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
      {entries.length ? (
        <>
          <h2 className="m-0 text-sm font-semibold text-fg">{t(impact?.truncated ? 'group.impactAtLeast' : 'group.impactCount', { count: entries.length })}</h2>
          {renderEntry(entries[0])}
          {entries.length > 1 && (
            <Disclosure title={t('group.impactMore', { count: entries.length - 1 })} open={othersOpen} onOpenChange={setOthersOpen}>
              {othersOpen && entries.slice(1).map(renderEntry)}
            </Disclosure>
          )}
          <p className="m-0">{t('group.impactHint')}</p>
        </>
      ) : <p className="m-0">{t('group.impactUnknown')}</p>}
      {impact?.truncated && <p className="m-0">{t('group.impactTruncated')}</p>}
      {group && (
        <Disclosure title={t('group.recovery')} summary={group.ended_at ? stamp(group.ended_at) : t('group.ongoing')}>
          <Timeline>
            <TimelineItem time={stamp(group.started_at)}>{t('group.started')}</TimelineItem>
            {resolved && <TimelineItem time={stamp(resolved)}>{t(manual ? 'group.marked' : 'group.resolved')}</TimelineItem>}
            <TimelineItem time={group.ended_at && stamp(group.ended_at)}>{t(group.ended_at ? 'group.ended' : 'group.ongoing')}</TimelineItem>
          </Timeline>
        </Disclosure>
      )}
    </section>
  );
}
