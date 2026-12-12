import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import inspections from '../locales/en/inspections.json';
import { InspectionsPage } from '../pages/inspections/InspectionsPage';
import { EmptyState } from './index';

vi.mock('../i18n', () => ({ default: { language: 'en' } }));

it('puts the sole primary action in the empty list and keeps embedded states compact', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { inspections } } });
  const client = new QueryClient();
  client.setQueryData(['me'], { role: 'admin' });
  client.setQueryData(['inspections', 'tasks'], { items: [], total: 0 });

  const page = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/inspections']}>
          <InspectionsPage />
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const primaryButtons = page.match(/<button\b[^>]*\bpicus-button--primary\b[^>]*>[^<]*<\/button>/g) ?? [];
  expect(primaryButtons).toHaveLength(1);
  expect(primaryButtons[0]).toContain(inspections.create);
  expect(page.slice(page.indexOf('role="status"'))).toContain(primaryButtons[0]);

  const compact = renderToStaticMarkup(<EmptyState compact title={inspections.loading} />);
  expect(compact).toMatch(/^<div role="status" class="[^"]*\bitems-start\b/);
  expect(compact).not.toContain('min-h-');
});
