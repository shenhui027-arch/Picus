import { useQueries } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { ComparisonTable } from '../../../packages/ui/src/detail.js';
import { formatNumber } from '../../lib/format';
import { fetchApmEndpoints, type ApmRedRow } from '../telemetry/apmApi';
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
              key: row.name, label: row.name, before: sample(row.before), after: sample(row.after),
              change: row.failures == null ? null : formatNumber(row.failures),
            }))} />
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
