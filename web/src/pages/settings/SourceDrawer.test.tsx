import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import datasources from '../../locales/en/datasources.json';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const { UnbindList } = await import('./SourceDrawer');
const { LogStoreFields, LogStoreProbeCard } = await import('./LogStoreFields');
const { SourceInspectCard } = await import('./SourceInspectCard');
const { ecsDefaultFields, mergeInferredFields } = await import('./api');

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

it('merges inferred ES fields without blanking undetected keys and renders inspect cards across components', async () => {
  const merged = mergeInferredFields(ecsDefaultFields, {
    timestamp: 'ts',
    service: 'app.name',
    level: 'severity',
    trace_id: '',
    message: 'msg',
    host: 'node.name',
    environment: 'deploy_env',
  });
  expect(merged).toEqual({
    timestamp: 'ts',
    service: 'app.name',
    level: 'severity',
    trace_id: ecsDefaultFields.trace_id,
    message: 'msg',
    host: 'node.name',
    environment: 'deploy_env',
  });

  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { datasources } } });

  const esHtml = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <SourceInspectCard
        result={{
          kind: 'elasticsearch',
          status: 'ok',
          version: '8.19.0',
          summary: 'Sampled 5 docs and inferred 7 ECS fields',
          sampled_count: 5,
          fields: {
            timestamp: '@timestamp',
            service: 'app.name',
            level: 'log.level',
            trace_id: 'trace.id',
            message: 'msg',
            host: 'host.name',
            environment: 'env',
          },
          confidence: { timestamp: 'high', service: 'high', level: 'medium' },
          detected_services: ['checkout', 'payment'],
          preview_rows: [{ '@timestamp': '2026-12-25T15:00:00Z', 'app.name': 'checkout', msg: 'timeout' }],
        }}
        onApplyFields={() => {}}
      />
    </I18nextProvider>,
  );
  expect(esHtml).toContain(datasources.inspect.applyFields);
  expect(esHtml).toContain('app.name');
  expect(esHtml).toContain('checkout');

  const emptyHtml = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <SourceInspectCard
        result={{ kind: 'elasticsearch', status: 'empty', summary: 'No samples', fields: ecsDefaultFields }}
        onApplyFields={() => {}}
      />
    </I18nextProvider>,
  );
  expect(emptyHtml).not.toContain(datasources.inspect.applyFields);
  expect(esHtml).toContain(datasources.inspect.confidence.high);

  const promHtml = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <SourceInspectCard
        result={{
          kind: 'prometheus',
          status: 'ok',
          version: '2.55.0',
          summary: 'Prometheus readable: 120 metrics, 4 services',
          capabilities: { node_exporter: true, spanmetrics: true, cadvisor: false },
          detected_services: ['api-gateway', 'orders'],
          detected_metrics: ['node_cpu_seconds_total', 'traces_spanmetrics_calls_total'],
          recommendations: ['Enable spanmetrics anomaly rules'],
        }}
      />
    </I18nextProvider>,
  );
  expect(promHtml).toContain('v2.55.0');
  expect(promHtml).toContain('node_cpu_seconds_total');
  expect(promHtml).toContain('api-gateway');
  expect(promHtml).toContain('Enable spanmetrics anomaly rules');
  expect(promHtml).not.toContain(datasources.inspect.applyFields);
});
