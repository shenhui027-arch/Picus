import type { ComponentProps, ReactElement } from 'react';
import { renderToString } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { CheckList, ComparisonTable, DetailGrid, DetailHeader, Disclosure, EvidencePanel, FactList, GroupSummary, MissingValue, PicusProvider, PropagationGraph, SeriesLegend, Timeline, TimelineItem } from '../src/index.js';

it('keeps linked values paired with their terms and omits an empty summary', () => {
  expect(renderToString(<FactList facts={[]} />)).toBe('');
  const html = renderToString(<FactList aria-label="Context" layout="inline" facts={[
    { label: 'Primary', value: <a href="/events/7">#7</a> }, { label: 'Active', value: 0 },
  ]} />);
  expect(html).toContain('aria-label="Context"');
  expect(html).toContain('<dt>Primary</dt><dd><a href="/events/7">#7</a></dd>');
  expect(html).toContain('<dt>Active</dt><dd>0</dd>');
});

it('names each evidence region from its heading and preserves zero values, missing values and actions', () => {
  const html = renderToString(
    <GroupSummary title={<a href="/incidents/7">Queue</a>} count={0} actions={<button>Open members</button>}>
      <EvidencePanel title="Metrics" headingLevel={2}
        facts={[{ label: 'Failures', value: 0 }, { label: 'Latency', value: <MissingValue label="No samples" /> }]}
        actions={<button>Inspect source</button>} />
      <EvidencePanel title="Logs" facts={[]} />
    </GroupSummary>,
  );
  const ids = Array.from(html.matchAll(/<section aria-labelledby="([^"]+)"/g), match => match[1]);
  expect(new Set(ids).size).toBe(2);
  expect(html).toContain(`<h2 id="${ids[0]}">Metrics</h2>`);
  expect(html).toContain(`<h3 id="${ids[1]}">Logs</h3>`);
  expect(html).toContain('<a href="/incidents/7">Queue</a>');
  expect(html).toContain('<button>Open members</button>');
  expect(html).toContain('<dt>Failures</dt><dd>0</dd>');
  expect(html.match(/<dl /g)).toHaveLength(1);
  expect(html).toContain('aria-hidden="true">—</span>');
  expect(html).toContain('>No samples</span>');
  expect(html).toContain('<button>Inspect source</button>');
});

it('server-renders independent scopes with accessible disclosures and local control ids', () => {
  const html = renderToString(
    <PicusProvider theme="dark" density="compact">
      <DetailHeader title="A" metadata={0} />
      <Disclosure title="A" defaultOpen><Timeline><TimelineItem time="15:41">A</TimelineItem></Timeline></Disclosure>
      <PicusProvider theme="light">
        <DetailHeader title="B" headingLevel={2} />
        <Disclosure title="B" open={false}>B</Disclosure>
      </PicusProvider>
    </PicusProvider>,
  );
  expect(html).toContain('data-picus-theme="dark" data-picus-density="compact"');
  expect(html).toContain('data-picus-theme="light" data-picus-density="comfortable"');
  expect(html).toContain('<h2>B</h2>');
  const controls = Array.from(html.matchAll(/aria-expanded="(true|false)" aria-controls="([^"]+)"/g));
  expect(controls.map(match => match[1])).toEqual(['true', 'false']);
  expect(controls[0][2]).not.toBe(controls[1][2]);
  for (const [, , id] of controls) expect(html).toContain(`id="${id}"`);
  expect(html).toContain('<div hidden=""');
});

it('isolates a series and restores all when its pressed legend is activated again', () => {
  const onChange = vi.fn();
  const items = [{ value: 'a', label: 'A', color: 'currentColor' }, { value: 'b', label: 'B', color: 'currentColor' }];
  const legend = SeriesLegend({ label: 'Latency', items, value: 'a', onChange });
  const buttons = legend.props.children as ReactElement<ComponentProps<'button'>>[];
  expect(buttons.map(button => button.props['aria-pressed'])).toEqual([true, false]);
  buttons[1].props.onClick?.({} as never);
  buttons[0].props.onClick?.({} as never);
  expect(onChange.mock.calls).toEqual([['b'], [null]]);
});

it('distinguishes missing observations from zeroes in a named inspection', () => {
  expect(renderToString(<CheckList items={[]} />)).toBe('');
  expect(renderToString(<DetailGrid fields={[]} missing="Unavailable" />)).toBe('');
  const html = renderToString(
    <CheckList aria-label="Collection" items={[{
      key: 'ports', label: 'Port mapping', status: 'Partial',
      detail: <DetailGrid missing="Unavailable" fields={[
        { label: 'Published', value: 0, note: 'TCP' }, { label: 'Exposed', value: null, fullWidth: true },
      ]} />,
    }]} />,
  );
  expect(html).toContain('aria-label="Collection"');
  expect(html).toContain('>Partial<');
  expect(html).toContain('<dd>0<div');
  expect(html).toContain('>TCP<');
  expect(html.match(/Unavailable/g)).toHaveLength(1);
});

it('associates both periods with their metric and preserves measured zero', () => {
  const html = renderToString(<ComparisonTable metric="Metric" before="Before" after="After" missing="Unknown"
    rows={[{ key: 'rps', label: 'RPS', before: 0, after: null }]} />);
  expect(html).toContain('<th scope="row">RPS</th><td>0</td><td>Unknown</td>');
  expect(html.match(/scope="col"/g)).toHaveLength(3);
});

it('shows an optional change column with zero and unavailable changes kept distinct', () => {
  const html = renderToString(<ComparisonTable metric="Metric" before="Before" after="After" change="Change" missing="Unknown"
    rows={[
      { key: 'rps', label: 'RPS', before: 3, after: 3, change: 0 },
      { key: 'errors', label: 'Errors', before: null, after: 0 },
    ]} />);
  expect(html).toContain('<th scope="col">Change</th>');
  expect(html).toContain('<td>3</td><td>3</td><td>0</td>');
  expect(html).toContain('<td>Unknown</td><td>0</td><td>Unknown</td>');
});

it('counts distinct paths by node identity, preserving loops, order and endpoint links', () => {
  const labels = {
    'aria-label': 'Propagation',
    pathLabel: (n: number) => `Route ${n}`,
    sharedLabel: (n: number) => `Shared by ${n}`,
  };
  expect(renderToString(<PropagationGraph {...labels} paths={[{ key: 'empty', nodes: [] }]} />)).toBe('');
  const db = { key: 'db', label: <a href="/db">Primary</a> };
  const html = renderToString(<PropagationGraph {...labels} paths={[
    { key: 'a', nodes: [db, { key: 'x', label: 'Worker' }, db] },
    { key: 'b', nodes: [db, { key: 'y', label: 'Worker' }, { key: 'api', label: <a href="/api">API</a> }] },
  ]} />);
  expect(html.match(/Shared by 2/g)).toHaveLength(3);
  expect(html.match(/href="\/db"/g)).toHaveLength(3);
  expect(html.match(/aria-pressed="false"/g)).toHaveLength(2);
  expect(html).toMatch(/Route 1.*Primary.*Worker.*Primary.*Route 2.*Primary.*Worker.*href="\/api"/);
});

it('mounts only the visible paths while counting shared nodes across all pages', () => {
  const paths = Array.from({ length: 1000 }, (_, i) => ({
    key: String(i), nodes: [{ key: 'db', label: 'Primary' }, { key: String(i), label: 'Gateway' }],
  }));
  const html = renderToString(<PropagationGraph aria-label="Impact" paths={paths} pageSize={3}
    previousLabel="Earlier" nextLabel="Later" pathLabel={n => `Route ${n}`} sharedLabel={n => `Shared by ${n}`} />);
  expect(html.match(/Shared by 1000/g)).toHaveLength(3);
  expect(html.match(/aria-pressed="false"/g)).toHaveLength(3);
  expect(html).toContain('aria-label="Earlier"');
  expect(html).toContain('aria-label="Later"');
  expect(html).not.toContain('Route 4');
});
