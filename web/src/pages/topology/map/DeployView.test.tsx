import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../../ui';
import type { MapComponent, MapView } from './api';
import { DeployView } from './DeployView';

vi.mock('../../../i18n', async () => {
  const i18next = (await import('i18next')).default;
  const { initReactI18next } = await import('react-i18next');
  const enTopology = (await import('../../../locales/en/topology.json')).default;
  if (!i18next.isInitialized) {
    await i18next.use(initReactI18next).init({
      lng: 'en',
      fallbackLng: 'en',
      resources: { en: { topology: enTopology } },
      interpolation: { escapeValue: false },
    });
  }
  return { default: i18next };
});

function comp(overrides: Partial<MapComponent> & Pick<MapComponent, 'key' | 'name'>): MapComponent {
  return {
    kind: 'service',
    family: 'custom',
    abbr: 'SV',
    tier: 'app',
    role: '',
    system_ids: [],
    depth: 1,
    instances: 1,
    topology: 'single',
    host_ids: [],
    node_ids: [],
    status: 'ok',
    ...overrides,
  };
}

function makeView(partial: Partial<MapView> = {}): MapView {
  return {
    systems: [],
    components: [],
    links: [],
    orphans: [],
    coverage: { with_health: 0, total: 0 },
    hosts: [],
    ...partial,
  };
}

describe('DeployView', () => {
  it('renders host cards, selected chip state, tray summary, and omits empty metric rows', () => {
    const map = makeView({
      systems: [{ id: 'sys-1', name: 'Storefront', derived: false, entry_ids: ['api-gw'] }],
      components: [
        comp({
          key: 'api-gw',
          name: 'api-gateway',
          system_ids: ['sys-1'],
          instances: 2,
          host_ids: [1, 2],
          status: 'ok',
        }),
        comp({
          key: 'orphan-svc',
          name: 'orphan-svc',
          host_ids: [],
          status: 'unknown',
        }),
      ],
      hosts: [
        { id: 1, name: 'host-a' },
        { id: 2, name: 'host-b' },
      ],
      coverage: { with_health: 1, total: 2 },
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const html = renderToStaticMarkup(
      <MemoryRouter>
        <QueryClientProvider client={qc}>
          <TooltipProvider>
            <DeployView map={map} selectedKey="api-gw" onSelect={() => {}} />
          </TooltipProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );

    expect(html).toContain('host-a');
    expect(html).toContain('host-b');
    expect(html).toContain('api-gateway');
    expect(html).toContain('>1/2</span>');
    expect(html).toContain('>2/2</span>');
    expect(html).toContain('data-deploy-chip="api-gw" data-deploy-host="1" aria-pressed="true"');
    expect(html).toContain('data-deploy-chip="api-gw" data-deploy-host="2" aria-pressed="true"');
    expect(html).not.toMatch(/>(?:CPU|Memory|Disk)<\/span>/);
    expect(html).toContain('aria-label="Expand docked items"');
    expect(html).toMatch(/>Unassigned components<\/span><span[^>]*>1<\/span>/);
    expect(html).not.toContain('orphan-svc');
  });
});
