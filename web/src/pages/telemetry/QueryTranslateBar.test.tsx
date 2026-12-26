import { isValidElement, type ReactElement, type ReactNode } from 'react';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider, initReactI18next } from 'react-i18next';
import { afterEach, describe, expect, it, vi } from 'vitest';
import telemetryEn from '../../locales/en/telemetry.json';
import telemetryZh from '../../locales/zh-CN/telemetry.json';
import { ApiError } from '../../lib/api';
import { Button, TooltipProvider } from '../../ui';
import {
  normalizeTranslateLanguage,
  resolveTranslateError,
  translateObservabilityQuery,
  type QueryDialect,
  type TranslateQueryResponse,
} from './queryTranslateApi';
import { searchTraces } from './tracesApi';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { initReactI18next: init } = await import('react-i18next');
  await i18n.use(init).init({
    lng: 'zh-CN',
    fallbackLng: false,
    resources: {
      'zh-CN': { telemetry: telemetryZh, ui: { copy: { action: '复制', done: '已复制', failed: '复制失败' } } },
      en: { telemetry: telemetryEn, ui: { copy: { action: 'Copy', done: 'Copied', failed: 'Copy failed' } } },
    },
  });
  return { default: i18n, i18n };
});

const { QueryTranslateBar, QueryTranslateResultPanel } = await import('./QueryTranslateBar');

async function makeI18n(lng: 'zh-CN' | 'en' = 'zh-CN') {
  const instance = createInstance();
  await instance.use(initReactI18next).init({
    lng,
    fallbackLng: false,
    resources: {
      'zh-CN': { telemetry: telemetryZh, ui: { copy: { action: '复制', done: '已复制', failed: '复制失败' } } },
      en: { telemetry: telemetryEn, ui: { copy: { action: 'Copy', done: 'Copied', failed: 'Copy failed' } } },
    },
  });
  return instance;
}

/** Walks a React element tree to collect elements matching a predicate. */
function findElements(node: ReactNode, predicate: (el: ReactElement) => boolean, out: ReactElement[] = []): ReactElement[] {
  if (Array.isArray(node)) {
    for (const child of node) findElements(child, predicate, out);
    return out;
  }
  if (!isValidElement(node)) return out;
  if (predicate(node)) out.push(node);
  const children = (node.props as { children?: ReactNode }).children;
  if (children !== undefined) findElements(children, predicate, out);
  return out;
}

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  vi.restoreAllMocks();
});

describe('queryTranslateApi', () => {
  it('posts exact JSON payload to /api/v1/dsl/query/translate and decodes response', async () => {
    const mockResponse: TranslateQueryResponse = {
      dialect: 'promql',
      direction: 'nl_to_query',
      query: 'sum by (service) (rate(http_requests_total{status=~"5.."}[5m]))',
      explanation: '统计各服务近 5 分钟 5xx 错误请求速率',
      clauses: [{ expr: 'rate(http_requests_total{status=~"5.."}[5m])', meaning: '计算 5 分钟窗口每秒错误速率' }],
      risk_warnings: [],
      optimization_tips: ['建议限定 namespace 或 service 标签'],
      valid: true,
      metrics_used: ['http_requests_total'],
    };

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify(mockResponse), { status: 200, headers: { 'Content-Type': 'application/json' } }),
    );
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const res = await translateObservabilityQuery({
      dialect: 'promql',
      direction: 'nl_to_query',
      input: '最近 5 分钟各服务 5xx 错误速率',
      language: normalizeTranslateLanguage('zh-CN'),
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/dsl/query/translate');
    expect(init.method).toBe('POST');
    expect(JSON.parse(String(init.body))).toEqual({
      dialect: 'promql',
      direction: 'nl_to_query',
      input: '最近 5 分钟各服务 5xx 错误速率',
      language: 'zh-CN',
    });
    expect(res).toEqual(mockResponse);
  });

  it('handles LLM unavailable (503 / dslcopilot.no_model) and generic network errors gracefully', () => {
    const noModel = new ApiError(503, 'no model', 'dslcopilot.no_model');
    expect(resolveTranslateError(noModel, { noModel: 'NO_MODEL_HINT', fallback: 'FALLBACK' })).toBe('NO_MODEL_HINT');

    const badReq = new ApiError(400, 'dialect 必须是 promql、logql 或 traceql', 'dslcopilot.invalid_dialect');
    expect(resolveTranslateError(badReq, { noModel: 'NO_MODEL_HINT', fallback: 'FALLBACK' })).toBe(
      'dialect 必须是 promql、logql 或 traceql',
    );

    expect(resolveTranslateError(new Error('network'), { noModel: 'NO_MODEL_HINT', fallback: 'FALLBACK' })).toBe('FALLBACK');
    expect(normalizeTranslateLanguage('en-US')).toBe('en');
    expect(normalizeTranslateLanguage('zh-TW')).toBe('zh-TW');
    expect(normalizeTranslateLanguage('zh-CN')).toBe('zh-CN');
  });

  it('sends raw TraceQL via q without conflicting extended filters in searchTraces', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ items: [], total: 0, truncated: false, query: '{ status = error }' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    await searchTraces(
      { start: 1700000000, end: 1700003600 },
      { query: '{ resource.service.name = "checkout" && status = error }', endpoint: '/pay', tags: ['span.http.method=POST'] },
    );

    const [url] = fetchMock.mock.calls[0] as [string];
    const parsed = new URL(url, 'http://localhost');
    expect(parsed.pathname).toBe('/api/v1/telemetry/traces/search');
    expect(parsed.searchParams.get('q')).toBe('{ resource.service.name = "checkout" && status = error }');
    expect(parsed.searchParams.has('endpoint')).toBe(false);
    expect(parsed.searchParams.has('tag')).toBe(false);
  });
});

