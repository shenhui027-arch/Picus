import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../ui';
import { fullCatalog } from './basicCatalog';
import { ChartView } from '../app/genui/ChartView';
import { A2uiReplyContext } from './context';
import { BarList, Sparkline } from './figures';
import type { FollowupRef } from './followup';
import type { UiArgs } from './format';
import { LinkedFigures, useLinkedRows } from './linked';
import { projectPanels } from './panels';
import { SourceContext } from './source';

const items = [{ label: 'api', value: 4 }, { label: 'jobs', value: 12 }];
const table = { id: 'detail', component: 'Table', columns: ['rank', 'host', 'ms'], rows: [[1, 'jobs', 12], [2, 'api', 4]] };
const bars = { id: 'top-hosts', component: 'BarList', items };
const donut = { id: 'share', component: 'Chart', kind: 'donut', items };
const group = (nodes: UiArgs['components']) => [{ id: 'root', component: 'Column', children: nodes.map(c => c.id) }, ...nodes];
const step = (id: number, args: UiArgs) => ({ id, seq: id, arguments: args });
const base = { message_id: 13, step_id: 41 };
const selected: FollowupRef = { ...base, kind: 'table', component_id: 'detail', rows: [0] };

function Rows() {
  return <output>{[...useLinkedRows('detail')].join(',')}</output>;
}

async function render(args: UiArgs, refs: FollowupRef[]) {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, reports: {} } } });
  const onSelect = vi.fn(), onAction = vi.fn();
  const panels = projectPanels([step(41, args)], fullCatalog);
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider>
        <A2uiReplyContext.Provider value={{ messageId: 13, selections: refs.map(ref => ({ ref, label: '' })), onSelect, onAction }}>
          <LinkedFigures panels={panels}>
            <SourceContext.Provider value={{ stepId: 41, originals: new Map([['_picus_0', 'top-hosts']]) }}>
              <BarList componentId="_picus_0" items={items} />
              <ChartView componentId="share" kind="donut" items={items} />
              <Rows />
            </SourceContext.Provider>
          </LinkedFigures>
        </A2uiReplyContext.Provider>
      </TooltipProvider>
    </I18nextProvider>,
  );
  expect(onSelect).not.toHaveBeenCalled();
  expect(onAction).not.toHaveBeenCalled();
  return html;
}

it('links the saved indices in both directions after sorting, without selecting a peer', async () => {
  const args = { components: group([bars, table, donut]) };
  const html = await render(args, [selected]);
  expect(html).toMatch(/<li[^>]*data-figure-target="1"[^>]*aria-pressed="false"[^>]*data-linked="true"/);
  expect(html).toMatch(/<li[^>]*aria-checked="false"[^>]*data-linked="true"[^>]*>.*?jobs/);
  expect(html).not.toContain('data-figure-picked=');
  const ref: FollowupRef = { ...base, kind: 'component', component_id: 'top-hosts', field: 'items', rows: [0] };
  expect(await render(args, [ref])).toContain('<output>1</output>');
  expect(await render(args, [])).not.toContain('data-linked=');
});

it('uses the server ranking binding and ignores ambiguous, conflicting and stale matches', async () => {
  const components = group([bars, table, { ...table, id: 'other' }, donut]);
  const presentation = { version: 1 as const, snapshots: {}, service_rankings: { 'top-hosts': { table_id: 'detail' } } };
  expect(await render({ components, presentation }, [selected])).toMatch(/data-figure-target="1"[^>]*data-linked="true"/);
  expect(await render({ components }, [selected])).not.toContain('data-linked=');
  expect(await render({ components, presentation: { ...presentation, ranking_conflicts: ['detail'] } }, [selected])).not.toContain('data-linked=');
  const different = { ...table, rows: [[1, 'jobs', 11], [2, 'api', 4]] };
  expect(await render({ components: group([bars, different]) }, [selected])).not.toContain('data-linked=');
  expect(await render({ components, presentation }, [{ ...selected, step_id: 42 }, { ...selected, message_id: 14 }])).not.toContain('data-linked=');
});

