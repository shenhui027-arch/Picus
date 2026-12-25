import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import datasources from '../../locales/en/datasources.json';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const { UnbindList } = await import('./SourceDrawer');
const { LogStoreFields, LogStoreProbeCard } = await import('./LogStoreFields');
const { ecsDefaultFields } = await import('./api');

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

it('renders ES/OpenSearch log store fields and per-index read-only probe results', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { datasources, ui: { tags: { remove: 'Remove {{word}}' } } } } });

  const fieldsHtml = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <LogStoreFields
        draft={{
          url: 'https://es.internal:9200',
          public_url: '',
          auth_type: 'api_key',
          username: '',
          secret: '',
          grafana_uid: '',
          engine: 'elasticsearch',
          environment: 'prod',
          indices: ['logs-app-*', 'filebeat-*'],
          fields: { ...ecsDefaultFields, service: 'app.name' },
        }}
        change={() => {}}
        fieldError={() => undefined}
      />
    </I18nextProvider>,
  );
  expect(fieldsHtml).toContain('prod');
  expect(fieldsHtml).toContain('logs-app-*');
  expect(fieldsHtml).toContain('filebeat-*');
  expect(fieldsHtml).toContain(datasources.form.resetEcs);

  const probeHtml = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <LogStoreProbeCard
        result={{
          name: 'Elasticsearch',
          role: 'logs',
          status: 'forbidden',
          code: 'index_forbidden',
          detail: 'partial forbidden',
          value: 42,
          engine: 'elasticsearch',
          detected_engine: 'elasticsearch',
          version: '8.19.0',
          cluster_name: 'prod-logs',
          indices_checked: ['logs-app-*', 'logs-sec-*'],
          indices_accessible: ['logs-app-*'],
          indices_errors: { 'logs-sec-*': 'forbidden' },
        }}
      />
    </I18nextProvider>,
  );
  expect(probeHtml).toContain('Elasticsearch 8.19.0');
  expect(probeHtml).toContain('prod-logs');
  expect(probeHtml).toContain('logs-app-*');
  expect(probeHtml).toContain('logs-sec-*');
  expect(probeHtml).toContain(datasources.probe.indexStatus.ok);
  expect(probeHtml).toContain(datasources.probe.indexStatus.forbidden);
});
