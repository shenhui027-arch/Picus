import { Hexagon } from 'lucide-react';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { TooltipProvider } from '../../ui';
import { mapLinkStatus, type MapView } from '../../pages/topology/map/api';
import { topologySlice } from './diagrams';
import { barRows, sparkPath } from '../../genui/figures';
import { GraphPicture, graphRanks, nodeTierTone } from './graph';

describe('graphRanks', () => {
  it('ranks along the links and survives a cycle', () => {
    const ranks = graphRanks(['gw', 'api', 'db', 'cache'], [
      { from: 'gw', to: 'api' }, { from: 'api', to: 'db' }, { from: 'api', to: 'cache' }, { from: 'db', to: 'api' },
    ]);
    expect(Object.fromEntries(ranks)).toEqual({ gw: 0, api: 1, db: 2, cache: 2 });
  });
});

it('routes distinct endpoint pairs independently when ids contain the route separator', () => {
  const nodes = ['a>b', 'c', 'a', 'b>c'].map(key => ({ key, icon: Hexagon, label: key }));
  const links = [{ from: 'a>b', to: 'c' }, { from: 'a', to: 'b>c' }];
  const html = renderToStaticMarkup(createElement(TooltipProvider, { children: createElement(GraphPicture, { nodes, links }) }));
  const routes = [...html.matchAll(/<path d="([^"]+)"[^>]*marker-end=/g)].map(m => m[1]);
  expect(new Set(routes).size).toBe(2);
});

const comp = (key: string) => ({ key, name: key, kind: 'service', family: '', abbr: '', tier: 'app', role: '', system_ids: [], depth: 0, instances: 1, topology: '', host_ids: [], node_ids: [1], status: 'ok' }) as unknown as MapView['components'][number];
const link = (from: string, to: string) => ({ from, to, mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: [] }) as MapView['links'][number];

