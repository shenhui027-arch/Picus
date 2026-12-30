import { QueryClient, QueryClientProvider, type UseQueryResult } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import telemetryZh from '../../locales/zh-CN/telemetry.json';
import telemetryEn from '../../locales/en/telemetry.json';
import { ApiError } from '../../lib/api';
import { TooltipProvider } from '../../ui';
import type { LogLine, LogQueryResult, LogRecordRef } from './logsApi';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui', async importOriginal => ({
  ...await importOriginal<typeof import('../../ui')>(),
  Drawer: ({ open, children }: { open: boolean; children: ReactNode }) => open ? children : null,
}));
vi.mock('../../lib/session', () => ({
  useIsAdmin: () => true,
  useTimezone: () => 'UTC',
}));

const { classifyLogState, LogCoverageBanner, StructuredLogEmptyOrError } = await import('./LogCoverageBanner');
const { ContextLinesList, LogRecordDrawer, RecordUnavailableState } = await import('./LogRecordDrawer');
const { LogSourceSelector } = await import('./StructuredLogBar');
const { LogTable } = await import('./LogTable');
const { LogsPage, resolveRetainedStructuredData } = await import('./LogsPage');

async function makeI18n(lng: 'zh-CN' | 'en' = 'zh-CN') {
  const i18n = createInstance();
  await i18n.init({
    lng,
    resources: {
      'zh-CN': { telemetry: telemetryZh },
      en: { telemetry: telemetryEn },
    },
  });
  return i18n;
}

async function renderLogs(client: QueryClient, search = '') {
  const i18n = await makeI18n();
  return renderToStaticMarkup(
    <MemoryRouter initialEntries={[`/explore?tab=logs&from=100&to=400${search}`]}>
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <TooltipProvider><LogsPage /></TooltipProvider>
        </I18nextProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  );
}

it('keeps partial scope distinct from a shard error and never claims an exact total or a verified empty result', async () => {
  const client = new QueryClient();
  const source = 'elasticsearch';
  client.setQueryData(['telemetry', 'config'], {
    default_log_source: source, log_sources: [{ kind: source, name: 'Elasticsearch' }], explore: {},
  });
  const query = { source, service: '', environment: 'prod', level: '', trace_id: '', host: '', indices: [], keyword: '', order: 'desc' };
  const key = ['telemetry', 'logs', 'structured', source, query, 100, 400, 0, 200, ''];
  const coverage = { complete: false, status: 'partial', shards_successful: 3, shards_total: 3, shards_failed: 0 } as const;
  const url = '&source=elasticsearch&environment=prod';
  for (const items of [[], [{ time: 130000, line: 'verified row', service: 'shop', level: 'error', labels: {} }]]) {
    const page = { items, total: items.length, hits_total: 962, limit: 200, coverage };
    client.setQueryData(key, page);
    const html = await renderLogs(client, url);
    expect(html).toContain(items.length ? telemetryZh.logs.coverage.partialTitle : telemetryZh.logs.coverage.unverifiedEmpty);
    expect(html).not.toContain(telemetryZh.logs.coverage.partialShardsTitle);
    expect(html).not.toContain(telemetryZh.logs.coverage.verifiedZeroTitle);
    expect(html).not.toContain('962');
    if (items.length) expect(html).toContain('verified row');
    expect(classifyLogState({ ...page, coverage: { ...coverage, timed_out: true } }, null)).toBe('timeout');
  }
});

