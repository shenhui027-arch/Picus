import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import i18next from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider, initReactI18next } from 'react-i18next';
import { describe, expect, it, vi } from 'vitest';
import enCommon from '../../locales/en/common.json';
import enInvestigate from '../../locales/en/investigate.json';
import enReports from '../../locales/en/reports.json';
import zhCommon from '../../locales/zh-CN/common.json';
import zhInvestigate from '../../locales/zh-CN/investigate.json';
import zhReports from '../../locales/zh-CN/reports.json';
import { TooltipProvider } from '../../ui';
import { PageRenderContext } from './blocks/RichText';
import { buildReportDoc } from './reportDoc';
import { ReportDocumentView } from './ReportDocumentView';
import type { PageSnapshot } from './types';

vi.mock('../../i18n', () => ({
  default: {
    language: 'zh-CN',
    t: (key: string) => key,
  },
}));

function makeTestI18n(lng: 'zh-CN' | 'en') {
  const inst = i18next.createInstance();
  void inst.use(initReactI18next).init({
    lng,
    fallbackLng: lng,
    ns: ['reports', 'investigate', 'common'],
    defaultNS: 'reports',
    resources: {
      'zh-CN': { reports: zhReports, investigate: zhInvestigate, common: zhCommon },
      en: { reports: enReports, investigate: enInvestigate, common: enCommon },
    },
    interpolation: { escapeValue: false },
    initAsync: false,
  });
  return inst;
}