it('does not infer a shared reading from rank numbers or incompatible units', async () => {
  const ref: FollowupRef = { ...base, kind: 'component', component_id: 'top-hosts', field: 'items', rows: [0] };
  const link = async (unit: string, title: string, metric: number[], values: number[]) => {
    const chart = { ...bars, unit, items: items.map(({ label }, i) => ({ label, value: values[i] })) };
    const rows = items.map(({ label }, i) => [i + 1, label, metric[i]]);
    const detail = { ...table, rows, columns: ['rank', 'service', title] };
    const html = await render({ components: group([chart, detail]) }, [ref]);
    return html.match(/<output>(.*?)<\/output>/)?.[1];
  };
  expect([
    await link('ms', 'Latency (ms)', [400, 900], [1, 2]),
    await link('ms', 'Latency (s)', [4, 12], [4, 12]),
    await link('s', 'ms', [4, 12], [4, 12]),
    await link('ratio', 'Error rate (%)', [0.25, 0.12], [0.25, 0.12]),
    await link('ratio', 'Error rate (%)', [25, 12], [0.25, 0.12]),
  ]).toEqual(['', '', '', '', '0']);
});

it('projects only observed windows into compatible saved metrics of the same reply', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const metric = (id: number, source: string, points: (number | null)[][], cluster = 'prod') => {
    const query = 'metric' + id;
    return step(id, {
      components: [{ id: 'root', component: 'Sparkline', query, range: '15m' }],
      presentation: { version: 1, snapshots: { root: { start: 0, end: 900, query, source, items: [{ labels: { cluster }, points }] } } },
    });
  };
  const points = [[0, 1], [90000, 4], [180000, 8], [900000, 3]];
  const panels = projectPanels([metric(41, 'A', points), metric(42, 'A', points), metric(43, 'B', points), metric(45, 'A', points, 'test'),
    metric(44, 'A', [[0, 1], [90000, null], [900000, 2]])], fullCatalog);
  const ref: FollowupRef = { ...base, component_id: 'root', kind: 'chart', from_ms: 90000, to_ms: 180000 };
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <A2uiReplyContext.Provider value={{ messageId: 13, selections: [{ ref, label: '' }], onSelect: vi.fn() }}>
        <LinkedFigures panels={panels}>
          {panels.map(panel => (
            <SourceContext.Provider key={panel.id} value={{ stepId: panel.id, originals: new Map() }}>
              <Sparkline componentId="root" query={'metric' + panel.id} evidence={panel.evidence.get('root')} />
            </SourceContext.Provider>
          ))}
        </LinkedFigures>
      </A2uiReplyContext.Provider>
    </I18nextProvider>,
  );
  expect(html.match(/data-linked="true"/g)).toHaveLength(1);
  expect(html).toMatch(/data-linked="true"[^>]*left:10%;width:10%/);
});

it('joins saved object keys in original order, rejecting damaged or unrelated bindings', async () => {
  const binding = { ref: 'E4', tool: 'query', row_keys: ['host:1', 'host:2'] };
  const project = (other: typeof binding) => render({
    components: group([table, bars, donut]),
    presentation: { version: 1, snapshots: {}, bindings: { detail: binding, 'top-hosts': other } },
  }, [selected]);
  // Localized labels can differ. Only the overlapping object is linked, never the unbound donut.
  const html = await project({ ...binding, row_keys: ['host:3', 'host:1'] });
  expect(html).toMatch(/data-figure-target="1"[^>]*data-linked="true"/);
  expect(html.match(/data-linked="true"/g)).toHaveLength(1);
  for (const patch of [{ ref: 'E5' }, { tool: 'query_other' }, { row_keys: ['host:1'] }, { row_keys: ['host:1', 'host:1'] }]) {
    expect(await project({ ...binding, ...patch })).not.toContain('data-linked=');
  }
});

it('keeps legacy tables separate when distinct sections have equal values', async () => {
  const sections = [
    { id: 'east', component: 'Section', title: 'East', children: [table.id] },
    { id: 'west', component: 'Section', title: 'West', children: [bars.id] },
  ];
  expect(await render({ components: [...group(sections), table, bars] }, [selected])).not.toContain('data-linked=');
  const scoped = { ...table, columns: [...table.columns, 'Cluster'], rows: table.rows.map(row => [...row, 'east']) };
  expect(await render({ components: group([scoped, bars]) }, [selected])).not.toContain('data-linked=');
});