it('offers one configuration action for missing Loki, keeping a local aggregation failure away from successful rows', async () => {
  const client = new QueryClient();
  client.setQueryData(['telemetry', 'config'], { log_sources: [], explore: {} });
  const missing = await renderLogs(client);
  expect(missing.match(/href="\/settings\/datasources"/g)).toHaveLength(1);
  expect(missing).toContain(telemetryZh.errors.loki_not_configured);
  expect(missing).not.toContain(telemetryZh.common.retry);
  expect(missing).not.toContain(`aria-label="${telemetryZh.logs.facets.label}"`);
  expect(missing).not.toContain(`aria-label="${telemetryZh.logs.volume.label}"`);

  const source = 'opensearch';
  client.setQueryData(['telemetry', 'config'], {
    default_log_source: source, log_sources: [{ kind: source, name: 'OpenSearch', fields: { service: 'svc', level: 'severity' } }], explore: {},
  });
  const legacy = await renderLogs(client, '&q=' + encodeURIComponent('{service_name="checkout"}'));
  expect(legacy).toContain(telemetryZh.errors.loki_not_configured);
  expect(legacy).not.toContain(`aria-label="${telemetryZh.logs.volume.label}"`);
  const query = { source, service: '', environment: 'prod', level: '', trace_id: '', host: '', indices: [], keyword: '', order: 'desc' };
  client.setQueryData(['telemetry', 'logs', 'structured', source, query, 100, 400, 0, 200, ''], {
    items: [{ time: 130000, line: 'visible in prod', service: 'shop', level: 'error', labels: {} }],
    total: 1, hits_total: 1, limit: 200,
  });
  const facets = ['telemetry', 'logs', 'facets', query, 100, 400, 0];
  const service = { label: 'service_name', values: [{ value: 'shop', count: 1 }] };
  const level = { label: 'detected_level', values: [{ value: 'error', count: 1 }] };
  client.setQueryData(facets, { items: [service, level] });
  client.setQueryData(['telemetry', 'logs', 'volume', query, 100, 400], {
    source_kind: source, step: 5, count: 0, items: [], coverage: { complete: false },
  });
  const url = '&source=opensearch&environment=prod';
  const partial = await renderLogs(client, url);
  expect(partial).toContain('visible in prod');
  expect(partial).toContain(telemetryZh.logs.volume.incomplete);
  expect(partial).toContain(`aria-label="${telemetryZh.logs.volume.topServices}"`);
  expect(partial).toContain(`aria-label="${telemetryZh.logs.facets.label}"`);
  client.setQueryData(facets, { items: [{ ...service, values: [] }, level] });
  const withoutService = await renderLogs(client, url);
  expect(withoutService).not.toContain(telemetryZh.logs.volume.topServices);
  expect(withoutService).toContain(`aria-label="${telemetryZh.logs.facets.label}"`);
  expect(withoutService).toContain('visible in prod');
});

it('uses the probed Loki environment alias and shows the effective scope when both labels are absent', async () => {
  const client = new QueryClient();
  client.setQueryData(['telemetry', 'config'], { loki_service_label: 'app', log_sources: [{ kind: 'loki', name: 'Loki' }], explore: {} });
  const selector = '{app="shop"}';
  const labelKey = (name: string) => ['telemetry', 'log-label', name, selector, 100, 400];
  const seed = (query: string, line: string) => client.setQueryData(['telemetry', 'logs', 'query', query, 100, 400], {
    items: [{ time: 130000, line, service: 'shop', level: 'info', labels: {} }], total: 1, limit: 200,
  });
  seed('{app="shop",deployment_environment="prod"}', 'matched by legacy label');
  seed(selector, 'matched by service only');
  client.setQueryData(labelKey('deployment_environment_name'), []);
  client.setQueryData(labelKey('deployment_environment'), ['prod']);
  const search = '&service=shop&environment=prod';
  const notice = telemetryZh.scope.partial.replace('{{scope}}', 'shop');
  const legacy = await renderLogs(client, search);
  expect(legacy).toContain('matched by legacy label');
  expect(legacy).not.toContain(notice);
  client.setQueryData(labelKey('deployment_environment'), []);
  const partial = await renderLogs(client, search);
  expect(partial).toContain('matched by service only');
  expect(partial).toContain(notice);
  expect(partial).not.toContain('matched by legacy label');
});