function renderDocHtml(snapshot: PageSnapshot, templateKey: string, lng: 'zh-CN' | 'en', tz: string): string {
  const doc = buildReportDoc(snapshot, templateKey, lng, tz);
  const inst = makeTestI18n(lng);
  const qc = new QueryClient();
  return renderToStaticMarkup(
    <I18nextProvider i18n={inst}>
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <PageRenderContext.Provider value={{ sources: new Map(), timezone: tz }}>
            <ReportDocumentView doc={doc} />
          </PageRenderContext.Provider>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

function sampleSnapshot(): PageSnapshot {
  const t0 = Date.parse('2026-11-25T13:45:00Z');
  const t1 = Date.parse('2026-11-25T13:55:00Z');
  return {
    timezone: 'Asia/Shanghai',
    header: {
      title: 'haproxy 到 mysql 往返延迟升高拖慢 ruoyi',
      summary: 'ruoyi 在 21:48–21:56 的 P99 延迟升到 7.8 s（阈值 2 s），原因为 mysql 链路 RTT 增加 300 ms。',
      verdict: 'root_cause',
      points: ['ruoyi P99 峰值 7.8 s [E1]'],
      ...({
        status: 'awaiting_review',
        object: 'ruoyi',
        impact: '1 个服务 · P99 超阈值 3.9 倍 · 8 分钟',
        recommendations: [{ text: '清理 node-2 netem 规则', kind: 'approval', owner: 'oncall' }],
        period: { start: '2026-11-25T13:48:00Z', end: '2026-11-25T13:56:00Z' },
        report_no: 'INC-84',
        generated_by: 'Picus',
        generated_at: '2026-11-25T15:11:00Z',
      } as Record<string, unknown>),
    },
    sources: [
      {
        ref: 'E1',
        kind: 'query_promql',
        min_role: 'viewer',
        ...({
          meta: {
            title: 'ruoyi P99',
            datasource: 'prometheus',
            query: 'histogram_quantile(0.99, rate(req_bucket{token="[REDACTED]"}[5m]))',
            window_start: '2026-11-25T13:45:00Z',
            window_end: '2026-11-25T13:55:00Z',
            step_seconds: 30,
            samples: 20,
            fetched_at: '2026-11-25T15:11:00Z',
          },
        } as Record<string, unknown>),
      },
    ],
    blocks: [
      {
        type: 'stats',
        key: 'metrics',
        width: 'full',
        state: 'ok',
        data: {
          items: [
            { label: '事件时长', ref: 'report:84', pick: 'incident_duration_seconds', value: 480, unit: 's', state: 'ok' },
            { label: 'P99 峰值', ref: 'E1', pick: 'metric_peak', value: 7.8, unit: 's', state: 'ok' },
            { label: '告警阈值', ref: 'E1', pick: 'metric_threshold', value: 2, unit: 's', state: 'ok' },
          ],
        },
      },
      {
        type: 'chart',
        key: 'main',
        title: 'P99 延迟走势',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({ takeaway: 'ruoyi 的 P99 延迟在 21:48 升至 7.8 s' } as Record<string, unknown>),
        data: {
          kind: 'line',
          unit: 's',
          series: [
            {
              label: 'P99',
              unit: 's',
              points: [
                [t0, 0.2],
                [t0 + 180_000, 7.8],
                [t1, 0.25],
              ],
            },
          ],
        },
      },
      {
        type: 'table',
        key: 'affected',
        title: '受影响服务',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        data: {
          columns: [{ key: 'service' }, { key: 'status' }, { key: 'p99_seconds' }],
          rows: [{ service: 'ruoyi', status: 'degraded', p99_seconds: 7.8 }],
        },
      },
    ],
  };
}

describe('ReportDocumentView', () => {
  it('renders A4 cover, summary, KPIs, running header/footer, @page CSS, numbered figures/tables, and appendices without interactive buttons', () => {
    const html = renderDocHtml(sampleSnapshot(), 'rca-investigation', 'zh-CN', 'Asia/Shanghai');

    // Required A4 structural class names
    expect(html).toContain('report-doc-cover');
    expect(html).toContain('report-doc-summary');
    expect(html).toContain('report-doc-kpis');
    expect(html).toContain('report-doc-running-header');
    expect(html).toContain('report-doc-running-footer');
    expect(html).toContain('report-doc-section');
    expect(html).toContain('report-doc-figure');
    expect(html).toContain('report-doc-source-line');
    expect(html).toContain('report-doc-table-caption');
    expect(html).toContain('report-doc-appendix');
    expect(html).toContain('report-doc-query');

    // CSS paged media rules & page numbers
    expect(html).toContain('@page');
    expect(html).toContain('@page cover');
    expect(html).toContain('counter(page)');
    expect(html).toContain('counter(pages)');

    // Content & numbering
    expect(html).toContain('INC-84');
    expect(html).toContain('图 1');
    expect(html).toContain('表 1');
    expect(html).toContain('附录 A');
    expect(html).toContain('[REDACTED]');
    expect(html).toContain('AI 生成，待人工确认');

    // No interactive buttons, raw enums, or raw template keys
    expect(html).not.toContain('<button');
    expect(html).not.toContain('awaiting_review');
    expect(html).not.toContain('rca-investigation');
  });

  it('renders English A4 document with zero Chinese characters and English page counter', () => {
    const enSnap: PageSnapshot = {
      timezone: 'UTC',
      header: {
        title: 'checkout P99 dropped to 120 ms with zero errors',
        summary: 'checkout had 0% errors and P99 improved from 480 ms to 120 ms.',
        tone: 'ok',
        ...({
          status: 'confirmed',
          object: 'checkout',
          impact: '1 service · 0% errors · 30 min',
          period: { start: '2026-11-25T04:23:00Z', end: '2026-11-25T04:53:00Z' },
          confirmed_by: 'Alice',
          confirmed_at: '2026-11-25T05:00:00Z',
          report_no: 'RPT-12',
        } as Record<string, unknown>),
      },
      sources: [
        {
          ref: 'E1',
          kind: 'query_promql',
          min_role: 'viewer',
          ...({
            meta: {
              title: 'checkout P99',
              datasource: 'prometheus',
              query: 'histogram_quantile(0.99, rate(http_latency_bucket[5m]))',
              window_start: '2026-11-25T04:23:00Z',
              window_end: '2026-11-25T04:53:00Z',
              step_seconds: 30,
              samples: 60,
              fetched_at: '2026-11-25T04:53:10Z',
            },
          } as Record<string, unknown>),
        },
      ],
      blocks: [
        {
          type: 'chart',
          key: 'main',
          title: 'Latency trend',
          title_key: 'templates.titles.error-latency-dual-axis',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          ...({ takeaway: 'P99 stayed below 120 ms after 04:45' } as Record<string, unknown>),
          data: {
            kind: 'line',
            unit: 's',
            series: [
              {
                label: 'P99',
                unit: 's',
                points: [
                  [Date.parse('2026-11-25T04:23:00Z'), 0.48],
                  [Date.parse('2026-11-25T04:53:00Z'), 0.12],
                ],
              },
            ],
          },
        },
        {
          type: 'table',
          key: 'services',
          title: 'Service breakdown',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: {
            columns: [{ key: 'service' }, { key: 'status' }, { key: 'kind' }, { key: 'at' }],
            rows: [
              { service: 'checkout', status: 'healthy', kind: 'investigation', at: '2026-11-25T04:53:00Z' },
              { service: 'search', status: 'unmapped_status', kind: 'unmapped_kind', at: '5 minutes ago' },
            ],
          },
        },
      ],
    };

    const html = renderDocHtml(enSnap, 'general-analysis', 'en', 'UTC');
    expect(html).toContain('Figure 1');
    expect(html).toContain('Table 1');
    expect(html).toContain('Appendix A');
    expect(html).toContain('"Page " counter(page) " / " counter(pages)');
    expect(html).toContain('>Healthy<');
    expect(html).toContain('>Investigation<');
    expect(html).toContain('>2026-11-25 04:53<');
    expect(html).toContain('>Unknown<');
    expect(html).not.toMatch(/>healthy<|>investigation<|unmapped_status|unmapped_kind|5 minutes ago|error-latency-dual-axis/);
    expect(html).not.toMatch(/[\u4e00-\u9fff]/);
    expect(html).not.toContain('<button');
  });
});
