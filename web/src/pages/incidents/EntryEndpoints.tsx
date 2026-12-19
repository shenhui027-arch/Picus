import { useQueries, useQuery } from '@tanstack/react-query';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { ComparisonTable, FactList } from '../../../packages/ui/src/detail.js';
import { HorizontalBarChart } from '../../ui';
import { formatNumber, formatPercent } from '../../lib/format';
import { fetchApmCoverage, fetchApmEndpoints, type ApmCoverage, type ApmRedRow, type ApmServiceSelector } from '../telemetry/apmApi';
import type { ImpactEntry } from './api';
import { DownstreamSamples } from './DownstreamSamples';

const pageSize = 5;
const step = 300;
const minimum = 100;
type Reading = Pick<ApmRedRow, 'labels' | 'requests' | 'error_rate'>;

function estimate(row?: Reading) {
  return row?.requests == null || row.error_rate == null
    ? null : { requests: row.requests, rate: row.error_rate, failures: Math.round(row.requests * row.error_rate) };
}

export function compareEndpoints(before: Reading[], after: Reading[]) {
  // Each response groups one service identity by span_name. Never sum overlapping lists.
  const index = (rows: Reading[]) => new Map(rows.map(row => [row.labels.span_name, row]));
  const left = index(before);
  const right = index(after);
  return [...new Set([...right.keys(), ...left.keys()])].filter(name => name?.trim()).map(name => {
    const prior = left.get(name);
    const current = right.get(name);
    const base = estimate(prior);
    const next = estimate(current);
    const low = base && next && Math.min(base.requests, next.requests) < minimum;
    const change = base && next && !low ? {
      failures: next.failures - base.failures,
      requests: Math.round(next.requests) - Math.round(base.requests),
      points: (next.rate - base.rate) * 100,
    } : null;
    return {
      name, before: prior, after: current, baseline: base?.failures ?? null, failures: next?.failures ?? null,
      reason: !base ? 'noBaseline' : !next ? 'noCurrent' : low ? 'low' : null, change,
    };
  }).sort((a, b) => (b.failures ?? -1) - (a.failures ?? -1)
    || (b.after?.requests ?? -1) - (a.after?.requests ?? -1)
    || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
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
  const pending = queries.some(q => q.isPending);
  const rows = pending ? [] : compareEndpoints(before.isSuccess ? before.data.items : [], after.isSuccess ? after.data.items : []);
  const missing = <MissingValue label={t('group.red.missing')} />;
  const sample = (row: Reading | undefined, failures: number | null) => row && (
    <>
      <strong className="block text-fg">{failures == null ? missing : formatNumber(failures)}</strong>
      <span className="block text-muted">{row.requests == null ? missing : formatNumber(Math.round(row.requests))}</span>
      <span className="block text-muted">{row.error_rate == null ? missing : formatPercent(row.error_rate)}</span>
    </>
  );
  const signed = (value: number) => formatNumber(value, { signDisplay: 'exceptZero', maximumFractionDigits: 2 });
  const heading = (period: string) => (
    <>{period}<span className="block">{t('group.endpoints.failures')}</span>
      <span className="block">{t('group.endpoints.sample')}</span></>
  );
  return (
    <div className="mt-1 space-y-1 tabular-nums">
      {pending && <div role="status">{t('group.red.loading')}</div>}
      {queries.map((q, i) => q.isError && (
        <button type="button" key={i} className="block text-accent-fg hover:underline" disabled={q.isFetching}
          onClick={() => void q.refetch()}>{t(i ? 'group.red.after' : 'group.red.before')} · {t('group.red.retry')}</button>
      ))}
      {queries.every(q => q.isSuccess) && !rows.length && <p className="my-1">{t('group.endpoints.empty')}</p>}
      {queries.some(q => q.data?.warnings?.length) && <p className="my-1">{t('group.red.partial')}</p>}
      {queries.some(q => q.data?.truncated) && <p className="my-1">{t('group.endpoints.limited')}</p>}
      {rows.length > 0 && (
        <>
          <p className="my-1 text-muted">{t('group.endpoints.hint')} {t('group.red.estimateNote')}</p>
          {(() => {
            const deltaItems = rows
              .filter(r => r.change !== null)
              .sort((a, b) => Math.abs(b.change!.failures) - Math.abs(a.change!.failures))
              .slice(0, 8)
              .map(r => {
                const delta = r.change!.failures;
                return {
                  key: r.name,
                  label: r.name,
                  value: delta,
                  tone: delta > 0 ? ('bad' as const) : delta < 0 ? ('ok' as const) : ('neutral' as const),
                  detail: `${signed(delta)} (${t('group.red.points', { value: signed(r.change!.points) })})`,
                };
              });
            return deltaItems.length > 0 ? (
              <div className="my-2">
                <HorizontalBarChart
                  sourceKey={`incident-endpoints-${entry.node_id ?? selector.service}-${start}`}
                  ariaLabel={t('charts.endpointDelta')}
                  title={t('charts.endpointDelta')}
                  items={deltaItems}
                  onItemClick={name => select(selected === name ? undefined : name)}
                />
              </div>
            ) : null;
          })()}
          <ComparisonTable aria-label={t('group.endpoints.title')} metric={t('group.endpoints.endpoint')}
            before={heading(t('group.red.before'))} after={heading(t('group.red.after'))}
            change={heading(t('group.red.change'))} missing={missing}
            rows={rows.slice(0, visible).map(row => ({
              key: row.name, before: sample(row.before, row.baseline), after: sample(row.after, row.failures),
              label: <button type="button" aria-expanded={selected === row.name}
                aria-controls={selected === row.name ? panel : undefined}
                aria-label={t('group.trace.inspect', { name: row.name })}
                className="min-h-8 text-start text-accent-fg hover:underline aria-expanded:underline [overflow-wrap:anywhere]"
                onClick={() => select(selected === row.name ? undefined : row.name)}>{row.name}</button>,
              change: row.change ? (
                <>
                  <strong className="block text-fg">{signed(row.change.failures)}</strong>
                  <span className="block font-normal text-muted">{signed(row.change.requests)}</span>
                  <span className="block font-normal text-muted">{t('group.red.points', { value: signed(row.change.points) })}</span>
                </>
              ) : <span className="font-normal text-muted">{t(`group.endpoints.${row.reason}`, { minimum })}</span>,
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
    <section id={id} className="incident-endpoint-traces [overflow-wrap:anywhere] space-y-1 border-b border-line py-2" aria-live="polite">
      <h4 className="m-0 font-semibold text-fg">{t('group.trace.title', { name: selector.endpoint })}</h4>
      {query.isPending && <span role="status">{t('group.red.loading')}</span>}
      {query.isError && <button type="button" className="text-accent-fg hover:underline" disabled={query.isFetching}
        onClick={() => void query.refetch()}>{t('group.trace.retry')}</button>}
      {data && (
        <>
          <p className={counts?.errors ? 'text-warn' : 'text-fg'}>
            {counts ? t('group.trace.summary', counts) : t('group.trace.missing')}
            {counts && !!data.unknown_entry_traces && <> · {t('group.trace.unknownEntry', { count: data.unknown_entry_traces })}</>}
          </p>
          <FactList layout="inline" facts={[
            { label: t('devices:history.inspected'), value: data.traces_inspected },
            { label: t('devices:history.incompleteTrace'), value: data.partial_traces },
            { label: t('devices:history.unavailable'), value: data.traces_unavailable },
          ]} />
          <DownstreamSamples data={data} />
          <p className="text-muted">
            {t(data.search_limit_reached ? 'telemetry:apm.traceMatchesLimited' : 'telemetry:apm.traceMatches', { traces: data.traces_found })}
            {' · '}{t('group.trace.caution')}
          </p>
        </>
      )}
    </section>
  );
}
