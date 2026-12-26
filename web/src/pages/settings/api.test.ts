import { expect, it, vi } from 'vitest';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));
const api = vi.fn();
vi.mock('../../lib/api', async importOriginal => ({ ...await importOriginal<object>(), api: (...args: unknown[]) => api(...args) }));

const { ecsDefaultFields, isLogStoreKind, isValidLogIndexPattern, logStoreAuthTypes, previewReset, resetSource, savedDraft, sourcePath } = await import('./api');

it('previews the unbinding, then saves naming the confirmed set', () => {
  expect(sourcePath('grafana', { dryRun: true })).toBe('/datasources/grafana?dry_run=1');
  expect(new URL(sourcePath('grafana', { confirmed: ['loki:1', 'prometheus:2'] }), 'http://x').searchParams.get('confirm_unbind')).toBe('loki:1,prometheus:2');
  // Nothing to unbind is still a confirmation: a binding that appears meanwhile is refused rather than dropped unseen.
  expect(sourcePath('grafana', { confirmed: [] })).toBe('/datasources/grafana?confirm_unbind=');
  expect(sourcePath('loki')).toBe('/datasources/loki');
});

it('resets Grafana the same way: preview on DELETE, then name the confirmed set', async () => {
  api.mockResolvedValue({ items: [], total: 0 });
  await previewReset('grafana');
  expect(api).toHaveBeenLastCalledWith('/datasources/grafana?dry_run=1', { method: 'DELETE' });
  await resetSource({ kind: 'grafana', confirmed: [] });
  expect(api).toHaveBeenLastCalledWith('/datasources/grafana?confirm_unbind=', { method: 'DELETE' });
  await resetSource({ kind: 'loki' });
  expect(api).toHaveBeenLastCalledWith('/datasources/loki', { method: 'DELETE' });
});

it('supports elasticsearch and opensearch log stores with api_key auth and index validation', () => {
  expect(isLogStoreKind('elasticsearch')).toBe(true);
  expect(isLogStoreKind('opensearch')).toBe(true);
  expect(isLogStoreKind('loki')).toBe(false);
  expect(logStoreAuthTypes).toContain('api_key');
  expect(sourcePath('elasticsearch')).toBe('/datasources/elasticsearch');
  expect(sourcePath('opensearch')).toBe('/datasources/opensearch');

  expect(isValidLogIndexPattern('logs-prod-*')).toBe(true);
  expect(isValidLogIndexPattern('filebeat-8.19-*')).toBe(true);
  expect(isValidLogIndexPattern('*')).toBe(false);
  expect(isValidLogIndexPattern('**')).toBe(false);
  expect(isValidLogIndexPattern('_all')).toBe(false);
  expect(isValidLogIndexPattern('logs..prod')).toBe(false);
  expect(isValidLogIndexPattern('   ')).toBe(false);

  const source = {
    kind: 'elasticsearch',
    name: 'Elasticsearch',
    url: 'https://es.prod.internal:9200',
    public_url: '',
    auth_type: 'api_key',
    username: '',
    has_secret: true,
    secret_unreadable: false,
    origin: 'saved',
    updated_at: null,
    updated_by: 'admin',
    grafana_uid: '',
    grafana_name: '',
    engine: 'elasticsearch',
    environment: 'prod',
    indices: ['logs-app-*'],
    fields: { service: 'kubernetes.labels.app' },
  } satisfies Parameters<typeof savedDraft>[0];
  const draft = savedDraft(source);
  expect(draft.auth_type).toBe('api_key');
  expect(draft.environment).toBe('prod');
  expect(draft.indices).toEqual(['logs-app-*']);
  expect(draft.fields?.service).toBe('kubernetes.labels.app');
  expect(draft.fields?.timestamp).toBe('@timestamp');
  expect(draft.fields?.environment).toBe('');
  expect(savedDraft({ ...source, fields: ecsDefaultFields }).fields?.environment).toBe('service.environment');
  expect(savedDraft({ ...source, kind: 'opensearch', fields: { environment: 'env' } }).fields?.environment).toBe('env');
});