it('shows only the requested original and keeps the record and context caches separate per revision', async () => {
  const i18n = await makeI18n();
  const client = new QueryClient();
  const legacy: LogRecordRef = { source: 'elasticsearch', index: 'logs-a', doc_id: 'doc-1' };
  const original = { ...legacy, revision: 'v1.first' };
  const replacement = { ...legacy, revision: 'v1.second' };
  const render = (recordRef: LogRecordRef) => renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <TooltipProvider><LogRecordDrawer recordRef={recordRef} onClose={() => {}} /></TooltipProvider>
      </I18nextProvider>
    </QueryClientProvider>,
  );
  const queries = (kind: string) => client.getQueryCache().findAll({ queryKey: ['telemetry', 'logs', kind] });
  render(original);
  const key = queries('record')[0].queryKey;
  const seed = (record_ref: LogRecordRef, message: string) =>
    client.setQueryData(key, { available: true, record_ref, document: { message } });
  seed(original, 'original-content');
  expect(render(original)).toContain('original-content');
  expect(render(replacement)).not.toContain('original-content');
  for (const kind of ['record', 'context']) expect(queries(kind)).toHaveLength(2);
  seed(replacement, 'replacement-content');
  expect(render(original)).toContain(telemetryZh.logs.record.changedTitle);
  expect(render(original)).not.toContain('replacement-content');
  client.setQueryData(key, { available: false, record_ref: original, reason: 'record_changed' });
  expect(render(original)).toContain(telemetryZh.logs.record.changedTitle);
  seed(legacy, 'unverified-content');
  for (const ref of [legacy, original, { ...legacy, revision: '[REDACTED]' }]) {
    const html = render(ref);
    expect(html).toContain(telemetryZh.logs.record.unverifiedTitle);
    expect(html).not.toContain('unverified-content');
  }
});

it('groups same-time peers with their anchor, shows truncation and accepts older responses', async () => {
  const i18n = await makeI18n('en');
  const line = (message: string, index: string): LogLine => ({
    time: 120000, line: message, level: 'info', service: 'api', labels: {},
    record_ref: { source: 'elasticsearch', index, doc_id: 'same-id' },
  });
  const render = (showPeers: boolean) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <ContextLinesList
        anchor={line('current-document', 'logs-2')}
        context={{
          before: [line('prior-document', 'logs-1')], after: [line('later-document', 'logs-4')],
          ...(showPeers && { same_time: [line('peer-document', 'logs-3')], same_time_truncated: true }),
        }}
        timeZone="UTC"
        onSelectRecord={() => {}}
      />
    </I18nextProvider>,
  );
  const html = render(true);
  const group = html.slice(html.indexOf('<section'), html.indexOf('</section>'));
  expect(group).toContain(telemetryEn.logs.record.sameTime);
  expect(group).toContain(telemetryEn.logs.record.sameTimeTruncated);
  expect(group).toContain('current-document');
  expect(group).toContain('peer-document');
  expect(group).not.toMatch(/prior-document|later-document/);
  expect(html.match(/peer-document/g)).toHaveLength(1);
  expect(render(false)).not.toContain(telemetryEn.logs.record.sameTime);
});

describe('classifyLogState', () => {
  it('marks verified_empty ONLY when coverage.complete is true and total is 0', () => {
    expect(
      classifyLogState(
        {
          items: [],
          total: 0,
          limit: 200,
          status: 'complete',
          coverage: {
            status: 'complete',
            complete: true,
            shards_total: 12,
            shards_successful: 12,
            shards_failed: 0,
          },
        },
        null,
      ),
    ).toBe('verified_empty');
  });

  it('never classifies partial_shards_failed as verified_empty even when 0 items returned', () => {
    expect(
      classifyLogState(
        {
          items: [],
          total: 0,
          limit: 200,
          status: 'partial_shards_failed',
          coverage: {
            status: 'partial_shards_failed',
            complete: false,
            shards_total: 10,
            shards_successful: 8,
            shards_failed: 2,
            shard_errors: [{ index: 'logs-prod-01', shard: 3, reason: 'circuit_breaking_exception' }],
          },
        },
        null,
      ),
    ).toBe('partial_shards_failed');
  });

  it('classifies 410 cursor_expired, 403 forbidden, and 504 timeout explicitly', () => {
    expect(classifyLogState(undefined, new ApiError(410, 'expired', 'telemetry.cursor_expired'))).toBe('cursor_expired');
    expect(classifyLogState(undefined, new ApiError(403, 'denied', 'telemetry.log_source_forbidden'))).toBe('forbidden');
    expect(classifyLogState(undefined, new ApiError(504, 'timeout', 'telemetry.query_timeout'))).toBe('timeout');
    expect(
      classifyLogState(
        {
          items: [],
          total: 0,
          limit: 200,
          status: 'timeout',
          coverage: { status: 'timeout', complete: false, timed_out: true, shards_total: 5, shards_successful: 3, shards_failed: 0 },
        },
        null,
      ),
    ).toBe('timeout');
  });
});

