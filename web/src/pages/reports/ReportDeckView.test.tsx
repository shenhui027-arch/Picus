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
import { planPptx } from './pptxPlan';
import { ReportDeckView } from './ReportDeckView';
import { buildReportDoc } from './reportDoc';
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

function renderDeckHtml(snapshot: PageSnapshot, templateKey: string, lng: 'zh-CN' | 'en', tz: string): string {
  const doc = buildReportDoc(snapshot, templateKey, lng, tz);
  const plan = planPptx(doc, lng, tz);
  const inst = makeTestI18n(lng);
  const qc = new QueryClient();
  return renderToStaticMarkup(
    <I18nextProvider i18n={inst}>
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <PageRenderContext.Provider value={{ sources: new Map(), timezone: tz }}>
            <ReportDeckView plan={plan} />
          </PageRenderContext.Provider>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

function sampleSnapshot(): PageSnapshot {
  const t0 = Date.parse('2026-11-25T13:45:00Z');
  const t1 = Date.parse('2026-11-25T13:55:00Z');
  const tableRows = Array.from({ length: 10 }, (_, idx) => ({
    service: `svc-${idx + 1}`,
    status: idx === 0 ? 'degraded' : 'healthy',
    p99_seconds: Number((7.8 - idx * 0.5).toFixed(2)),
  }));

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
            query: 'histogram_quantile(0.99, rate(req_bucket[5m]))',
            window_start: '2026-11-25T13:45:00Z',
            window_end: '2026-11-25T13:55:00Z',
            step_seconds: 30,
            samples: 20,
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
          ],
        },
      },
      {
        type: 'chart',
        key: 'signals',
        title: 'P99 延迟走势',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({
          takeaway: 'ruoyi 的 P99 延迟在 21:48 升至 7.8 s',
          subject: { object: 'ruoyi', metric: 'P99 延迟', window: '2026-11-25T13:45:00Z – 2026-11-25T13:55:00Z' },
        } as Record<string, unknown>),
        data: {
          kind: 'line',
          unit: 's',
          series: [{ label: 'P99', unit: 's', points: [[t0, 0.2], [t0 + 180_000, 7.8], [t1, 0.25]] }],
        },
      },
      {
        type: 'chart',
        key: 'error_rate',
        title: '错误率',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({ takeaway: '接口错误率保持在 0%' } as Record<string, unknown>),
        data: {
          kind: 'line',
          unit: '%',
          series: [{ label: 'Error', unit: '%', points: [[t0, 0], [t1, 0]] }],
        },
      },
      {
        type: 'chart',
        key: 'hotspots',
        title: '下游耗时',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({ takeaway: 'mysql 下游耗时占比 76%' } as Record<string, unknown>),
        data: {
          kind: 'bar',
          unit: 'ms',
          categories: [{ label: 'mysql', value: 300 }, { label: 'redis', value: 12 }],
        },
      },
      {
        type: 'table',
        key: 'error_groups',
        title: '受影响服务',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({ takeaway: '共 10 个服务中仅 svc-1 降级' } as Record<string, unknown>),
        data: {
          columns: [{ key: 'service' }, { key: 'status' }, { key: 'p99_seconds' }],
          rows: tableRows,
        },
      },
      {
        type: 'evidence',
        key: 'evidence',
        title: '排查依据',
        width: 'full',
        state: 'ok',
        data: {
          rows: [{ ref: 'E1', tool: 'query_promql', finding: 'P99 升至 7.8 s', state: 'abnormal' }],
        },
      },
    ],
  };
}

