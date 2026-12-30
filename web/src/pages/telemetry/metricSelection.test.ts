import { QueryClient, QueryObserver } from '@tanstack/react-query';
import { expect, it, vi } from 'vitest';
import { createSelection } from '../../../packages/ui/src/chartSelection';
import { maxFollowups, pageAttachment } from '../../genui/selection';
import { metricPanelQuery, metricSelection } from './metricSelection';
import type { MetricPanel } from './metricsApi';

vi.mock('../../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

it('keeps overlapping host samples and a concurrent PromQL card separate through a five-second host switch', async () => {
  const client = new QueryClient();
  const panel: MetricPanel = { id: 'cpu', title: 'CPU', query: 'cpu{$sel}', unit: 'percent', legend: '{{host}}' };
  const a = metricPanelQuery(panel, { name: 'A', selector: 'host="A"' }, { start: 100, end: 300 }, 0);
  const b = metricPanelQuery(panel, { name: 'B', selector: 'host="B"' }, { start: 200, end: 400 }, 0);
  const adhoc = metricPanelQuery({ ...panel, id: 'query', query: 'sum(bytes)', unit: 'bytes' }, undefined, { start: 200, end: 400 }, 0);
  const store = createSelection(maxFollowups, () => ({ captured_ms: 1, subject: { kind: 'metric_query', id: adhoc.query, name: adhoc.query } }));
  const pick = ({ unit, selection, series }: ReturnType<typeof a.options.select>) => {
    const [at, value] = series[0].points[0];
    store.select(selection.source, {
      key: '240000:260000', range: [240000, 260000], axis: 'time', label: series[0].name, detail: panel.title,
      filters: selection.filters, unit, samples: [{ at, value, series: series[0].name, unit }],
    }, false, undefined, '/explore', selection.capture);
  };
  vi.useFakeTimers();
  vi.stubGlobal('fetch', async (path: string) => {
    const query = new URL(path, 'http://localhost').searchParams.get('query');
    if (query === 'cpu{host="B"}') await new Promise(resolve => setTimeout(resolve, 5000));
    const [host, value] = query === 'cpu{host="A"}' ? ['A', 11] : query === 'cpu{host="B"}' ? ['B', 22] : ['sum', 33];
    return Response.json({ source: 'prom-' + host, step: 15, items: [{ labels: { host }, points: [[250000, value]] }] });
  });
  const observer = new QueryObserver(client, a.options);
  const unsubscribe = observer.subscribe(() => {});
  try {
    await client.fetchQuery(a.options);
    const old = observer.getCurrentResult().data!;
    pick(old);
    observer.setOptions(b.options);
    const pending = client.fetchQuery(b.options);
    vi.advanceTimersByTime(4999);
    expect(observer.getCurrentResult().data).toBeUndefined();
    const top = adhoc.options.select(await client.fetchQuery(adhoc.options));
    pick(top);
    vi.advanceTimersByTime(1);
    await pending;
    const current = observer.getCurrentResult().data!;
    expect(store.items(current.selection.source, '/explore', current.selection.capture)).toEqual([]);
    pick(current);
    const pages = store.snapshot().map(entry => pageAttachment('/explore', entry).page);
    const iso = (seconds: number) => new Date(seconds * 1000).toISOString();
    expect(pages).toMatchObject([
      { subject: { id: '{host="A"}', name: 'A', from: iso(100), to: iso(300) },
        filters: { query: 'cpu{host="A"}', data_source: 'prom-A', query_start_ms: '100000', query_end_ms: '300000' },
        unit: 'percent', samples: [{ value: 11, unit: 'percent' }] },
      { subject: { id: 'sum(bytes)', from: iso(200), to: iso(400) },
        filters: { query: 'sum(bytes)', data_source: 'prom-sum' }, unit: 'bytes', samples: [{ value: 33, unit: 'bytes' }] },
      { subject: { id: '{host="B"}', name: 'B', from: iso(200), to: iso(400) },
        filters: { query: 'cpu{host="B"}', data_source: 'prom-B' }, unit: 'percent', samples: [{ value: 22, unit: 'percent' }] },
    ]);
    for (const page of pages) expect(page).toMatchObject({ from_ms: 240000, to_ms: 260000, samples: [{ at: 250000 }] });
    expect(new Set(pages.map(page => page.filters?.sample_version)).size).toBe(3);
    store.clearSource(current.selection.source, '/explore', current.selection.capture);
    expect(store.snapshot().map(entry => entry.capture?.subject?.name)).toEqual(['A', 'sum(bytes)']);
  } finally {
    unsubscribe();
    client.clear();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  }
});

it('keeps both response identities on an anomaly overlay and distinguishes refreshes of the same window', () => {
  const reading = { items: [], source: 'metrics', query: 'cpu', range: { start: 1, end: 2 }, step: 15, version: 'v1', warnings: [], total: 0 };
  const upper = { ...reading, query: 'cpu_upper', version: 'v2' };
  const first = metricSelection('anomaly', 'percent', reading, undefined, upper).selection;
  const refreshed = metricSelection('anomaly', 'percent', reading, undefined, { ...upper, version: 'v3' }).selection;
  expect(first.filters).toMatchObject({ query: 'cpu', sample_version: 'v1', upper_query: 'cpu_upper', upper_sample_version: 'v2' });
  expect(first.source).not.toBe(refreshed.source);
});
