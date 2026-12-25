import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import telemetryZh from '../../locales/zh-CN/telemetry.json';
import telemetryEn from '../../locales/en/telemetry.json';
import { ApiError } from '../../lib/api';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../lib/session', () => ({
  useIsAdmin: () => true,
  useTimezone: () => 'UTC',
}));

const { classifyLogState, LogCoverageBanner, StructuredLogEmptyOrError } = await import('./LogCoverageBanner');
const { RecordUnavailableState } = await import('./LogRecordDrawer');
const { LogSourceSelector } = await import('./StructuredLogBar');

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
});
