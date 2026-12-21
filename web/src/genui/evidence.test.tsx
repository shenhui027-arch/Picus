import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { readSnapshot, SnapshotNote, SourceNote } from './evidence';
import { SourceContext } from './source';

it('separates AI values, broken references and computations on one frozen window', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: {
    assistant: { a2ui: { snapshot: '{{source}} snapshot', provenance: {
      unit: 'Unit unverified', model: 'AI illustration', unavailable: 'Source unavailable',
      sum: 'Sum', avg: 'Mean', share: 'Share', filtered: 'Filtered', denominator: 'Denominator {{value}}',
    } } },
    reports: { evidence: { tools: { query_promql: 'Metric query', get_service_overview: 'Service overview' } } },
  } } });
  const source = {
    ref: 'E3', tool: 'query_promql', origin: 'derived', start: 5, end: 10, metric: 'avg', inputs: 2,
    aggregate: 'share', denominator: 20, filter: { cluster: 'prod' }, row_keys: ['prod/api', 'prod/db'],
  };
  const show = (binding?: unknown, rankings?: Record<string, unknown>) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <SourceContext.Provider value={{ stepId: 2, originals: new Map([['safe', 'saved']]), bindings: { saved: binding }, rankings }}>
        <SourceNote componentId="safe" />
      </SourceContext.Provider>
    </I18nextProvider>);
  expect(show()).toContain('AI illustration');
  expect(show(source)).toContain('[E3] Metric query · Mean · Filtered · Share · Denominator 20');
  expect(show({ ...source, filter: undefined, filtered: true })).toContain('Filtered');
  for (const broken of [{ denominator: 0 }, { denominator: undefined }, { ref: 'fake' }, { start: 20 }, { row_keys: ['a', 'a'] }]) {
    expect(show({ ...source, ...broken })).toContain('Source unavailable');
  }
  expect(show(undefined, { bars: { table_id: 'saved', ref: 'E7', end: 300, seconds: 60, rows: [{}] } })).toContain('[E7] Service overview');
  const c = { component: 'Chart', kind: 'pie', id: 'root', query: 'up' };
  const snap = { query: 'up', source: 'Prometheus', start: 0, end: 3600, denominator: 7,
    items: [{ labels: { cluster: 'a' }, points: [[3600000, 4]] }, { labels: { cluster: 'b' }, points: [[3600000, 3]] }] };
  const read = (denominator: number) => readSnapshot({ components: [c], presentation: { version: 1, snapshots: { root: { ...snap, denominator } } } }, c);
  expect(read(8)).toBeUndefined();
  const actual = renderToStaticMarkup(<I18nextProvider i18n={i18n}><SnapshotNote evidence={read(7)} unit="ms" /></I18nextProvider>);
  expect(actual).toContain('Denominator 7');
  expect(actual).toContain('Unit unverified');
});
