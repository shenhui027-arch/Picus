import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import datasources from '../../locales/en/datasources.json';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const { UnbindList } = await import('./SourceDrawer');

it('lists each source a Grafana change unbinds with where it falls back to', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { datasources } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <UnbindList items={[
        { kind: 'loki', name: 'Loki', grafana_name: 'loki-prod', fallback_url: 'http://loki:3100', confirm_token: 'loki:1' },
        { kind: 'tempo', name: 'Tempo', grafana_name: '', fallback_url: '', confirm_token: 'tempo:2' },
      ]} />
    </I18nextProvider>,
  );
  expect(html).toContain('loki-prod');
  expect(html).toContain('http://loki:3100');
  expect(html).toContain(datasources.unbind.noFallback);
});
