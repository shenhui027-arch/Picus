import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import devices from '../../locales/en/devices.json';
import { ResourcesHeader } from './ResourcesHeader';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('allows horizontal tab scrolling without vertical overflow or a negative tab margin', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { devices } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter initialEntries={['/devices']}>
          <ResourcesHeader />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );

  const tabs = html.match(/<nav\b[^>]*>.*?<\/nav>/)?.[0] ?? '';
  const classes = tabs.match(/<nav\b[^>]* class="([^"]+)"/)?.[1].split(' ');
  expect(classes).toEqual(expect.arrayContaining(['overflow-x-auto', 'overflow-y-hidden']));
  expect(tabs).not.toContain('-mb-px');
  expect(tabs).toMatch(/<a\b(?=[^>]*\bhref="\/devices")(?=[^>]*\baria-current="page")(?=[^>]*\bborder-accent-fg\b)/);
});
