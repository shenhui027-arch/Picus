import { useQueries, useQuery } from '@tanstack/react-query';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { ComparisonTable, FactList } from '../../../packages/ui/src/detail.js';
import { formatNumber } from '../../lib/format';
import { fetchApmCoverage, fetchApmEndpoints, type ApmCoverage, type ApmRedRow, type ApmServiceSelector } from '../telemetry/apmApi';
import { formatPercent } from '../telemetry/common';
import type { ImpactEntry } from './api';

const pageSize = 5;
const step = 300;
type Reading = Pick<ApmRedRow, 'labels' | 'requests' | 'error_rate'>;

export function compareEndpoints(before: Reading[], after: Reading[]) {
  // Each response groups one service identity by span_name. Never sum overlapping lists.
  const index = (rows: Reading[]) => new Map(rows.map(row => [row.labels.span_name, row]));
  const left = index(before);
  const right = index(after);
  return [...new Set([...right.keys(), ...left.keys()])].filter(name => name?.trim()).map(name => {
    const current = right.get(name);
    const failures = current?.requests == null || current.error_rate == null
      ? null : Math.round(current.requests * current.error_rate);
    return { name, before: left.get(name), after: current, failures };
  }).sort((a, b) => (b.failures ?? -1) - (a.failures ?? -1)
    || (b.after?.requests ?? -1) - (a.after?.requests ?? -1));
}

type Props = { entry: ImpactEntry; start: number };

