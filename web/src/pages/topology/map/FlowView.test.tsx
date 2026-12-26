import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactFlowProps } from '@xyflow/react';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../../ui';
import restarts from '../../../locales/en/restarts.json';
import * as restartApi from '../../restarts/api';
import { NodeRestartMark, RestartMarks } from '../../restarts/RestartMark';
import type { MapComponent, MapLink, MapOrphan, MapView } from './api';
import { layoutArch } from './archLayout';
import { buildArchModel } from './archModel';
import { ArchSvg } from './ArchSvg';
import { ComponentCard } from './ComponentCard';
import { instanceNames, relationDisplayName } from './instanceNames';
import { FlowEdge, type FlowEdgeData } from './FlowEdge';
import { buildFlowLayout, matchFlowComponents, pickAutoCollapsedSystems, projectFlowMap } from './flowModel';
import { computeFitViewport, MIN_FIT_ZOOM } from './mapViewport';
import { FlowView, pathBarArrowStep, shouldCollapsePathBar, zoomDetailTier } from './FlowView';
import { layoutLayered, LONG_SPAN_MIN_COLS } from './layoutLayered';
import { pickDefaultIncidentFocus, pickIncidentFocus, pickIncidentHit } from './pathMode';

const { captureFlowNodes, captureFlowEdges } = vi.hoisted(() => ({
  captureFlowNodes: vi.fn<(nodes: NonNullable<ReactFlowProps['nodes']>) => void>(),
  captureFlowEdges: vi.fn<(edges: NonNullable<ReactFlowProps['edges']>) => void>(),
}));

vi.mock('../../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next } = await import('react-i18next');
  await i18n.use(initReactI18next).init({ lng: 'en', fallbackLng: false });
  return { default: i18n, i18n };
});

// The React Flow canvas mounts its controlled nodes after browser initialization.
vi.mock('@xyflow/react', async importOriginal => {
  const actual = await importOriginal<typeof import('@xyflow/react')>();
  return {
    ...actual,
    ReactFlow: (props: ReactFlowProps) => {
      captureFlowNodes(props.nodes ?? []);
      captureFlowEdges(props.edges ?? []);
      return <actual.ReactFlow {...props} />;
    },
  };
});

const comp = (key: string, kind: MapComponent['kind'] = 'service'): MapComponent => ({
  key, name: key, kind, family: '', abbr: '', tier: kind === 'service' ? 'app' : 'middleware', role: '',
  system_ids: ['sys'], depth: 0, instances: 1, topology: 'single', host_ids: [], node_ids: [1], status: 'ok',
});

it('reads a single 24h summary and shows the newest restart only on nodes linked by ID', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { restarts } }, interpolation: { escapeValue: false } });
  const client = new QueryClient();
  const summary = vi.spyOn(restartApi, 'useRestartSummary');
  const key = ['restarts', 'summary', 24];
  const object = (node_id: number | null, count: number, hour: string, reason: string) => ({
    node_id, count, name: 'checkout', abnormal: Number(reason === 'oom-kill'),
    last: { reason, down_at: `2026-12-03T${hour}:00:00Z`, up_at: null, missed: 1, signal: '', exit_code: null },
  });
  client.setQueryData(key, { objects: [
    object(11, 1, '08', 'oom-kill'), object(11, 2, '10', 'success'), object(12, 4, '09', 'signal'),
    object(null, 60, '12', 'signal'), object(13, 0, '11', 'signal'),
  ] });
  const ids = [11, 12, 11];
  const render = () => renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <RestartMarks>
          <ComponentCard component={{ ...comp('a'), name: 'checkout', node_ids: ids }} width={136} techLine="api" />
          <ComponentCard component={{ ...comp('b'), name: 'checkout', node_ids: [13] }} width={136} techLine="api" />
          <NodeRestartMark ids={ids} variant="details" />
        </RestartMarks>
      </I18nextProvider>
    </QueryClientProvider>,
  );
  try {
    const html = render();
    expect(summary).toHaveBeenCalledTimes(1);
    expect(summary).toHaveBeenCalledWith(24);
    const [first, second, tooltip] = html.split('</button>');
    expect(first).toContain(i18n.t('restarts:mark.label', { count: 7 }));
    expect(first).toContain('text-warn');
    expect(first).not.toContain('tabindex');
    expect(second).not.toContain('Restarted');
    expect(tooltip).toContain(restarts.reason.success);
    expect(tooltip).not.toContain(restarts.reason.signal);
    client.setQueryData(key, { objects: null });
    expect(render()).not.toContain('Restarted');
  } finally {
    summary.mockRestore();
    client.clear();
  }
});

