import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import common from '../locales/en/common.json';
import { TooltipProvider } from '../ui';
import { AppShell } from './AppShell';
import { navCountsKey } from './navApi';

vi.mock('../i18n', () => ({ languages: [], default: { language: 'en' } }));
vi.mock('./AssistantDrawer', () => ({ AssistantDrawer: () => null, AssistantEntry: () => null }));
vi.mock('./CommandPalette', () => ({ CommandPalette: () => null, CommandPaletteTrigger: () => null }));
vi.mock('./sidebarFold', async importOriginal => ({
  ...await importOriginal<typeof import('./sidebarFold')>(),
  useSidebarFolded: () => false,
  useExpandedGroups: () => ({ observe: true, assets: true }),
}));

it('keeps an unconnected sidebar child clickable at full dim-text contrast', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { common, assistant: {} } } });
  const client = new QueryClient();
  client.setQueryData(navCountsKey, { items: { topology: { state: 'absent' } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/home']}>
          <TooltipProvider>
            <AppShell user={{ id: 1, username: 'admin', display_name: '', role: 'admin', initial_password: false, must_change_password: false }} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const link = html.match(/<a\b[^>]*href="\/topology"[^>]*>/)?.[0];
  expect(link).toMatch(/class="[^"]*\btext-dim[ "]/);
});

it('hides consolidated devices and kube children in sidebar while highlighting assets when active', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { common, assistant: {} } } });
  const client = new QueryClient();
  const user = { id: 1, username: 'admin', display_name: '', role: 'admin' as const, initial_password: false, must_change_password: false };

  const renderShell = (route: string) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[route]}>
          <TooltipProvider>
            <AppShell user={user} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );

  const onHome = renderShell('/');
  expect(onHome).toContain('href="/assets"');
  expect(onHome).toContain('href="/security"');
  expect(onHome).toContain('href="/terminal"');
  expect(onHome).not.toContain('href="/devices"');
  expect(onHome).not.toContain('href="/kube"');

  for (const activeRoute of ['/devices/hosts', '/kube/clusters']) {
    const html = renderShell(activeRoute);
    expect(html).toMatch(/class="nav-group"[^>]*data-ancestor="true"[^>]*><a[^>]*href="\/assets"/);
  }
});
