import { expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import { prepareSurface, rendererSurface } from './surface';

it('stacks compound sections while fitting the plots inside each section to the available width', () => {
  const chart = { component: 'Chart', kind: 'bar', items: [{ label: 'cpu', value: 42 }] };
  const panel = prepareSurface({ components: [
    { id: 'root', component: 'Summary', title: 'Hosts', children: ['grid'] },
    { id: 'grid', component: 'Grid', children: ['left', 'right'] },
    { id: 'left', component: 'Section', title: 'CPU', children: ['plot-group'] },
    { id: 'plot-group', component: 'Column', children: ['a', 'b'] },
    { id: 'right', component: 'Section', title: 'Events', children: ['events'] },
    { id: 'events', component: 'Timeline', items: [{ time: '10:00', title: 'Recovered' }] },
    { ...chart, id: 'a' }, { ...chart, id: 'b' },
  ] }, fullCatalog)!;
  expect(panel.partial).toBe(false);
  const { render, modes, names } = rendererSurface(panel.args);
  expect(modes.get('root')).toBe('stack');
  expect(modes.get('grid')).toBe('stack');
  const group = names.get('plot-group')!;
  expect(modes.get(group)).toBe('smallPlot');
  expect(render.components.find(c => c.id === group)).toMatchObject({ component: 'Grid', columns: 2 });
  expect(panel.args.components.find(c => c.id === 'plot-group')?.component).toBe('Column');
});

it('shares a strip only between direct metric tiles and preserves explicit row alignment', () => {
  const tiles = [
    { id: 'a', component: 'Stat', label: 'CPU', value: '42' },
    { id: 'b', component: 'Sparkline', label: 'Load', values: [1, 2] },
  ];
  const summary = { id: 'root', component: 'Summary', title: 'Host', children: ['a', 'b'] };
  expect(rendererSurface({ components: [summary, ...tiles] }).modes.get('root')).toBe('compact');
  const row = { id: 'row', component: 'Row', align: 'center', children: ['a', 'b'] };
  const { modes, render } = rendererSurface({ components: [{ ...summary, children: ['row'] }, row, ...tiles] });
  expect(modes.get('root')).toBe('flow');
  expect(render.components[1]).toEqual(row);
});

it('reserves plot width through cards and inactive tab panes', () => {
  const { modes } = rendererSurface({ components: [
    { id: 'root', component: 'Grid', children: ['tabs'] },
    { id: 'tabs', component: 'Tabs', tabs: [{ title: 'Info', child: 'text' }, { title: 'CPU', child: 'card' }] },
    { id: 'text', component: 'Text', text: 'Usage' },
    { id: 'card', component: 'Card', child: 'chart' },
    { id: 'chart', component: 'Chart', kind: 'line', query: 'up' },
  ] });
  expect(modes.get('root')).toBe('plot');
});

it('allows short category comparisons but reserves full reading width for dense siblings', () => {
  const items = [{ label: '结算', value: 42 }, { label: 'orders', value: 8 }];
  const grid = { id: 'root', component: 'Grid', children: ['a', 'b'] };
  const pie = { id: 'a', component: 'Chart', kind: 'pie', items };
  const mode = (other: object) => rendererSurface({ components: [grid, pie, { id: 'b', ...other }] }).modes.get('root');
  expect(mode({ component: 'Chart', kind: 'donut', items })).toBe('smallPlot');
  expect(mode({ component: 'Chart', kind: 'line', query: 'up' })).toBe('plot');
  expect(mode({ component: 'Chart', kind: 'bar', items: [{ label: 'checkout-production-01', value: 1 }] })).toBe('plot');
  expect(mode({ component: 'Table' })).toBe('stack');
  expect(mode({ component: 'Timeline' })).toBe('stack');
});

it('keeps adjacent compact figures paired without squeezing their table or unrelated sections', () => {
  const { modes } = rendererSurface({ components: [
    { id: 'root', component: 'Grid', children: ['a', 'b', 'detail', 'c'] },
    { id: 'a', component: 'Stat' }, { id: 'b', component: 'Sparkline' },
    { id: 'detail', component: 'Table' }, { id: 'c', component: 'Stat' },
  ] });
  expect(modes.get('root')).toBe('stack');
  expect([modes.get('a'), modes.get('b')]).toEqual(['compact', 'compact']);
  expect(modes.has('detail')).toBe(false);
  expect(modes.has('c')).toBe(false);
});