it('uses server instance labels without changing search, edit or trace identities', () => {
  const hosts = [{ id: 42, name: 'renamed-host', code: '103' }];
  const components = [
    { ...comp('r', 'middleware'), name: 'Redis · renamed-host:6379', short_name: 'redis-103', host_ids: [42] },
    { ...comp('cluster'), name: 'redis', host_ids: [42, 9], node_ids: [3, 4] },
  ];
  const raw: MapView = { hosts, components, systems: [], links: [], orphans: [], coverage: { total: 2, with_health: 0 } };
  const { map, nodes } = instanceNames(raw);
  expect(map.components.map(c => c.name)).toEqual(['redis-103', 'redis']);
  expect(nodes.get(1)).toBe('redis-103');
  expect(map.components[0].fullName).toBe('Redis · renamed-host:6379');
  expect(components[0].name).toBe('Redis · renamed-host:6379');
  expect(map.components[0].key).toBe('r');
});

it('distinguishes identical historical endpoints by node ID and preserves unknown history', () => {
  const names = new Map([[33, 'redis-02'], [64, 'redis-03']]);
  const record = { from_id: 33, to_id: 64, name: 'redis@redis:6379 → redis@redis:6379' };
  expect(relationDisplayName(record, names)).toBe('redis-02 → redis-03');
  expect(relationDisplayName({ ...record, from_id: 64, to_id: 33 }, names)).toBe('redis-03 → redis-02');
  expect(relationDisplayName({ ...record, from_id: 42 }, names, new Map([[42, 'checkout']]))).toBe('checkout → redis-03');
  expect(relationDisplayName({ ...record, to_id: null }, names)).toBe(record.name);
  expect(relationDisplayName({ ...record, from_id: 42 }, names)).toBe(record.name);
});

it('finds exact and visible matches before truncating the list and identifies the matching host', () => {
  const items = Array.from({ length: 9 }, (_, i) => comp('redis-' + i));
  const hosts = new Map([[1, { name: 'edge-01' }], [2, { name: 'edge-02' }]]);
  items.push(comp('redis'), { ...comp('cache'), name: 'Redis', host_ids: [1, 2] });
  const results = matchFlowComponents(items, ' Redis ', new Set(['cache']), hosts);
  expect(results).toHaveLength(8);
  expect(results.slice(0, 2).map(hit => hit.component.key)).toEqual(['cache', 'redis']);
  expect(matchFlowComponents(items, 'EDGE-02', new Set(), hosts)).toMatchObject([
    { component: { key: 'cache' }, host: 'edge-02', onMap: false },
  ]);
});

it('uses the incident node IDs even when a different failure is more severe', () => {
  const payment = { ...comp('payment'), node_ids: [42], status: 'warn' as const };
  const warehouse = { ...comp('warehouse'), node_ids: [99], status: 'bad' as const };
  const components = [warehouse, payment];
  expect(pickDefaultIncidentFocus(components, [], true)).toBe('warehouse');
  expect(pickIncidentFocus(components, [42])).toBe('payment');
  expect(pickIncidentFocus(components, [])).toBeNull();
  expect(pickIncidentFocus(components, [123])).toBeNull();
  // The panel takes the node the flow focuses, not the first match when that one has no component.
  expect(pickIncidentHit(components, [123, 99, 42])).toEqual({ node: 99, key: 'warehouse' });
});

