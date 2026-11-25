import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../../ui';
import type { MapComponent, MapOrphan, MapView } from './api';
import { FlowView } from './FlowView';

vi.mock('../../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next } = await import('react-i18next');
  await i18n.use(initReactI18next).init({ lng: 'en', fallbackLng: false });
  return { default: i18n, i18n };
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