it('paints exactly the reported links, including measured links from older servers', () => {
  const nodes = ['proxy', 'api', 'store', 'worker'].map(key => ({ key, icon: Hexagon, label: key }));
  const links = ['neutral', 'warn', 'future'].map((tone, i) => ({ from: nodes[i].key, to: nodes[i + 1].key, status: mapLinkStatus(tone) }));
  expect(links.map(l => l.status)).toEqual(['ok', 'warn', 'unknown']);
  const html = renderToStaticMarkup(createElement(TooltipProvider, { children: createElement(GraphPicture, { nodes, links }) }));
  const paths = html.match(/<path [^>]*marker-end=[^>]*>/g) ?? [];
  expect(paths).toHaveLength(links.length);
  for (const path of paths) expect(path).toMatch(/stroke="var\(--color-/);
});

describe('topologySlice', () => {
  const map = { systems: [], components: ['gw', 'api', 'db', 'far'].map(comp), links: [link('gw', 'api'), link('api', 'db'), link('db', 'far')], orphans: [], coverage: { with_health: 0, total: 0 }, hosts: [] } as MapView;
  it('takes the neighbours of the focus within depth, both ways', () => {
    expect(topologySlice(map, 'API', 1)!.components.map(c => c.key)).toEqual(['gw', 'api', 'db']);
    expect(topologySlice(map, 'api', 2)!.components.map(c => c.key)).toEqual(['gw', 'api', 'db', 'far']);
    expect(topologySlice(map, 'api', 1)!.links).toHaveLength(2);
    expect(Object.fromEntries(topologySlice(map, 'api', 2)!.hops)).toEqual({ api: 0, gw: 1, db: 1, far: 2 });
  });
  it('keeps the center and nearest neighbors even when the input lists distant nodes first', () => {
    const far = Array.from({ length: 30 }, (_, i) => 'far-' + i);
    const slice = topologySlice({ ...map, components: [...far, 'api', 'db'].map(comp), links: [link('api', 'db'), ...far.map(k => link('db', k))] }, 'api', 2)!;
    expect(slice.components).toHaveLength(24);
    expect(slice.links).toContainEqual(link('api', 'db'));
    expect(slice.total).toBe(32);
  });
  it('does not substitute a similarly named service or pick an ambiguous name', () => {
    expect(topologySlice(map, 'ap')).toBeNull();
    expect(topologySlice({ ...map, components: [comp('api'), comp('API')] }, 'Api')).toBeNull();
  });
  it('says when the focus is not on the map', () => {
    expect(topologySlice(map, 'nope')).toBeNull();
  });
});

describe('figures', () => {
  it('ranks bar rows largest first, capped', () => {
    expect(barRows({ items: [{ label: 'a', value: 1 }, { label: 'b', value: 3 }], limit: 1 }, null)).toEqual([{ label: 'b', value: 3, sourceIndex: 1 }]);
  });
  it('draws a sparkline only from two points', () => {
    expect(sparkPath([1], 100, 40)).toBeNull();
    expect(sparkPath([1, 2], 100, 40)!.line.startsWith('M0.0,')).toBe(true);
  });
});

it.each([true, false])('separates three labelled inputs at the collector (tiers: %s)', grouped => {
  const nodes = ['a', 'b', 'c', 'collector', 'platform'].map((key, i) => ({ key, label: key, icon: Hexagon, group: i < 3 ? 'hosts' : 'collection' }));
  const links = ['a', 'b', 'c'].map(from => ({ from, to: 'collector', label: 'node_exporter' }));
  links.push({ from: 'collector', to: 'platform', label: 'query' });
  const html = renderToStaticMarkup(createElement(TooltipProvider, {
    children: createElement(GraphPicture, { nodes, links, tiers: grouped ? ['hosts', 'collection'] : undefined }),
  }));
  const endpoints = [...html.matchAll(/<path d="([^"]+)"[^>]*marker-end=/g)].slice(0, 3).map(m => m[1].split('L').at(-1));
  expect(new Set(endpoints).size).toBe(3);
  const labels = [...html.matchAll(/<foreignObject x="([^"]+)" y="([^"]+)" width="([^"]+)" height="20"/g)]
    .map(([, x, y, width]) => ({ x: +x, y: +y, width: +width }));
  expect(labels).toHaveLength(4);
  const inputs = labels.slice(0, 3).sort((a, b) => a.x - b.x);
  expect(new Set(inputs.map(r => r.y)).size).toBe(1);
  expect(inputs[0].x + inputs[0].width).toBeLessThan(inputs[1].x);
  expect(inputs[1].x + inputs[1].width).toBeLessThan(inputs[2].x);
  expect(labels[3].y).toBeGreaterThan(inputs[0].y + 46);
});

describe('semantic topology tier palettes', () => {
  it('maps diagram node kinds to semantic tier tones and applies tier palette tokens', () => {
    expect(nodeTierTone('gateway')).toBe('access');
    expect(nodeTierTone('client')).toBe('access');
    expect(nodeTierTone('user')).toBe('access');
    expect(nodeTierTone('network')).toBe('access');
    expect(nodeTierTone('service')).toBe('app');
    expect(nodeTierTone('function')).toBe('app');
    expect(nodeTierTone('cache')).toBe('mw');
    expect(nodeTierTone('queue')).toBe('mw');
    expect(nodeTierTone('database')).toBe('data');
    expect(nodeTierTone('storage')).toBe('data');
    expect(nodeTierTone('host')).toBe('neutral');
    expect(nodeTierTone('external')).toBe('neutral');
    expect(nodeTierTone('cloud')).toBe('neutral');

    const nodes = [
      { key: 'gw', label: 'Ingress', kind: 'gateway', icon: Hexagon, status: 'ok' as const },
      { key: 'api', label: 'API', kind: 'service', icon: Hexagon, status: 'warn' as const },
      { key: 'redis', label: 'Redis', kind: 'cache', icon: Hexagon, status: 'ok' as const },
      { key: 'pg', label: 'Postgres', kind: 'database', icon: Hexagon, status: 'bad' as const },
    ];
    const html = renderToStaticMarkup(createElement(TooltipProvider, {
      children: createElement(GraphPicture, { nodes, links: [{ from: 'gw', to: 'api' }, { from: 'api', to: 'redis' }, { from: 'api', to: 'pg' }] }),
    }));
    expect(html).toContain('data-tier="access"');
    expect(html).toContain('data-tier="app"');
    expect(html).toContain('data-tier="mw"');
    expect(html).toContain('data-tier="data"');
    expect(html).toContain('var(--color-topo-tier-access-soft)');
    expect(html).toContain('var(--color-topo-tier-mw-fg)');
    expect(html).toContain('var(--color-topo-tier-data-line)');
  });
});
