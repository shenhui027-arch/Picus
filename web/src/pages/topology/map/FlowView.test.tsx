import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactFlowProps } from '@xyflow/react';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../../ui';
import type { MapComponent, MapLink, MapOrphan, MapView } from './api';
import { buildFlowLayout, computeFitViewport, FlowView, projectFlowMap } from './FlowView';

const { captureFlowNodes } = vi.hoisted(() => ({
  captureFlowNodes: vi.fn<(nodes: NonNullable<ReactFlowProps['nodes']>) => void>(),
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
      return <actual.ReactFlow {...props} />;
    },
  };
});

const comp = (key: string, kind: MapComponent['kind'] = 'service'): MapComponent => ({
  key, name: key, kind, family: '', abbr: '', tier: kind === 'service' ? 'app' : 'middleware', role: '',
  system_ids: ['sys'], depth: 0, instances: 1, topology: 'single', host_ids: [], node_ids: [1], status: 'ok',
});

it('renders every orphan reason the server can send without crashing', () => {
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
  expect(render).not.toThrow();
});

it('fits wide multi-swimlane graphs completely inside the viewport with lower min zoom', () => {
  const bounds = { minX: 12, minY: 8, width: 1640, height: 520 };
  const container = { width: 1208, height: 720 };
  const padding = { x: 20, top: 28, bottom: 60 };
  const vp = computeFitViewport(container, bounds, padding)!;
  expect(vp).not.toBeNull();
  expect(vp.zoom).toBeGreaterThanOrEqual(0.25);
  expect(vp.zoom).toBeLessThan(0.85);
  expect(vp.x + bounds.minX * vp.zoom).toBeGreaterThanOrEqual(padding.x - 0.5);
  expect(vp.x + (bounds.minX + bounds.width) * vp.zoom).toBeLessThanOrEqual(container.width - padding.x + 0.5);
  expect(vp.y + bounds.minY * vp.zoom).toBeGreaterThanOrEqual(padding.top - 0.5);
  expect(vp.y + (bounds.minY + bounds.height) * vp.zoom).toBeLessThanOrEqual(container.height - padding.bottom + 0.5);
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
  for (const [laneId, { members }] of layout.laneGroupMeta) {
    const memberIds = new Set(members.map(c => c.key));
    const cardCount = cardIds.filter(id => memberIds.has(id)).length;
    const laneHeader = canvasNodes.find(node => node.type === 'lane' && node.id === laneId);
    expect(laneHeader?.data.componentCount).toBe(cardCount);
  }
});

it('never shows healthy summary when links are abnormal and avoids overclaiming on healthy/unknown maps', () => {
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

  const noIssueHtml = renderHtml({
    systems: [{ id: 'sys-1', name: 'sys-1', derived: false, entry_ids: ['entry'] }],
    components: [mkUnknown('entry'), mkUnknown('downstream')],
    links: [{ from: 'entry', to: 'downstream', mode: 'sync', evidence: 'trace', protocol: 'http', status: 'ok', edge_ids: ['e1'] }],
    orphans: [],
    coverage: { with_health: 0, total: 2 },
    hosts: [],
  });
  expect(noIssueHtml).toContain('map.summaryNoIssues');
  expect(noIssueHtml).not.toContain('summaryBar.healthy');
});