it('counts every server-supplied orphan reason in the collapsed tray', () => {
  const reasons: MapOrphan['reason'][] = ['no_traffic', 'not_traced', 'infra_only', 'unresolved_peer', 'client_only'];
  const map: MapView = {
    systems: [{ id: 'sys', name: 'shop', derived: true, entry_ids: ['entry'] }],
    components: [comp('entry'), comp('api'), ...reasons.map(r => comp(`orphan-${r}`, 'workload'))],
    links: [{ from: 'entry', to: 'api', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e1'] }],
    orphans: reasons.map(reason => ({ key: `orphan-${reason}`, reason })),
    coverage: { with_health: 2, total: 7 },
    hosts: [],
  };
  const render = () =>
    renderToStaticMarkup(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <TooltipProvider>
            <FlowView map={map} onSelectNode={() => {}} />
          </TooltipProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );
  const html = render();
  expect(html).toContain('aria-label="flow.unobservedExpand"');
  expect(html.replace(/<[^>]+>/g, '')).toContain(`map.orphanTitle${reasons.length}`);
  expect(html).not.toContain('orphan-no_traffic');
});

it('keeps hidden links separate from observed orphan reasons without losing components', () => {
  const api = comp('api');
  const worker = comp('worker', 'workload');
  const cache = comp('cache', 'middleware');
  const store = comp('store', 'middleware');
  const idle = comp('idle');
  const untraced = comp('untraced');
  const map: MapView = {
    systems: [{ id: 'sys', name: 'shop', derived: true, entry_ids: ['api'] }],
    components: [api, worker, cache, store, idle, untraced],
    links: [
      { from: api.key, to: worker.key, mode: 'sync', evidence: 'tcp', protocol: 'tcp', status: 'ok', edge_ids: ['e1'] },
      { from: cache.key, to: store.key, mode: 'sync', evidence: 'tcp', protocol: 'tcp', status: 'ok', edge_ids: ['e2'] },
    ],
    orphans: [{ key: idle.key, reason: 'no_traffic' }, { key: untraced.key, reason: 'not_traced' }],
    coverage: { with_health: 6, total: 6 }, hosts: [],
  };
  const enabledKinds = new Set(map.components.map(c => c.kind));
  const project = (showWeak: boolean) => projectFlowMap(map, { selectedSystem: 'all', enabledKinds, showWeak });
  const visible = project(true);
  expect(visible.connectedComps).toEqual([api, worker]);
  expect(visible.trayGroups.get('links_not_shown')).toEqual([cache, store]);
  const hidden = project(false);
  expect(hidden.trayGroups.get('links_not_shown')).toEqual([api, worker, cache, store]);
  expect(hidden.trayGroups.get('no_traffic')).toEqual([idle]);
  expect(hidden.trayGroups.get('not_traced')).toEqual([untraced]);
  expect([...hidden.trayGroups.values()].flat()).toHaveLength(6);
  enabledKinds.delete('workload');
  expect(project(true).trayGroups.get('links_not_shown')).toEqual([api, cache, store]);
});

it('clamps fit zoom to >= 0.85 so 13px names stay >= 11px, keeps entry side visible, and aligns offscreen faults', () => {
  const bounds = { minX: 12, minY: 8, width: 1640, height: 520 };
  const container = { width: 1208, height: 720 };
  const padding = { x: 20, top: 28, bottom: 60 };

  expect(MIN_FIT_ZOOM).toBe(0.85);
  const vp = computeFitViewport(container, bounds, padding)!;
  expect(vp).not.toBeNull();
  expect(vp.zoom).toBe(0.85);
  expect(13 * vp.zoom).toBeGreaterThanOrEqual(11);
  // Entry side (leftmost edge) sits cleanly inside the left padding.
  expect(vp.x + bounds.minX * vp.zoom).toBeCloseTo(padding.x, 1);

  // A fault near the entry stays anchored on the entry side.
  const nearFocus = { minX: 140, minY: 80, width: 180, height: 44 };
  const vpNear = computeFitViewport(container, bounds, padding, undefined, nearFocus)!;
  expect(vpNear.x).toBe(vp.x);

  // An offscreen fault on the right shifts viewport to center the fault without overscrolling past graph right edge.
  const farFocus = { minX: 1420, minY: 80, width: 180, height: 44 };
  const vpFar = computeFitViewport(container, bounds, padding, undefined, farFocus)!;
  expect(vpFar.x).toBeLessThan(vp.x);
  const faultScreenCenter = (farFocus.minX + farFocus.width / 2) * vpFar.zoom + vpFar.x;
  expect(faultScreenCenter).toBeGreaterThan(padding.x);
  expect(faultScreenCenter).toBeLessThanOrEqual(container.width - padding.x);
});

it('fits a short lane on a phone but keeps an active fault readable inside the frame', () => {
  const screen = { width: 375, height: 487 };
  const lane = { minX: 12, minY: 40, width: 560, height: 256 };
  const inset = { x: 12, top: 22, bottom: 100 };
  const initial = computeFitViewport(screen, lane, inset)!;
  expect(zoomDetailTier(initial.zoom)).toBe('mid');
  expect(initial.y + (lane.minY + lane.height / 2) * initial.zoom)
    .toBeCloseTo((screen.height + inset.top - inset.bottom) / 2);
  expect(initial.x + (lane.minX + lane.width) * initial.zoom).toBeLessThanOrEqual(screen.width - inset.x);
  const focus = { minX: 412, minY: 80, width: 144, height: 44 };
  const active = computeFitViewport(screen, lane, inset, undefined, focus)!;
  expect(zoomDetailTier(active.zoom)).toBe('full');
  expect(active.x + (focus.minX + focus.width) * active.zoom).toBeLessThanOrEqual(screen.width - inset.x);
});

it('maps zoom levels to full (>=0.85), mid (0.5..0.85), and far (<0.5) detail tiers', () => {
  expect(zoomDetailTier(1)).toBe('full');
  expect(zoomDetailTier(0.85)).toBe('full');
  expect(zoomDetailTier(0.8)).toBe('mid');
  expect(zoomDetailTier(0.5)).toBe('mid');
  expect(zoomDetailTier(0.45)).toBe('far');
});

it('counts shared entries once per system and keeps lane order independent of traffic', () => {
  const map: MapView = {
    systems: [
      { id: 'small', name: 'Small', derived: false, entry_ids: ['gateway', 'gateway', 'small-api'] },
      { id: 'large', name: 'Large', derived: false, entry_ids: ['gateway'] },
    ],
    components: [
      { ...comp('gateway'), system_ids: ['small', 'large'] },
      { ...comp('small-api'), system_ids: ['small'] },
      { ...comp('large-api'), system_ids: ['large'] },
      { ...comp('large-worker'), system_ids: ['large'] },
    ],
    links: [
      { from: 'gateway', to: 'large-api', rps: 4 },
      { from: 'large-api', to: 'large-worker', rps: 3 },
      { from: 'small-api', to: 'gateway', rps: 90 },
    ].map(link => ({ ...link, mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: [] })),
    hosts: [], orphans: [], coverage: { with_health: 4, total: 4 },
  };
  const options = { selectedSystem: 'all', enabledKinds: new Set<MapComponent['kind']>(['service']), showWeak: true };
  const result = projectFlowMap(map, options);
  expect(result.systems.map(sys => sys.id)).toEqual(['large', 'small']);
  expect(result.entryTrafficBySys).toEqual(new Map([['large', 4], ['small', 94]]));
  expect(result.primaryEntryBySys.get('large')).toBe('gateway');
  expect(result.primaryEntryBySys.get('small')).toBe('small-api');
  const scoped = projectFlowMap(map, { ...options, selectedSystem: 'small' });
  expect(scoped.entryTrafficBySys).toEqual(new Map([['small', 90]]));
});

it('auto-collapses lowest-traffic secondary systems when width overflows, skipping abnormal lanes', () => {
  const mk = (key: string, sysId: string, depth: number, status: MapComponent['status'] = 'ok'): MapComponent => ({
    ...comp(key),
    system_ids: [sysId],
    depth,
    status,
  });
  const mkLink = (from: string, to: string, rps?: number): MapLink => ({
    from,
    to,
    mode: 'sync',
    evidence: 'trace',
    protocol: 'http',
    rps,
    status: 'ok',
    edge_ids: [`${from}>${to}`],
  });
  const map: MapView = {
    systems: [
      { id: 'sys-hi', name: 'Primary', derived: false, entry_ids: ['hi-0'] },
      { id: 'sys-lo', name: 'Secondary', derived: false, entry_ids: ['lo-0'] },
    ],
    components: [
      mk('hi-0', 'sys-hi', 0),
      mk('hi-1', 'sys-hi', 1),
      mk('hi-2', 'sys-hi', 2),
      mk('lo-0', 'sys-lo', 0),
      mk('lo-1', 'sys-lo', 1),
      mk('lo-2', 'sys-lo', 2),
      mk('lo-3', 'sys-lo', 3),
      mk('lo-4', 'sys-lo', 4),
      mk('lo-5', 'sys-lo', 5),
    ],
    links: [
      mkLink('hi-0', 'hi-1', 10),
      mkLink('hi-1', 'hi-2', 10),
      mkLink('lo-0', 'lo-1', 1),
      mkLink('lo-1', 'lo-2', 1),
      mkLink('lo-2', 'lo-3', 1),
      mkLink('lo-3', 'lo-4', 1),
      mkLink('lo-4', 'lo-5', 1),
    ],
    orphans: [],
    coverage: { with_health: 9, total: 9 },
    hosts: [],
  };
  const proj = projectFlowMap(map, {
    selectedSystem: 'all',
    enabledKinds: new Set<MapComponent['kind']>(['service', 'middleware', 'external', 'workload']),
    showWeak: true,
  });
  const collapsed = pickAutoCollapsedSystems(proj, { width: 900, height: 720 }, { x: 20, top: 28, bottom: 28 });
  expect(collapsed.has('sys-lo')).toBe(true);
  expect(collapsed.has('sys-hi')).toBe(false);
  const expanded = buildFlowLayout(proj, { collapsedSystems: new Set() });
  const folded = { collapsedSystems: collapsed, orderMemory: expanded.result.order };
  expect(buildFlowLayout(proj, { ...folded, measured: expanded.result.nodes })).toEqual(buildFlowLayout(proj, folded));
  expect(pickAutoCollapsedSystems(proj, { width: 900, height: 720 }, { x: 20, top: 28, bottom: 28 }, 'lo-3').size).toBe(0);

  // Folding just one of two equally long lanes cannot save a column. A later
  // probe must still consider both, while the busiest lane stays expanded.
  const tied = projectFlowMap({
    ...map,
    systems: [...map.systems, { ...map.systems[1], id: 'sys-mid', entry_ids: ['mid-0'] }],
    components: [...map.components, ...Array.from({ length: 6 }, (_, i) => mk(`mid-${i}`, 'sys-mid', i))],
    links: [...map.links, ...Array.from({ length: 5 }, (_, i) => mkLink(`mid-${i}`, `mid-${i + 1}`, 2))],
  }, { selectedSystem: 'all', enabledKinds: new Set(['service']), showWeak: true });
  expect(pickAutoCollapsedSystems(tied, { width: 900, height: 720 }, { x: 20, top: 28, bottom: 28 }))
    .toEqual(new Set(['sys-lo', 'sys-mid']));

  // Abnormal secondary lane stays expanded so the fault remains visible.
  const abnormalMap: MapView = {
    ...map,
    components: map.components.map(c => (c.key === 'lo-4' ? { ...c, status: 'bad' } : c)),
  };
  const abnormalProj = projectFlowMap(abnormalMap, {
    selectedSystem: 'all',
    enabledKinds: new Set<MapComponent['kind']>(['service', 'middleware', 'external', 'workload']),
    showWeak: true,
  });
  expect(
    pickAutoCollapsedSystems(abnormalProj, { width: 900, height: 720 }, { x: 20, top: 28, bottom: 28 }).size,
  ).toBe(0);
});

it('projects and lays out all components in secondary systems (including gateway->DB TCP chains) with matching counts', () => {
  const mk = (
    key: string,
    name: string,
    sysId: string,
    depth: number,
    overrides: Partial<MapComponent> = {},
  ): MapComponent => ({
    key,
    name,
    kind: 'service',
    family: '',
    abbr: '',
    tier: 'app',
    role: '',
    system_ids: [sysId],
    depth,
    instances: 1,
    topology: 'single',
    host_ids: [1],
    node_ids: [1],
    status: 'ok',
    ...overrides,
  });

  const shopId = 'derived:service://load-generator';
  const webId = 'derived:service://nginx';

  const shopComps: MapComponent[] = [
    mk('service://load-generator', 'load-generator', shopId, 0, { role: 'entry' }),
    mk('service://fraud-detection', 'fraud-detection', shopId, 0, { role: 'entry' }),
    mk('service://frontend-proxy', 'frontend-proxy', shopId, 1, { role: 'gateway', tier: 'access' }),
    mk('service://frontend', 'frontend', shopId, 2),
    mk('service://checkout', 'checkout', shopId, 3),
    mk('service://ad', 'ad', shopId, 3),
    mk('service://recommendation', 'recommendation', shopId, 3),
    mk('service://cart', 'cart', shopId, 4),
    mk('service://payment', 'payment', shopId, 4),
    mk('service://shipping', 'shipping', shopId, 4),
    mk('service://quote', 'quote', shopId, 5),
    mk('service://flagd', 'flagd', shopId, 4, { status: 'warn' }),
    mk('unit:kafka', 'Kafka', shopId, 5, { kind: 'middleware', family: 'kafka', abbr: 'Kf', tier: 'middleware' }),
    mk('unit:pg', 'PostgreSQL · hadoop101 · postgresql', shopId, 6, { kind: 'middleware', family: 'postgresql', abbr: 'Pg', tier: 'data' }),
  ];

  const webComps: MapComponent[] = [
    mk('service://nginx', 'nginx', webId, 0, { role: 'entry' }),
    mk('service://ruoyi', 'ruoyi', webId, 1),
    mk('unit:ha1', 'HAProxy · hadoop101', webId, 2, { kind: 'middleware', family: 'haproxy', abbr: 'Ha', tier: 'access', role: 'gateway' }),
    mk('unit:ha2', 'HAProxy · hadoop102', webId, 2, { kind: 'middleware', family: 'haproxy', abbr: 'Ha', tier: 'access', role: 'gateway' }),
    mk('unit:mysql', 'MySQL', webId, 3, { kind: 'middleware', family: 'mysql', abbr: 'My', tier: 'data' }),
    mk('unit:redis', 'Redis', webId, 3, { kind: 'middleware', family: 'redis', abbr: 'Rd', tier: 'data' }),
  ];

  const mkLink = (from: string, to: string, extra: Partial<MapLink> = {}): MapLink => ({
    from,
    to,
    mode: 'sync',
    evidence: 'trace',
    protocol: 'http',
    status: 'ok',
    edge_ids: [`${from}>${to}`],
    ...extra,
  });

  const links: MapLink[] = [
    mkLink('service://load-generator', 'service://frontend-proxy', { rps: 0.3 }),
    mkLink('service://frontend-proxy', 'service://frontend', { rps: 0.2 }),
    mkLink('service://frontend', 'service://checkout', { rps: 0.1 }),
    mkLink('service://frontend', 'service://ad', { rps: 0.1 }),
    mkLink('service://frontend', 'service://recommendation', { rps: 0.1 }),
    mkLink('service://checkout', 'service://cart'),
    mkLink('service://checkout', 'service://payment'),
    mkLink('service://checkout', 'service://shipping'),
    mkLink('service://shipping', 'service://quote'),
    mkLink('service://checkout', 'unit:kafka', { mode: 'async' }),
    mkLink('unit:kafka', 'service://fraud-detection', { mode: 'async', evidence: 'tcp' }),
    mkLink('service://checkout', 'unit:pg', { evidence: 'tcp' }),
    mkLink('service://frontend', 'service://flagd'),
    mkLink('service://checkout', 'service://flagd'),
    mkLink('service://cart', 'service://flagd'),
    mkLink('service://ad', 'service://flagd'),
    mkLink('service://nginx', 'service://ruoyi'),
    mkLink('service://ruoyi', 'unit:ha1'),
    mkLink('service://ruoyi', 'unit:ha2', { evidence: 'tcp' }),
    mkLink('unit:ha1', 'unit:mysql', { evidence: 'tcp' }),
    mkLink('unit:ha1', 'unit:redis', { evidence: 'tcp' }),
    mkLink('unit:ha2', 'unit:mysql', { evidence: 'tcp' }),
    mkLink('unit:ha2', 'unit:redis', { evidence: 'tcp' }),
  ];

  const map: MapView = {
    systems: [
      { id: shopId, name: 'load-generator', derived: true, entry_ids: ['service://load-generator', 'service://fraud-detection'] },
      { id: webId, name: 'nginx', derived: true, entry_ids: ['service://nginx'] },
    ],
    components: [...shopComps, ...webComps],
    links,
    orphans: [],
    coverage: { with_health: 20, total: 20 },
    hosts: [{ id: 1, name: 'hadoop101' }],
  };

  const proj = projectFlowMap(map, {
    selectedSystem: 'all',
    enabledKinds: new Set<MapComponent['kind']>(['service', 'middleware', 'external', 'workload']),
    showWeak: true,
  });

  const webMembers = proj.laneMembers.get(webId) ?? [];
  expect(webMembers.map(c => c.key).sort()).toEqual(webComps.map(c => c.key).sort());

  const layout = buildFlowLayout(proj, { collapsedSystems: new Set() });
  for (const c of webComps) {
    expect(layout.result.nodes.has(c.key)).toBe(true);
  }
  const nx = layout.result.nodes.get('service://nginx')!.x;
  const rx = layout.result.nodes.get('service://ruoyi')!.x;
  const h1x = layout.result.nodes.get('unit:ha1')!.x;
  const h2x = layout.result.nodes.get('unit:ha2')!.x;
  const mx = layout.result.nodes.get('unit:mysql')!.x;
  const rdx = layout.result.nodes.get('unit:redis')!.x;
  expect(nx).toBeLessThan(rx);
  expect(rx).toBeLessThan(h1x);
  expect(h1x).toBe(h2x);
  expect(h1x).toBeLessThan(mx);
  expect(mx).toBe(rdx);

  for (const edgeId of [
    'service://nginx>service://ruoyi',
    'service://ruoyi>unit:ha1',
    'service://ruoyi>unit:ha2',
    'unit:ha1>unit:mysql',
    'unit:ha1>unit:redis',
    'unit:ha2>unit:mysql',
    'unit:ha2>unit:redis',
  ]) {
    expect(layout.result.routes.has(edgeId)).toBe(true);
  }

  captureFlowNodes.mockClear();
  renderToStaticMarkup(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          <FlowView map={map} onSelectNode={() => {}} />
        </TooltipProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );

  const canvasNodes = captureFlowNodes.mock.lastCall?.[0] ?? [];
  const cardIds = canvasNodes.filter(node => node.type === 'component').map(node => node.id);
  expect(cardIds.sort()).toEqual(map.components.map(c => c.key).sort());
  // Offscreen endpoints must be routable before the first DOM measurement.
  const byId = new Map(canvasNodes.map(node => [node.id, node]));
  const edges = captureFlowEdges.mock.lastCall?.[0] ?? [];
  expect(edges.length).toBeGreaterThan(0);
  for (const edge of edges) {
    const from = byId.get(edge.source)!;
    const to = byId.get(edge.target)!;
    expect(from.handles).toContainEqual(expect.objectContaining({ type: 'source', x: from.width, y: from.height! / 2 }));
    expect(to.handles).toContainEqual(expect.objectContaining({ type: 'target', x: 0, y: to.height! / 2 }));
  }
  for (const [laneId, { members }] of layout.laneGroupMeta) {
    const memberIds = new Set(members.map(c => c.key));
    const cardCount = cardIds.filter(id => memberIds.has(id)).length;
    const laneHeader = canvasNodes.find(node => node.type === 'lane' && node.id === laneId);
    expect(laneHeader?.data.componentCount).toBe(cardCount);
  }
});

it('never shows healthy summary when links are abnormal and reports coverage on partial/zero health maps', () => {
  const mkUnknown = (key: string): MapComponent => ({
    ...comp(key),
    status: 'unknown',
  });
  const renderHtml = (map: MapView) =>
    renderToStaticMarkup(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <TooltipProvider>
            <FlowView map={map} onSelectNode={() => {}} />
          </TooltipProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );

  const badLinkHtml = renderHtml({
    systems: [{ id: 'sys-1', name: 'sys-1', derived: false, entry_ids: ['entry'] }],
    components: [mkUnknown('entry'), mkUnknown('downstream')],
    links: [{ from: 'entry', to: 'downstream', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'bad', edge_ids: ['e1'] }],
    orphans: [],
    coverage: { with_health: 0, total: 2 },
    hosts: [],
  });
  expect(badLinkHtml).toContain('map.abnormalLinkCapsule');
  expect(badLinkHtml).not.toContain('summaryBar.healthy');
  expect(badLinkHtml).not.toContain('map.summaryNoIssues');

  const zeroCoverageHtml = renderHtml({
    systems: [{ id: 'sys-1', name: 'sys-1', derived: false, entry_ids: ['entry'] }],
    components: [mkUnknown('entry'), mkUnknown('downstream')],
    links: [{ from: 'entry', to: 'downstream', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e1'] }],
    orphans: [],
    coverage: { with_health: 0, total: 2 },
    hosts: [],
  });
  expect(zeroCoverageHtml).toContain('map.summaryNoHealthData');
  expect(zeroCoverageHtml).not.toContain('summaryBar.healthy');

  const partialCoverageHtml = renderHtml({
    systems: [{ id: 'sys-1', name: 'sys-1', derived: false, entry_ids: ['entry'] }],
    components: [comp('entry'), mkUnknown('downstream')],
    links: [{ from: 'entry', to: 'downstream', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e1'] }],
    orphans: [],
    coverage: { with_health: 6, total: 47 },
    hosts: [],
  });
  expect(partialCoverageHtml).toContain('map.summaryPartialCoverage');
  expect(partialCoverageHtml).not.toContain('summaryBar.healthy');

  const fullCoverageHtml = renderHtml({
    systems: [{ id: 'sys-1', name: 'sys-1', derived: false, entry_ids: ['entry'] }],
    components: [comp('entry'), comp('downstream')],
    links: [{ from: 'entry', to: 'downstream', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e1'] }],
    orphans: [],
    coverage: { with_health: 2, total: 2 },
    hosts: [],
  });
  expect(fullCoverageHtml).toContain('map.summaryNoIssues');
});

it('folds long-span (>=4 cols) collapsible async/tcp links into staggered stubs while keeping full routes for hover', () => {
  const nodes = [0, 1, 2, 3, 4, 5].map(r => ({ key: `n${r}`, w: 150, h: 44, rank: r, group: 'lane:0' }));
  const res = layoutLayered(
    nodes,
    [
      { from: 'n0', to: 'n1', weight: 2 },
      { from: 'n1', to: 'n2', weight: 2 },
      { from: 'n2', to: 'n3', weight: 2 },
      { from: 'n3', to: 'n4', weight: 2 },
      { from: 'n4', to: 'n5', weight: 2 },
      { from: 'n0', to: 'n4', weight: 1, collapsible: true },
      { from: 'n0', to: 'n5', weight: 1, collapsible: true },
      { from: 'n0', to: 'n3', weight: 1, collapsible: true }, // 3 cols < LONG_SPAN_MIN_COLS (4) -> not stubbed
      { from: 'n1', to: 'n5', weight: 1, collapsible: false }, // non-collapsible -> not stubbed
    ],
    { direction: 'LR', rankGap: 44, nodeGap: 10, groupGap: 16, groupPad: { top: 38, right: 12, bottom: 12, left: 12 } },
  );

  expect(LONG_SPAN_MIN_COLS).toBe(4);
  expect(res.stubs.has('n0>n4')).toBe(true);
  expect(res.stubs.has('n0>n5')).toBe(true);
  expect(res.stubs.has('n0>n3')).toBe(false);
  expect(res.stubs.has('n1>n5')).toBe(false);
  expect(res.routes.has('n0>n4')).toBe(true);
  expect(res.routes.has('n0>n5')).toBe(true);

  const s4 = res.stubs.get('n0>n4')!;
  const s5 = res.stubs.get('n0>n5')!;
  expect(s4.slotCount).toBe(2);
  expect(s4.points[0].y).not.toBe(s5.points[0].y);

  // Verify FlowView emits stub data for long-span async edges and FlowEdge renders stub markup.
  const longMap: MapView = {
    systems: [{ id: 's1', name: 'System', derived: false, entry_ids: ['n0'] }],
    components: [0, 1, 2, 3, 4].map(d => ({ ...comp(`n${d}`), depth: d, system_ids: ['s1'] })),
    links: [
      { from: 'n0', to: 'n1', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e01'] },
      { from: 'n1', to: 'n2', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e12'] },
      { from: 'n2', to: 'n3', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e23'] },
      { from: 'n3', to: 'n4', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e34'] },
      { from: 'n0', to: 'n4', mode: 'async', evidence: 'trace', protocol: 'kafka', status: 'ok', edge_ids: ['e04'] },
    ],
    orphans: [],
    coverage: { with_health: 5, total: 5 },
    hosts: [],
  };
  captureFlowEdges.mockClear();
  renderToStaticMarkup(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          <FlowView map={longMap} onSelectNode={() => {}} />
        </TooltipProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const edges = captureFlowEdges.mock.lastCall?.[0] ?? [];
  const longEdge = edges.find(e => e.id === 'n0>n4');
  expect((longEdge?.data as FlowEdgeData | undefined)?.stub?.targetLabel).toBe('n4');

  const edgeHtml = renderToStaticMarkup(
    <svg>
      <FlowEdge
        {...({
          id: 'n0>n4',
          source: 'n0',
          target: 'n4',
          data: longEdge?.data,
        } as unknown as Parameters<typeof FlowEdge>[0])}
      />
    </svg>,
  );
  expect(edgeHtml).toContain('data-edge-stub="true"');
  expect(edgeHtml).toContain('var(--font-sans)');
});

it('keeps component node positions identical across three data refresh rounds (status, RPS, system order)', () => {
  const mkSys = (id: string, entry: string) => ({ id, name: id, derived: false, entry_ids: [entry] });
  const c = (key: string, sysId: string, depth: number, status: MapComponent['status'] = 'ok'): MapComponent => ({
    ...comp(key),
    system_ids: [sysId],
    depth,
    status,
  });
  const makeMap = (rpsA: number, rpsB: number, reverseSystems: boolean, statusA: MapComponent['status']): MapView => ({
    systems: reverseSystems ? [mkSys('sys-b', 'b0'), mkSys('sys-a', 'a0')] : [mkSys('sys-a', 'a0'), mkSys('sys-b', 'b0')],
    components: [c('a0', 'sys-a', 0, statusA), c('a1', 'sys-a', 1), c('b0', 'sys-b', 0), c('b1', 'sys-b', 1)],
    links: [
      { from: 'a0', to: 'a1', mode: 'sync', evidence: 'trace', protocol: 'http', rps: rpsA, status: 'ok', edge_ids: ['ea'] },
      { from: 'b0', to: 'b1', mode: 'sync', evidence: 'trace', protocol: 'http', rps: rpsB, status: 'ok', edge_ids: ['eb'] },
    ],
    orphans: [],
    coverage: { with_health: 4, total: 4 },
    hosts: [],
  });

  const qc = new QueryClient();
  const renderRound = (map: MapView) => {
    captureFlowNodes.mockClear();
    renderToStaticMarkup(
      <MemoryRouter>
        <QueryClientProvider client={qc}>
          <TooltipProvider>
            <FlowView map={map} onSelectNode={() => {}} />
          </TooltipProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );
    return new Map(
      (captureFlowNodes.mock.lastCall?.[0] ?? [])
        .filter(n => n.type === 'component')
        .map(n => [n.id, n.position]),
    );
  };

  const r1 = renderRound(makeMap(20, 5, false, 'ok'));
  const r2 = renderRound(makeMap(2, 50, true, 'warn'));
  const r3 = renderRound(makeMap(15, 15, false, 'ok'));

  expect(r2).toEqual(r1);
  expect(r3).toEqual(r1);
});

it('uses >= 11px badge text in ComponentCard and sans-serif font on ArchSvg member chips', () => {
  const cardHtml = renderToStaticMarkup(
    <ComponentCard
      component={{ ...comp('entry'), role: 'entry', host_ids: [1, 2, 3, 4, 5, 6, 7, 8, 9] }}
      width={180}
      techLine="service"
      isNew
      hubInCount={5}
      showDeployDots
      hosts={[1, 2, 3, 4, 5, 6, 7, 8, 9].map(id => ({ id, name: `h${id}` }))}
    />,
  );
  expect(cardHtml).toContain('text-[11px]');
  expect(cardHtml).not.toContain('text-[10px]');
  expect(cardHtml).not.toContain('text-[9.5px]');

  const model = buildArchModel(
    {
      systems: [{ id: 's1', name: 'Sys', derived: false, entry_ids: ['a'] }],
      components: ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i'].map(k => ({
        ...comp(k),
        system_ids: ['s1'],
        depth: k === 'a' ? 0 : 1,
      })),
      links: ['b', 'c', 'd', 'e', 'f', 'g', 'h', 'i'].map(k => ({
        from: 'a',
        to: k,
        mode: 'sync' as const,
        evidence: 'trace' as const,
        protocol: 'http',
        status: 'ok' as const,
        edge_ids: [`a>${k}`],
      })),
      orphans: [],
      coverage: { with_health: 9, total: 9 },
      hosts: [],
    },
    { system: 'all', expanded: new Set(), showStatus: true, showProtocols: false },
  );
  const arch = layoutArch(model);
  const svgHtml = renderToStaticMarkup(<ArchSvg arch={arch} theme="screen" showStatus showProtocols={false} />);
  expect(svgHtml).toMatch(/<text[^>]*font-family="var\(--font-sans\)"[^>]*>b<\/text>/);
});

it('steps the Path Bar on bare Left/Right but not on keys a control already handled', () => {
  expect(pathBarArrowStep({ key: 'ArrowRight', defaultPrevented: false })).toBe(1);
  expect(pathBarArrowStep({ key: 'ArrowLeft', defaultPrevented: false })).toBe(-1);
  expect(pathBarArrowStep({ key: 'ArrowUp', defaultPrevented: false })).toBe(0);
  // A Segmented view switch prevents the default on its arrow keys before they reach the window.
  expect(pathBarArrowStep({ key: 'ArrowRight', defaultPrevented: true })).toBe(0);
  expect(pathBarArrowStep({ key: 'ArrowLeft', defaultPrevented: true })).toBe(0);
});

it('collapses the path banner behind a compact pill on narrow (<640px) viewports until expanded', () => {
  expect(shouldCollapsePathBar(375, false)).toBe(true);
  expect(shouldCollapsePathBar(639, false)).toBe(true);
  expect(shouldCollapsePathBar(375, true)).toBe(false);
  expect(shouldCollapsePathBar(640, false)).toBe(false);
  expect(shouldCollapsePathBar(1280, false)).toBe(false);
  expect(shouldCollapsePathBar(0, false)).toBe(false);
});