export function EntryEndpoints({ entry, start }: Props) {
  const { t } = useTranslation('incidents');
  const [open, setOpen] = useState(false);
  return (
    <details className="incident-impact-endpoints mt-2 text-xs" onToggle={e => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer text-accent-fg">{t('group.endpoints.title')}</summary>
      {open && (entry.namespace?.trim() && entry.environment?.trim()
        ? <EndpointComparison entry={entry} start={start} />
        : <p className="my-1 text-muted">{t('group.endpoints.scope')}</p>)}
    </details>
  );
}

function EndpointComparison({ entry, start }: Props) {
  const { t } = useTranslation('incidents');
  const panel = useId();
  const [selected, select] = useState<string>();
  const [visible, setVisible] = useState(pageSize);
  const selector = { service: entry.path.at(-1)!, namespace: entry.namespace, environment: entry.environment };
  const queries = useQueries({ queries: [start - step, start].map(from => ({
    queryKey: ['telemetry', 'apm', 'endpoints', 'full', selector.service, selector.namespace, selector.environment, from, from + step],
    queryFn: () => fetchApmEndpoints(selector, { start: from, end: from + step }, 'requests', 100),
    staleTime: 20_000,
    retry: false,
  })) });
  const [before, after] = queries;
  const rows = compareEndpoints(before.data?.items ?? [], after.data?.items ?? []);
  const missing = <MissingValue label={t('group.red.missing')} />;
  const sample = (row?: Reading) => row && (
    <>{row.requests == null ? missing : formatNumber(row.requests, { maximumFractionDigits: 0 })}
      <span className="block text-muted">{row.error_rate == null ? missing : formatPercent(row.error_rate)}</span>
    </>
  );
  const heading = (period: string) => <>{period}<span className="block">{t('group.endpoints.sample')}</span></>;
  return (
    <div className="mt-1 space-y-1 tabular-nums">
      {queries.some(q => q.isPending) && <div role="status">{t('group.red.loading')}</div>}
      {queries.map((q, i) => q.isError && (
        <button type="button" key={i} className="block text-accent-fg hover:underline" disabled={q.isFetching}
          onClick={() => void q.refetch()}>{t(i ? 'group.red.after' : 'group.red.before')} · {t('group.red.retry')}</button>
      ))}
      {queries.every(q => q.isSuccess) && !rows.length && <p className="my-1">{t('group.endpoints.empty')}</p>}
      {queries.some(q => q.data?.warnings?.length) && <p className="my-1">{t('group.red.partial')}</p>}
      {queries.some(q => q.data?.truncated) && <p className="my-1">{t('group.endpoints.limited')}</p>}
      {rows.length > 0 && (
        <>
          <p className="my-1 text-muted">{t('group.endpoints.hint')}</p>
          <ComparisonTable aria-label={t('group.endpoints.title')} metric={t('group.endpoints.endpoint')}
            before={heading(t('group.red.before'))} after={heading(t('group.red.after'))}
            change={t('group.endpoints.failures')} missing={missing}
            rows={rows.slice(0, visible).map(row => ({
              key: row.name, before: sample(row.before), after: sample(row.after),
              label: <button type="button" aria-expanded={selected === row.name}
                aria-controls={selected === row.name ? panel : undefined}
                aria-label={t('group.trace.inspect', { name: row.name })}
                className="text-start text-accent-fg hover:underline aria-expanded:underline [overflow-wrap:anywhere]"
                onClick={() => select(selected === row.name ? undefined : row.name)}>{row.name}</button>,
              change: row.failures == null ? null : formatNumber(row.failures),
            }))} />
          {selected && rows.some(row => row.name === selected) && (
            <TraceSample id={panel} selector={{ ...selector, endpoint: selected }} start={start} />
          )}
          {visible < rows.length && (
            <button type="button" className="me-3 text-accent-fg hover:underline" onClick={() => setVisible(n => n + pageSize)}>
              {t('group.endpoints.more', { count: Math.min(pageSize, rows.length - visible) })}
            </button>
          )}
        </>
      )}
      <Link className="inline-block text-accent-fg hover:underline"
        to={`/services/${entry.node_id}?tab=endpoints&from=${start - step}&to=${start + step}`}>{t('group.endpoints.source')}</Link>
    </div>
  );
}

export function traceCounts(data: Pick<ApmCoverage, 'matched_traces' | 'error_traces'>) {
  const { matched_traces: matched, error_traces: errors } = data;
  return matched != null && matched > 0 && errors != null ? { matched, errors } : null;
}

function TraceSample({ id, selector, start }: { id: string; selector: ApmServiceSelector; start: number }) {
  const { t } = useTranslation(['incidents', 'devices', 'telemetry']);
  const query = useQuery({
    queryKey: ['telemetry', 'apm', 'coverage', selector, start, start + step],
    queryFn: () => fetchApmCoverage(selector, { start, end: start + step }),
    staleTime: 30_000,
    retry: false,
  });
  const data = query.data;
  const counts = data && traceCounts(data);
  return (
    <section id={id} className="incident-endpoint-traces space-y-1 border-b border-line py-2" aria-live="polite">
      <h4 className="m-0 font-semibold text-fg">{t('group.trace.title', { name: selector.endpoint })}</h4>
      {query.isPending && <span role="status">{t('group.red.loading')}</span>}
      {query.isError && <button type="button" className="text-accent-fg hover:underline" disabled={query.isFetching}
        onClick={() => void query.refetch()}>{t('group.trace.retry')}</button>}
      {data && (
        <>
          <p className={counts?.errors ? 'text-warn' : 'text-fg'}>
            {counts ? t('group.trace.summary', counts) : t('group.trace.missing')}
          </p>
          <FactList layout="inline" facts={[
            { label: t('devices:history.inspected'), value: data.traces_inspected },
            { label: t('devices:history.incompleteTrace'), value: data.partial_traces },
            { label: t('devices:history.unavailable'), value: data.traces_unavailable },
          ]} />
          {data.downstream.length > 0 && (
            <details>
              <summary className="cursor-pointer text-accent-fg">{t('group.trace.downstream')}</summary>
              <ul className="m-0 list-none p-0">
                {data.downstream.map(item => (
                  <li key={JSON.stringify([item.service, item.connection_type])} className="flex flex-wrap justify-between gap-x-2">
                    <span>{item.service} · {item.connection_type}</span>
                    <span>{t('group.trace.seen', { traces: item.traces })}</span>
                  </li>
                ))}
              </ul>
              {data.downstream_truncated && <p>{t('group.trace.limited')}</p>}
            </details>
          )}
          <p className="text-muted">
            {t(data.search_limit_reached ? 'telemetry:apm.traceMatchesLimited' : 'telemetry:apm.traceMatches', { traces: data.traces_found })}
            {' · '}{t('group.trace.caution')}
          </p>
        </>
      )}
    </section>
  );
}