describe('LogCoverageBanner & RecordUnavailableState rendering', () => {
  it('renders partial shard ratio, cursor_expired CTA, forbidden, timeout, and verified zero hits', async () => {
    const i18n = await makeI18n('zh-CN');

    const partialHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <LogCoverageBanner
          state="partial_shards_failed"
          coverage={{
            status: 'partial_shards_failed',
            complete: false,
            shards_total: 10,
            shards_successful: 8,
            shards_failed: 2,
            shard_errors: [{ index: 'logs-prod-01', shard: 3, reason: 'shard unavailable' }],
          }}
        />
      </I18nextProvider>,
    );
    expect(partialHtml).toContain('8 / 10');
    expect(partialHtml).toContain('部分分片查询失败');

    const expiredHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <LogCoverageBanner state="cursor_expired" onRestartQuery={() => {}} />
      </I18nextProvider>,
    );
    expect(expiredHtml).toContain('查询快照已过期，请重新查询');
    expect(expiredHtml).toContain('重新查询');

    const verifiedEmptyHtml = renderToStaticMarkup(
      <MemoryRouter>
        <I18nextProvider i18n={i18n}>
          <StructuredLogEmptyOrError
            state="verified_empty"
            coverage={{ status: 'complete', complete: true, shards_total: 6, shards_successful: 6, shards_failed: 0 }}
            onRetry={() => {}}
            onRestartQuery={() => {}}
          />
        </I18nextProvider>
      </MemoryRouter>,
    );
    expect(verifiedEmptyHtml).toContain('已确认零命中');
    expect(verifiedEmptyHtml).toContain('6 / 6');

    const forbiddenHtml = renderToStaticMarkup(
      <MemoryRouter>
        <I18nextProvider i18n={i18n}>
          <StructuredLogEmptyOrError
            state="forbidden"
            onRetry={() => {}}
            onRestartQuery={() => {}}
          />
        </I18nextProvider>
      </MemoryRouter>,
    );
    expect(forbiddenHtml).toContain('权限不足');
    expect(forbiddenHtml).not.toContain('已确认零命中');

    const timeoutHtml = renderToStaticMarkup(
      <MemoryRouter>
        <I18nextProvider i18n={i18n}>
          <StructuredLogEmptyOrError
            state="timeout"
            onRetry={() => {}}
            onRestartQuery={() => {}}
          />
        </I18nextProvider>
      </MemoryRouter>,
    );
    expect(timeoutHtml).toContain('查询超时');
    expect(timeoutHtml).not.toContain('已确认零命中');
  });

  it('explicitly states purged/unavailable original log records will not be substituted', async () => {
    const i18n = await makeI18n('zh-CN');
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <RecordUnavailableState
          reason="record_unavailable"
          recordRef={{
            source: 'elasticsearch',
            index: 'logs-prod-2026.12.25',
            doc_id: 'doc-999',
            environment: 'prod',
          }}
        />
      </I18nextProvider>,
    );
    expect(html).toContain('原始日志记录已清理或不可用（不会用重新搜索结果替代原件）');
    expect(html).toContain('logs-prod-2026.12.25');
    expect(html).toContain('doc-999');
  });

  it('keeps Loki-only configurations free of extra source selector chrome', async () => {
    const i18n = await makeI18n('zh-CN');
    const lokiOnly = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <LogSourceSelector
          sources={[{ kind: 'loki', name: 'Loki', engine: 'loki' }]}
          value="loki"
          onChange={() => {}}
        />
      </I18nextProvider>,
    );
    expect(lokiOnly).toBe('');

    const multi = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <LogSourceSelector
          sources={[
            { kind: 'loki', name: 'Loki', engine: 'loki' },
            { kind: 'elasticsearch', name: 'Elasticsearch', engine: 'elasticsearch', environment: 'prod' },
          ]}
          value="elasticsearch"
          onChange={() => {}}
        />
      </I18nextProvider>,
    );
    expect(multi).toContain('Elasticsearch');
  });

  it('preserves page-1 structured rows under top LogCoverageBanner on HTTP 410 cursor_expired and clears when non-cursor params change', async () => {
    const i18n = await makeI18n('zh-CN');
    const client = new QueryClient();
    const page1Result: LogQueryResult = {
      items: [
        {
          time: 1766659200000,
          timestamp: '2026-12-25T10:00:00.000Z',
          level: 'ERROR',
          service: 'checkout-api',
          environment: 'prod',
          line: 'upstream payment timeout after 3000ms',
          labels: {},
          record_ref: {
            source: 'elasticsearch',
            index: 'logs-prod-2026.12.25',
            doc_id: 'doc-p1-001',
            environment: 'prod',
          },
        },
      ],
      total: 1,
      hits_total: 42,
      limit: 20,
      next_cursor: 'cursor-page-2',
      status: 'complete',
      coverage: {
        status: 'complete',
        complete: true,
        shards_total: 6,
        shards_successful: 6,
        shards_failed: 0,
      },
    };

    // Retention helper keeps page-1 data for the same non-cursor resetKey, and clears when resetKey changes.
    const retained = { key: 'es:checkout-api:1h', data: page1Result };
    expect(resolveRetainedStructuredData(true, 'es:checkout-api:1h', retained)).toBe(page1Result);
    expect(resolveRetainedStructuredData(true, 'es:payment-api:1h', retained)).toBeUndefined();
    expect(resolveRetainedStructuredData(false, 'es:checkout-api:1h', retained)).toBeUndefined();

    // Simulate TanStack Query v5 error state on page 2 (410 cursor_expired -> logs.data becomes undefined).
    const expiredQuery = {
      data: undefined,
      isError: true,
      error: new ApiError(410, 'cursor expired', 'telemetry.cursor_expired'),
      isPlaceholderData: false,
      refetch: vi.fn(),
    } as unknown as UseQueryResult<LogQueryResult>;

    const htmlWithRetained = renderToStaticMarkup(
      <MemoryRouter>
        <QueryClientProvider client={client}>
          <I18nextProvider i18n={i18n}>
            <TooltipProvider>
              <LogTable
                logs={expiredQuery}
                retainedData={page1Result}
                structured
                traceSearch="tab=traces"
                onRestartQuery={() => {}}
              />
            </TooltipProvider>
          </I18nextProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );

    // Top banner with Re-query CTA is visible AND page-1 rows remain inspectable.
    expect(htmlWithRetained).toContain('查询快照已过期，请重新查询');
    expect(htmlWithRetained).toContain('重新查询');
    expect(htmlWithRetained).toContain('upstream payment timeout after 3000ms');
    expect(htmlWithRetained).toContain('checkout-api');
    expect(htmlWithRetained).toContain(telemetryZh.logs.record.inspect);

    // Without retained rows (e.g. non-cursor filter changed), renders empty/error state without stale rows.
    const htmlWithoutRetained = renderToStaticMarkup(
      <MemoryRouter>
        <QueryClientProvider client={client}>
          <I18nextProvider i18n={i18n}>
            <TooltipProvider>
              <LogTable
                logs={expiredQuery}
                retainedData={undefined}
                structured
                traceSearch="tab=traces"
                onRestartQuery={() => {}}
              />
            </TooltipProvider>
          </I18nextProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );
    expect(htmlWithoutRetained).toContain('查询快照已过期，请重新查询');
    expect(htmlWithoutRetained).not.toContain('upstream payment timeout after 3000ms');
  });
});