describe('ReportDeckView', () => {
  it('renders 1280x720 @page CSS, cover without KPIs, summary, agenda, figure with source, capped table, and appendix without buttons or raw enums', () => {
    const html = renderDeckHtml(sampleSnapshot(), 'service-health', 'zh-CN', 'Asia/Shanghai');

    // Landscape 1280x720 @page rule
    expect(html).toContain('@page');
    expect(html).toContain('1280px 720px');

    // All core slide layouts + section dividers + closing present
    expect(html).toContain('data-slide-kind="cover"');
    expect(html).toContain('data-slide-kind="summary"');
    expect(html).toContain('data-slide-kind="agenda"');
    expect(html).not.toContain('data-slide-kind="section"');
    expect(html).toContain('data-slide-kind="figure"');
    expect(html).toContain('data-slide-kind="table"');
    expect(html).toContain('data-slide-kind="appendix"');
    expect(html).toContain('data-slide-kind="closing"');
    expect(html).toContain('data-slide-rhythm="anchor"');
    expect(html).toContain('data-slide-rhythm="dense"');

    // Cover has no KPI strip inside cover slide
    const coverSection = html.split('data-slide-kind="summary"')[0];
    expect(coverSection).not.toContain('report-deck-kpi');
    expect(coverSection).not.toContain('report-deck-conclusion');
    expect(coverSection).toContain('AI 生成，待人工确认');

    // Summary has KPIs and conclusion
    const summarySection = html.split('data-slide-kind="summary"')[1].split('data-slide-kind="agenda"')[0];
    expect(summarySection).toContain('report-deck-kpi');
    expect(summarySection).toContain('report-deck-conclusion');
    expect(summarySection).toContain('INC-84');

    // Bottom conclusion strip when figure has <= 2 notes (never empty side column)
    expect(html).toContain('data-figure-layout="bottom-strip"');
    expect(html).toContain('report-deck-bottom-strip');

    // Figure source appears under figure, not in footer
    expect(html).toContain('report-deck-source');
    expect(html).toContain('来源：Prometheus');

    // Table overflow notice (the rows that fit on the table slide; full list in appendix)
    const tableSection = html.split('data-slide-kind="table"')[1].split('data-slide-kind="appendix"')[0];
    expect(tableSection).toMatch(/仅展示前 \d \/ 10 行/);
    expect(tableSection).toContain('完整列表见附录');
    expect(tableSection).not.toContain('svc-9');
    expect(html.split('data-slide-kind="appendix"').slice(1).join('')).toContain('svc-9');

    // Appendix prefix in appendix title
    expect(html).toContain('附录 A');
    expect(html).toContain('附录 B');

    // Static hygiene: no buttons, no raw enums, no raw template keys
    expect(html).not.toContain('<button');
    expect(html).not.toContain('awaiting_review');
    expect(html).not.toContain('service-health');
  });

  it('renders English deck with zero Chinese characters', () => {
    const enSnap: PageSnapshot = {
      timezone: 'UTC',
      header: {
        title: 'checkout P99 dropped to 120 ms',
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
            },
          } as Record<string, unknown>),
        },
      ],
      blocks: [
        {
          type: 'chart',
          key: 'main',
          title: 'Latency trend',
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
      ],
    };

    const html = renderDeckHtml(enSnap, 'general-analysis', 'en', 'UTC');
    expect(html).toContain('Figure 1');
    expect(html).toContain('Source: Prometheus');
    expect(html).toContain('RPT-12');
    expect(html).not.toMatch(/[\u4e00-\u9fff]/);
    expect(html).not.toContain('<button');
  });

  it('uses the selected timeline master and retains the actions and every incident timestamp', () => {
    const t0 = Date.parse('2026-11-25T13:45:00Z');
    const snap = sampleSnapshot();
    snap.header = {
      ...snap.header,
      recommendations: [
        { text: '清理规则', kind: 'approval', owner: 'oncall', due: '2026-12-01' },
        { text: '扩容连接池', kind: 'immediate', owner: 'dba' },
        { text: '补充演练', kind: 'prevent', owner: 'sre' },
      ],
    } as PageSnapshot['header'];
    snap.blocks.push({
      type: 'timeline',
      key: 'timeline',
      title: '关键时间线',
      width: 'full',
      state: 'ok',
      data: {
        events: [
          { at: t0, kind: 'onset', label: '延迟升高' },
          { at: t0 + 120_000, kind: 'alert_fired', label: '告警触发' },
          { at: t0 + 300_000, kind: 'recovery', label: '恢复正常' },
        ],
      },
    });
    const html = renderDeckHtml(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    expect(html).toContain('data-slide-kind="actions"');
    expect(html).toContain('report-deck-actions-table');
    expect(html).toContain('report-deck-timeline-v');
    const doc = buildReportDoc(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    const review = planPptx(doc, 'zh-CN', 'Asia/Shanghai', 'review');
    const timeline = review.pages.find(page => page.layout === 'timeline-h')!;
    const labels = timeline.items.flatMap(item => item.kind === 'text' ? [item.text] : []);
    expect(labels).toEqual(expect.arrayContaining(['延迟升高', '告警触发', '恢复正常']));
    for (const stamp of ['21:45', '21:47', '21:50']) {
      expect(html).toContain(stamp);
      expect(labels.some(label => label.endsWith(stamp))).toBe(true);
    }
    const marks = timeline.items.filter(item => item.kind === 'event').map(item => item.pos.x);
    expect((marks[1] - marks[0]) / (marks[2] - marks[0])).toBeCloseTo(2 / 5, 7);
    const column = planPptx(doc, 'zh-CN', 'Asia/Shanghai', 'signal').pages.find(p => p.layout === 'timeline-v')!;
    expect(column.items.flatMap(it => it.kind === 'text' ? [it.text] : [])).toEqual(
      expect.arrayContaining(['0 s', '2 min', '5 min']));
    expect(html).toContain('data-slide-kind="closing"');
  });
});
