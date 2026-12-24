import { expect, it } from 'vitest';
import { fullCatalog } from './basicCatalog';
import { drawRecord } from './drawing';
import { partProjection } from './FlowRow';
import { EntranceQueue } from './flowSequence';
import { prepareSurface, rendererSurface } from './surface';

it('gives each card its own drawing turn even when a final snapshot adds multiple siblings', () => {
  const frames: (() => void)[] = [];
  const queue = new EntranceQueue(draw => frames.push(draw));
  const row: Element = { contains: (child: Node | null) => child === row } as Element;
  const section: Element = { contains: (child: Node | null) => child === row || child === section } as Element;
  const drawn: string[] = [];
  const finishes: (() => void)[] = [];
  let available = 1;
  const trends = (done: () => void) => {
    drawn.push('trend');
    finishes.push(done);
    queue.request(trends, drawn.length < available ? row : null);
  };
  queue.request(trends, row);
  frames.shift()!();
  // Preview becomes a complete row plus the next row during the first draw.
  available = 3;
  queue.request(() => drawn.push('rank'), section);
  queue.request(trends, row);
  queue.request(trends, row);
  expect(frames).toHaveLength(0);
  expect(drawn).toEqual(['trend']);
  finishes[0]();
  frames.shift()!();
  finishes[0](); // Late completion from an obsolete turn cannot skip ahead.
  expect(frames).toHaveLength(0);
  expect(drawn).toEqual(['trend', 'trend']);
  finishes[1]();
  frames.shift()!();
  expect(drawn).toEqual(['trend', 'trend', 'trend']);
  finishes[2]();
  frames.shift()!();
  expect(drawn).toEqual(['trend', 'trend', 'trend', 'rank']);
});

it('releases siblings in a parallel staggered micro-wave capped under 400ms without waiting on slow strokes', () => {
  let clock = 0;
  const frames: (() => void)[] = [];
  const timers = new Map<number, { at: number; cb: () => void }>();
  let nextId = 1;
  const queue = new EntranceQueue(
    draw => frames.push(draw),
    50,
    (cb, ms) => {
      const id = nextId++;
      timers.set(id, { at: clock + ms, cb });
      return id as unknown as ReturnType<typeof setTimeout>;
    },
    id => { timers.delete(id as unknown as number); },
    () => clock,
  );
  const row: Element = { contains: (child: Node | null) => child === row } as Element;
  const times: number[] = [];
  const finishes: (() => void)[] = [];
  const total = 10;
  const reveal = (done: () => void) => {
    times.push(clock);
    finishes.push(done);
    queue.request(reveal, times.length < total ? row : null);
  };
  queue.request(reveal, row);
  // Drain frames + wave timers without ever calling finishes[] (simulating slow decorative strokes).
  while (frames.length || timers.size) {
    while (frames.length) frames.shift()!();
    if (!timers.size) break;
    const [[id, next]] = [...timers.entries()].sort((a, b) => a[1].at - b[1].at);
    timers.delete(id);
    clock = next.at;
    next.cb();
  }
  expect(times).toHaveLength(total);
  expect(times[0]).toBe(0);
  expect(times[1]).toBe(50);
  expect(times[2]).toBe(100);
  expect(times[total - 1]).toBeLessThanOrEqual(380);
  // Obsolete finish callbacks arriving after the wave release must be ignored.
  for (const done of finishes) done();
  expect(frames).toHaveLength(0);
});

it('staggers drawRecord delays at ~45ms initially and caps smoothly under 380ms', () => {
  const ms = (pos: number) => parseFloat(String((drawRecord(pos).style as Record<string, string>)['--record-delay']));
  expect(ms(0)).toBe(0);
  expect(ms(1)).toBe(45);
  expect(ms(2)).toBeGreaterThan(ms(1));
  expect(ms(10)).toBeGreaterThan(ms(2));
  expect(ms(1000)).toBeLessThan(380);
});

it('keeps the plot inset and type size when a third sibling arrives mid-reflow', () => {
  // The last painted rectangle, not the half-width layout it was moving to.
  const from = { x: 466, y: 0, width: 394, height: 140 };
  const to = { x: 271, y: 0, width: 259, height: 140 };
  const inset = (cell: typeof from) => ({ x: cell.x + 13, y: 65, width: cell.width - 26, height: 40 });
  for (const progress of [0, .25, .5, .75, 1]) {
    const width = from.width + (to.width - from.width) * progress;
    const scale = width / to.width;
    const text = partProjection(from, to, inset(from), inset(to), false, progress);
    const plot = partProjection(from, to, inset(from), inset(to), true, progress);
    expect(text.scaleX * scale).toBeCloseTo(1);
    expect((plot.left + 13) * scale).toBeCloseTo(13);
    expect(plot.scaleX * scale * inset(to).width).toBeCloseTo(width - 26);
  }
});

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
  const { modes, lanes } = rendererSurface({ components: [
    { id: 'root', component: 'Grid', children: ['a', 'b', 'detail', 'c'] },
    { id: 'a', component: 'Stat' }, { id: 'b', component: 'Sparkline' },
    { id: 'detail', component: 'Table' }, { id: 'c', component: 'Stat' },
  ] });
  expect(modes.get('root')).toBe('stack');
  expect(lanes.get('root')).toEqual(['compact', 'compact', 'stack', 'compact']);
});