describe('QueryTranslateBar & QueryTranslateResultPanel', () => {
  it('renders nl_to_query preview with metrics_used, valid badge, optimization tips, and fires onApply callback', async () => {
    const i18n = await makeI18n('zh-CN');
    const onApply = vi.fn();
    const generated: TranslateQueryResponse = {
      dialect: 'promql',
      direction: 'nl_to_query',
      query: 'sum by (service) (rate(http_requests_total{service="checkout",status=~"5.."}[5m]))',
      explanation: '统计 checkout 服务最近 5 分钟内 5xx 错误请求每秒速率',
      clauses: [
        { expr: 'http_requests_total{service="checkout",status=~"5.."}[5m]', meaning: '选取 checkout 服务 5xx 请求的 5 分钟区间向量' },
        { expr: 'sum by (service) (...)', meaning: '按服务维度汇总速率' },
      ],
      risk_warnings: [],
      optimization_tips: ['可增加 env 标签避免跨环境汇总'],
      valid: true,
      metrics_used: ['http_requests_total'],
    };

    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <QueryTranslateBar
            dialect="promql"
            currentQuery=""
            onApply={onApply}
            initialOpen
            initialResult={generated}
          />
        </TooltipProvider>
      </I18nextProvider>,
    );

    expect(html).toContain('PromQL');
    expect(html).toContain('http_requests_total');
    expect(html).toContain('语法有效');
    expect(html).toContain('统计 checkout 服务最近 5 分钟内 5xx 错误请求每秒速率');
    expect(html).toContain('可增加 env 标签避免跨环境汇总');
    expect(html).toContain('填入并查询');

    // Verify clicking the "填入并查询" button in QueryTranslateResultPanel invokes onApply with the exact query.
    let capturedApplyClick: (() => void) | undefined;
    function CaptureApply({ valid = true, onInsert }: { valid?: boolean; onInsert?: (query: string) => void }) {
      const tree = QueryTranslateResultPanel({
        result: { ...generated, valid },
        collapsed: false,
        onToggleCollapse: () => {},
        onClose: () => {},
        onApply,
        onInsert,
      });
      const buttons = findElements(tree, el => el.type === Button);
      const applyButton = buttons.find(btn => typeof (btn.props as { onClick?: unknown }).onClick === 'function');
      capturedApplyClick = (applyButton?.props as { onClick?: () => void } | undefined)?.onClick;
      return tree;
    }
    renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <CaptureApply />
        </TooltipProvider>
      </I18nextProvider>,
    );
    expect(capturedApplyClick).toBeDefined();
    capturedApplyClick!();
    expect(onApply).toHaveBeenCalledTimes(1);
    expect(onApply).toHaveBeenCalledWith(generated.query);

    // Invalid syntax may be inserted into an editor, never sent to a live data source.
    const onInsert = vi.fn();
    const renderInvalid = (insert?: (query: string) => void) => renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider><CaptureApply valid={false} onInsert={insert} /></TooltipProvider>
      </I18nextProvider>,
    );
    renderInvalid(onInsert);
    capturedApplyClick!();
    expect(onInsert).toHaveBeenCalledWith(generated.query);
    expect(onApply).toHaveBeenCalledTimes(1);
    renderInvalid();
    expect(capturedApplyClick).toBeUndefined();
  });

  it('renders query_to_nl clause breakdown, cardinality risk warnings, and invalid syntax errors', async () => {
    const i18n = await makeI18n('zh-CN');
    const explained: TranslateQueryResponse = {
      dialect: 'promql',
      direction: 'query_to_nl',
      query: 'sum by (pod, instance, path) (rate(http_requests_total{status=~".*"}[7d]))',
      explanation: '按 pod、instance、path 维度统计近 7 天 HTTP 请求速率',
      clauses: [
        { expr: 'http_requests_total{status=~".*"}[7d]', meaning: '扫描 7 天内所有 status 的计数器样本' },
        { expr: 'rate(...)', meaning: '计算时间窗口内的平均每秒增长率' },
        { expr: 'sum by (pod, instance, path)', meaning: '按高基数标签分组求和' },
      ],
      risk_warnings: [
        '高扫描风险：使用了无界正则 status=~".*"',
        '高基数风险：按 pod, instance, path 分组可能导致时间序列爆炸',
      ],
      optimization_tips: ['将 [7d] 缩短至 [5m] 并移除高基数标签 path'],
      valid: true,
      metrics_used: ['http_requests_total'],
    };

    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <QueryTranslateResultPanel
            result={explained}
            collapsed={false}
            onToggleCollapse={() => {}}
            onClose={() => {}}
          />
        </TooltipProvider>
      </I18nextProvider>,
    );

    expect(html).toContain('查询解释与诊断');
    expect(html).toContain('分步子句拆解');
    expect(html).toContain('01');
    expect(html).toContain('02');
    expect(html).toContain('03');
    expect(html).toContain('基数与性能风险提示');
    expect(html).toContain('2 项风险');
    expect(html).toContain('高扫描风险：使用了无界正则');
    expect(html).toContain('高基数风险：按 pod, instance, path 分组可能导致时间序列爆炸');
    expect(html).toContain('将 [7d] 缩短至 [5m]');
    expect(html).not.toContain('填入并查询');

    const invalidHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <QueryTranslateResultPanel
            result={{
              ...explained,
              dialect: 'logql',
              query: '{} |= "error"',
              valid: false,
              syntax_error: 'LogQL 流选择器不能为空 {}，至少需要一个标签匹配条件',
              clauses: [],
              risk_warnings: [],
            }}
            collapsed={false}
            onToggleCollapse={() => {}}
            onClose={() => {}}
          />
        </TooltipProvider>
      </I18nextProvider>,
    );
    expect(invalidHtml).toContain('语法异常');
    expect(invalidHtml).toContain('LogQL 流选择器不能为空');
  });

  it('renders dialect-specific prompts, labels, and explain availability across PromQL, LogQL, and TraceQL', async () => {
    const i18n = await makeI18n('en');
    const cases: Array<{ dialect: QueryDialect; label: string; exampleSnippet: string; currentQuery: string }> = [
      {
        dialect: 'promql',
        label: 'NL → PromQL',
        exampleSnippet: 'Top 5 hosts by CPU usage',
        currentQuery: 'up{job="prometheus"}',
      },
      {
        dialect: 'logql',
        label: 'NL → LogQL',
        exampleSnippet: 'Error logs containing timeout in checkout service',
        currentQuery: '{service_name="checkout"} |= "timeout"',
      },
      {
        dialect: 'traceql',
        label: 'NL → TraceQL',
        exampleSnippet: 'Failed traces in checkout slower than 500ms',
        currentQuery: '{ resource.service.name = "checkout" && status = error }',
      },
    ];

    for (const tc of cases) {
      const html = renderToStaticMarkup(
        <I18nextProvider i18n={i18n}>
          <TooltipProvider>
            <QueryTranslateBar
              dialect={tc.dialect}
              currentQuery={tc.currentQuery}
              onApply={() => {}}
              initialOpen
            />
          </TooltipProvider>
        </I18nextProvider>,
      );

      expect(html).toContain(tc.label);
      expect(html).toContain(tc.exampleSnippet);
      expect(html).toContain('Explain current query');
      // The explain button itself must be enabled when currentQuery is non-empty (while the empty NL submit button stays disabled).
      const explainButtonHtml = html.match(/<button[^>]*>[\s\S]*?Explain current query<\/span><\/button>/)?.[0] ?? '';
      expect(explainButtonHtml).toContain('Explain current query');
      expect(explainButtonHtml).not.toContain('disabled');
    }

    // When currentQuery is empty, the explain button renders disabled cleanly.
    const emptyQueryHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <QueryTranslateBar dialect="promql" currentQuery="   " onApply={() => {}} />
        </TooltipProvider>
      </I18nextProvider>,
    );
    const disabledExplainHtml = emptyQueryHtml.match(/<button[^>]*>[\s\S]*?Explain current query<\/span><\/button>/)?.[0] ?? '';
    expect(disabledExplainHtml).toContain('Explain current query');
    expect(disabledExplainHtml).toContain('disabled');
  });
});
