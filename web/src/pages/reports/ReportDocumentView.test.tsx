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

it('prints all three summary points and the remaining warning or advice once in the document body', () => {
  const html = renderDocHtml({
    header: { title: 'Review', summary: 'Traffic rose', points: ['First finding', 'Second finding', 'Third finding'] },
    sources: [],
    blocks: [{ type: 'callout', key: 'conclusion', width: 'full', state: 'ok', title: 'Traffic rose',
      data: { tone: 'warn', points: ['First finding', 'Second finding', 'Third finding', 'No baseline', 'Inspect replicas'] } }],
  }, 'general-analysis', 'en', 'UTC');
  for (const text of ['Traffic rose', 'First finding', 'Second finding', 'Third finding', 'No baseline', 'Inspect replicas']) {
    expect(html.split(text).length - 1, text).toBe(1);
  }
});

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
    expect(html).not.toContain('report-doc-query');

    // CSS paged media rules & page numbers (§13.3 80/1240 -> 13.5mm side margin)
    expect(html).toContain('@page');
    expect(html).toContain('@page cover');
    expect(html).toContain('24mm 13.5mm 18mm 13.5mm');
    expect(html).toContain('counter(page)');
    expect(html).toContain('counter(pages)');

    // Content & numbering
    expect(html).toContain('INC-84');
    expect(html).toContain('图 1');
    expect(html).toContain('表 1');
    expect(html).toContain('附录 A');
    expect(html).not.toContain('[REDACTED]');
    expect(html).toContain('AI 生成，待人工确认');

    // No interactive buttons, raw enums, or raw template keys
    expect(html).not.toContain('<button');
    expect(html).not.toContain('awaiting_review');
    expect(html).not.toContain('rca-investigation');
  });

  it('targets grouped evidence and falls back to a visible source without inventing missing targets', () => {
    const snap = sampleSnapshot();
    snap.header.points = ['多项核查 [E1] [m2:E8] [m2:E8] [E99]'];
    snap.blocks.push({
      type: 'evidence', key: 'evidence', width: 'full', state: 'ok',
      data: { rows: [{ ref: 'E7', refs: ['E7', 'm2:E8'], tool: 'query_promql', state: 'normal' }] },
    });
    const html = renderDocHtml(snap, 'rca-investigation', 'zh-CN', 'UTC');
    expect(html).toContain('href="#ref-A-1">E1</a>');
    expect(html).toContain('id="ref-A-1"');
    expect(html.match(/href="#ref-B-1">m2:E8<\/a>/g)).toHaveLength(1);
    expect(html).toContain('id="ref-B-1"');
    expect(html).toContain('>E99</sup>');
    expect(html).not.toContain('>E99</a>');
    snap.header.points = [];
    const fallback = renderDocHtml(snap, 'rca-investigation', 'zh-CN', 'UTC');
    expect(fallback).toContain('href="#fig-1"');
    expect(fallback).toContain('id="fig-1"');
    snap.blocks = [{
      type: 'evidence', key: 'evidence', width: 'full', state: 'ok',
      data: { rows: [{ ref: 'E7', state: 'abnormal', tool: 'query_promql', finding: '请求超时' }] },
    }];
    const evidence = renderDocHtml(snap, 'rca-investigation', 'zh-CN', 'UTC');
    expect(evidence).toContain('href="#ref-B-1">E7</a>');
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

  it('titles the cover with the report name, keeps the inconclusive verdict as the conclusion, and maps follow_up risk tag', () => {
    const snap: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: {
        title: '',
        title_key: 'pages.report.title',
        verdict: 'inconclusive',
        ...({
          status: 'inconclusive',
          object: 'ruoyi',
          recommendations: [{ text: '采集 TCP RTT 基线', kind: 'follow_up' }],
        } as Record<string, unknown>),
      },
      sources: [],
      blocks: [
        {
          type: 'callout',
          key: 'conclusion',
          width: 'two-thirds',
          state: 'ok',
          title_key: 'pages.conclusion.insufficient_evidence',
          data: { tone: 'warn', points: [] },
        },
      ],
    };

    const html = renderDocHtml(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    expect(html).not.toContain('<div class="report-doc-kind">');
    expect(html).toContain('<h1 class="report-doc-title">根因调查报告</h1>');
    expect(html).toContain('未能确定根因：证据不足');
    expect(html).toContain('>后续核查<');
    expect(html).not.toContain('>需工单<');
    expect(html).toContain('@page :first');
  });

  it('renders compact document timeline with same-day HH:mm, merged consecutive repeats, and cross-day MM-DD HH:mm', () => {
    const sameDaySnap: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: { title: 'ruoyi 延迟排查' },
      sources: [],
      blocks: [
        {
          type: 'timeline',
          key: 'timeline',
          title: '时间线',
          width: 'one-third',
          state: 'ok',
          data: {
            events: [
              { at: Date.parse('2026-11-23T11:43:00Z'), kind: 'onset', label: '异常最早变化' },
              { at: Date.parse('2026-11-23T11:54:00Z'), kind: 'window_end', label: '窗口续采' },
              { at: Date.parse('2026-11-23T11:54:20Z'), kind: 'window_end', label: '窗口续采' },
              { at: Date.parse('2026-11-23T11:54:40Z'), kind: 'window_end', label: '窗口续采' },
            ],
          },
        },
      ],
    };
    const sameHtml = renderDocHtml(sameDaySnap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    expect(sameHtml).toContain('report-doc-timeline-date');
    expect(sameHtml).toContain('2026-11-23');
    expect(sameHtml).toContain('>19:43<');
    expect(sameHtml).toContain('>19:54<');
    expect(sameHtml).toContain('report-doc-timeline-count');
    expect(sameHtml).toContain('×3');
    expect(sameHtml).not.toContain('report-doc-timeline-time is-cross-day');

    const crossDaySnap: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: { title: '跨天事件' },
      sources: [],
      blocks: [
        {
          type: 'timeline',
          key: 'timeline',
          title: '时间线',
          width: 'one-third',
          state: 'ok',
          data: {
            events: [
              { at: Date.parse('2026-11-23T15:55:00Z'), kind: 'onset', label: '开始' },
              { at: Date.parse('2026-11-23T16:05:00Z'), kind: 'recovery', label: '恢复' },
            ],
          },
        },
      ],
    };
    const crossHtml = renderDocHtml(crossDaySnap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    expect(crossHtml).toContain('report-doc-timeline-time is-cross-day');
    expect(crossHtml).toContain('>11-23 23:55<');
    expect(crossHtml).toContain('>11-24 00:05<');
  });

  it('renders Appendix A aggregate note once instead of repeating row copy, applies nowrap ID col, and resolves Appendix B states', () => {
    const snapWithAggregate: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: { title: 'ruoyi 排查' },
      sources: [
        { ref: 'E1', kind: 'get_trace', min_role: 'viewer' },
        {
          ref: 'E2',
          kind: 'query_traces',
          min_role: 'viewer',
          meta: { query: '{ resource.service.name = "ruoyi" }' },
        },
      ],
      blocks: [
        {
          type: 'evidence',
          key: 'evidence',
          width: 'full',
          state: 'ok',
          data: {
            rows: [
              { ref: 'E1', tool: 'get_trace', finding: '耗时 3941 ms', state: 'unknown' },
              { ref: 'E2', tool: 'query_traces', finding: '出现报错', state: 'abnormal' },
              { ref: 'E3', tool: 'query_promql', finding: '', state: 'unmapped_state_xyz' },
            ],
          },
        },
      ],
    };

    const zhHtml = renderDocHtml(snapWithAggregate, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    expect(zhHtml).toContain('report-doc-appendix-note');
    expect(zhHtml).toContain(zhReports.export.queryOmitted);
    expect(zhHtml).not.toContain('平台聚合口径（无独立查询语句）');
    expect(zhHtml).toContain('report-doc-id-col');
    expect(zhHtml).toContain('调用链详情 · 未判定');
    expect(zhHtml).toContain('链路检索 · 异常');
    expect(zhHtml).toContain('指标查询 · 未知');

    const enSnapWithAggregate: PageSnapshot = {
      timezone: 'UTC',
      header: { title: 'ruoyi trace check' },
      sources: [
        { ref: 'E1', kind: 'get_trace', min_role: 'viewer' },
        {
          ref: 'E2',
          kind: 'query_traces',
          min_role: 'viewer',
          meta: { query: '{ resource.service.name = "ruoyi" }' },
        },
      ],
      blocks: [
        {
          type: 'evidence',
          key: 'evidence',
          width: 'full',
          state: 'ok',
          data: {
            rows: [
              { ref: 'E1', tool: 'get_trace', finding: 'Duration 3941 ms', state: 'unknown' },
              { ref: 'E2', tool: 'query_traces', finding: 'Error span observed', state: 'abnormal' },
              { ref: 'E3', tool: 'query_promql', finding: '', state: 'unmapped_state_xyz' },
            ],
          },
        },
      ],
    };

    const enHtml = renderDocHtml(enSnapWithAggregate, 'rca-investigation', 'en', 'UTC');
    expect(enHtml).toContain(enReports.export.queryOmitted);
    expect(enHtml).toContain('Trace detail · Unclassified');
    expect(enHtml).toContain('Metric query · Unknown');
    expect(enHtml).not.toMatch(/[\u4e00-\u9fff]/);

    // The export excludes query text even if every source provides it
    const allQueriesSnap: PageSnapshot = {
      timezone: 'UTC',
      header: { title: 'All queries present' },
      sources: [{ ref: 'E1', kind: 'query_promql', min_role: 'viewer', meta: { query: 'up' } }],
      blocks: [],
    };
    const allQueriesHtml = renderDocHtml(allQueriesSnap, 'general-analysis', 'en', 'UTC');
    expect(allQueriesHtml).toContain(enReports.export.queryOmitted);
    expect(allQueriesHtml).not.toContain('>up<');
  });
});
