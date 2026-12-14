import { useQuery } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { ComparisonTable, Disclosure, Timeline, TimelineItem } from '../../../packages/ui/src/detail.js';
import { formatDateTime } from '../../lib/format';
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

function EntryMetrics({ entry, start, timezone }: { entry: ImpactEntry; start: number; timezone?: string }) {
  const { t } = useTranslation('incidents');
  const [open, setOpen] = useState(false);
  const selector = { service: entry.path.at(-1)!, namespace: entry.namespace, environment: entry.environment };
  const range = { start: start - step, end: start + step };
  const [now, setNow] = useState(Date.now);
  const complete = range.end * 1000 <= now;
  useEffect(() => {
    if (!open || complete) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, range.end * 1000 - Date.now()));
    return () => clearTimeout(timer);
  }, [open, complete, range.end]);
  const query = useQuery({
    queryKey: ['telemetry', 'apm', 'impact', selector, start],
    enabled: open && complete,
    queryFn: () => fetchApmLatency({ kind: 'service', selector }, range, { step, summary: false }),
    staleTime: 60_000,
    retry: false,
  });
  const before = query.data && redSample(query.data, start);
  const after = query.data && redSample(query.data, range.end);
  const period = (from: number, to: number) => [from, to].map(seconds => formatDateTime(seconds * 1000, timezone,
    { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })).join('–');
  const row = (key: 'rps' | 'errors' | 'latency', format: (value: number) => string) => ({
    key, label: t(`group.red.${key}`),
    before: before?.[key] == null ? null : format(before[key]),
    after: after?.[key] == null ? null : format(after[key]),
  });
  return (
    <Disclosure title={t('group.red.title')} open={open} onOpenChange={setOpen}>
      {!complete ? <span>{t('group.red.wait')}</span> : query.isError ? (
        <button type="button" className="text-accent-fg hover:underline" onClick={() => void query.refetch()}>{t('group.red.retry')}</button>
      ) : !query.data ? <span role="status">{t('group.red.loading')}</span> : (
        <>
          <ComparisonTable aria-label={t('group.red.title')} metric={t('group.red.metric')}
            before={<>{t('group.red.before')}<br />{period(range.start, start)}</>}
            after={<>{t('group.red.after')}<br />{period(start, range.end)}</>}
            missing={<MissingValue label={t('group.red.missing')} />}
            rows={[row('rps', value => formatUnit(value, 'rps')), row('errors', formatPercent), row('latency', formatDuration)]} />
          {Boolean(query.data.warnings?.length) && <span>{t('group.red.partial')}</span>}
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
        {path.length > 1 && <div className="text-fg">{path.join(' → ')}</div>}
        {node != null && node > 0 && start != null && start > step && <EntryMetrics entry={entry} start={start} timezone={timezone} />}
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
