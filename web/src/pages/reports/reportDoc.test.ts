import { describe, expect, it, vi } from 'vitest';
import { formatExportFileName } from './exportHtml';
import { buildReportDoc, TEMPLATE_SECTIONS } from './reportDoc';
import type { PageSnapshot } from './types';

vi.mock('../../i18n', async () => ({
  default: (await import('i18next')).createInstance(),
}));

function makeRcaSnapshot(): PageSnapshot {
  const start = Date.parse('2026-11-25T13:48:00.000Z'); // 21:48 UTC+8
  const end = Date.parse('2026-11-25T13:56:00.000Z'); // 21:56 UTC+8
  return {
    timezone: 'Asia/Shanghai',
    header: {
      title: 'haproxy 到 mysql 往返固定多出约 300 ms，拖慢 ruoyi',
      summary: 'ruoyi 在 21:48–21:56 的 P99 延迟升到 7.8 s（阈值 2 s），原因是 haproxy 到 mysql 往返多出约 300 ms；根因待人工确认。',
      verdict: 'root_cause',
      tone: 'bad',
      points: [
        '仅 ruoyi 受影响，P99 峰值 7.8 s，无错误 [E1]',
        '到 mysql:3306 的 TCP 往返固定多出约 300 ms [E10]',
        'mysql 实例本身 CPU、磁盘、锁等待均正常 [E12]',
      ],
      gap_count: 2,
      // PR-B extended fields
      ...({
        status: 'awaiting_review',
        object: 'ruoyi',
        impact: '1 个服务 · P99 超阈值 3.9 倍 · 8 分钟',
        recommendations: [
          { text: '清除 node-2 上针对 3306 的 netem 配置', kind: 'approval', owner: 'oncall' },
          { text: '核对链路抓包确认 TCP 重传恢复', kind: 'read_only' },
        ],
        period: { start: '2026-11-25T13:48:00.000Z', end: '2026-11-25T13:56:00.000Z' },
        report_no: 'INC-84',
        generated_by: 'Picus (deepseek-flash)',
        classification: 'internal',
      } as Record<string, unknown>),
    },
    sources: [
      {
        ref: 'E1',
        kind: 'query_promql',
        min_role: 'viewer',
        ...({
          meta: {
            title: 'ruoyi P99 latency',
            datasource: 'prometheus',
            query: 'histogram_quantile(0.99, rate(http_request_duration_seconds_bucket{service="ruoyi",token="[REDACTED]"}[5m]))',
            window_start: '2026-11-25T13:30:00.000Z',
            window_end: '2026-11-25T14:00:00.000Z',
            step_seconds: 30,
            samples: 60,
            fetched_at: '2026-11-25T15:11:00.000Z',
          },
        } as Record<string, unknown>),
      },
      {
        ref: 'E10',
        kind: 'get_topology',
        min_role: 'viewer',
        ...({
          meta: {
            title: 'ruoyi dependency topology',
            datasource: 'tempo',
            query: 'traceql:{resource.service.name="ruoyi"}',
            window_start: '2026-11-25T13:48:00.000Z',
            window_end: '2026-11-25T13:56:00.000Z',
            samples: 18,
            fetched_at: '2026-11-25T15:11:05.000Z',
          },
        } as Record<string, unknown>),
      },
      {
        ref: 'E12',
        kind: 'query_logql',
        min_role: 'viewer',
        ...({
          meta: {
            title: 'mysql slow logs',
            datasource: 'loki',
            query: '{service="mysql"} |= "error"',
            window_start: '2026-11-25T13:45:00.000Z',
            window_end: '2026-11-25T14:00:00.000Z',
            samples: 0,
            fetched_at: '2026-11-25T15:11:10.000Z',
          },
        } as Record<string, unknown>),
      },
    ],
    warnings: [{ at: 'header.summary', code: 'number_unverified' }],
    blocks: [
      {
        type: 'callout',
        key: 'conclusion',
        width: 'two-thirds',
        state: 'ok',
        data: { tone: 'bad', points: ['ruoyi 在 21:48–21:56 的 P99 延迟升到 7.8 s'] },
      },
      {
        type: 'stats',
        key: 'metrics',
        width: 'one-third',
        state: 'ok',
        data: {
          items: [
            { label: '事件时长', ref: 'report:84', pick: 'incident_duration_seconds', value: 480, unit: 's', state: 'ok' },
            { label: 'P99 峰值', ref: 'E1', pick: 'metric_peak', value: 7.8, unit: 's', state: 'ok' },
            { label: '告警阈值', ref: 'E1', pick: 'metric_threshold', value: 2, unit: 's', state: 'ok' },
            { label: '受影响服务', ref: 'report:84', pick: 'affected_service_count', value: 1, unit: 'count', state: 'ok' },
          ],
        },
      },
      {
        type: 'chart',
        key: 'latency_chart',
        title: 'P99 延迟走势',
        width: 'full',
        state: 'ok',
        refs: ['E1'],
        ...({
          takeaway: 'ruoyi 的 P99 延迟在 21:48 跳升至 7.8 s，超出阈值 2 s',
          subject: { object: 'ruoyi', metric: 'P99 延迟', window: '21:30–22:00' },
        } as Record<string, unknown>),
        data: {
          kind: 'line',
          unit: 's',
          threshold: { ref: 'E1', pick: 'thr', value: 2, unit: 's', state: 'ok' },
          series: [
            {
              label: 'ruoyi P99',
              unit: 's',
              points: [
                [start - 300_000, 0.18],
                [start, 7.8],
                [end, 0.2],
              ],
            },
          ],
        },
      },
      {
        type: 'timeline',
        key: 'timeline',
        title: '时间线',
        width: 'one-third',
        state: 'ok',
        data: {
          events: [
            { at: start, kind: 'onset', label: 'P99 延迟异常升高' },
            { at: start + 120_000, kind: 'alert_fired', label: '告警触发' },
            { at: end, kind: 'alert_recovered', label: '延迟恢复正常' },
          ],
        },
      },
      {
        type: 'topology',
        key: 'topology',
        title: '影响拓扑',
        width: 'two-thirds',
        state: 'ok',
        refs: ['E10'],
        ...({ takeaway: 'haproxy 到 mysql:3306 链路出现异常延迟' } as Record<string, unknown>),
        data: {
          center: 'ruoyi',
          nodes: [
            { id: 'haproxy', name: 'haproxy', kind: 'service', hops: 0 },
            { id: 'ruoyi', name: 'ruoyi', kind: 'service', hops: 1, status: 'warn' },
            { id: 'mysql', name: 'mysql@node-2:3306', kind: 'middleware', hops: 2, status: 'bad', highlight: true },
          ],
          edges: [
            { from: 'haproxy', to: 'ruoyi', state: 'ok' },
            { from: 'ruoyi', to: 'mysql', state: 'bad' },
          ],
        },
      },
      {
        type: 'ranking',
        key: 'candidates',
        title: '根因候选',
        width: 'two-thirds',
        state: 'ok',
        refs: ['E10'],
        data: {
          verdict: 'adopted',
          items: [
            { id: 'c1', object: 'mysql@node-2:3306', status: 'adopted', reason: 'TCP RTT 增加 300 ms', bar: 0.9 },
            { id: 'c2', object: 'redis@node-1:6379', status: 'excluded', reason: '往返延迟保持 0.4 ms', bar: 0.1 },
          ],
        },
      },
      {
        type: 'checklist',
        key: 'verification',
        title: '推翻核验',
        width: 'full',
        state: 'ok',
        data: {
          items: [{ text: '排除 MySQL 锁等待与磁盘 I/O', result: 'pass', refs: ['E12'] }],
        },
      },
      {
        type: 'action_list',
        key: 'actions',
        title: '建议操作',
        width: 'full',
        state: 'ok',
        data: {
          items: [{ kind: 'approval', title: '清除 netem 规则', request_id: 91 }],
        },
      },
      {
        type: 'evidence',
        key: 'evidence',
        title: '排查依据',
        width: 'full',
        state: 'ok',
        data: {
          rows: [
            { ref: 'E1', tool: 'query_promql', finding: 'P99 升至 7.8 s', state: 'abnormal' },
            { ref: 'E10', tool: 'get_topology', finding: 'mysql 链路异常', state: 'abnormal' },
            { ref: 'E12', tool: 'query_logql', finding: '无错误日志', state: 'empty' },
          ],
          counts: { abnormal: 2, empty: 1, normal: 0 },
          total: 3,
        },
      },
      {
        type: 'checklist',
        key: 'gaps',
        title: '盲区',
        width: 'one-third',
        state: 'ok',
        data: {
          items: [{ label_key: 'investigate.systemGaps.candidates_unavailable', result: 'unknown' }],
        },
      },
      {
        type: 'stats',
        key: 'process',
        title: '调查过程',
        width: 'full',
        state: 'ok',
        data: {
          items: [
            { label_key: 'pages.stats.evidence', ref: 'report:84', pick: 'evidence_count', value: 19, unit: 'count', state: 'ok' },
            { label_key: 'pages.stats.duration', ref: 'report:84', pick: 'duration_ms', value: 132000, unit: 'ms', state: 'ok' },
          ],
        },
      },
    ],
  };
}

describe('reportDoc', () => {
  it('defines TEMPLATE_SECTIONS for all preset templates with reader-question ordering', () => {
    const expectedKeys = [
      'incident-postmortem',
      'rca-investigation',
      'service-health',
      'service-error-spike',
      'latency-degradation',
      'error-latency-dual-axis',
      'pod-oom-restart',
      'log-surge-analysis',
      'post-release-verify',
      'before-after',
      'daily-health-brief',
      'scheduled-inspection',
      'k8s-cluster-audit',
      'capacity-forecast',
      'capacity-waterline',
      'middleware-health',
      'security-posture',
      'cert-and-dep-expiry',
      'general-analysis',
      'trend-comparison',
      'top-n-ranking',
      'distribution-heatmap',
    ];
    for (const key of expectedKeys) {
      expect(TEMPLATE_SECTIONS[key]).toBeDefined();
      expect(TEMPLATE_SECTIONS[key].length).toBeGreaterThan(0);
    }
  });

  it('numbers sections consecutively, numbers figures and tables continuously across sections, and builds 1:1 Appendix A', () => {
    const snap = makeRcaSnapshot();
    const doc = buildReportDoc(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');

    // Consecutive section numbers without gaps
    expect(doc.sections.map(s => s.number)).toEqual(
      doc.sections.map((_, i) => String(i + 1)),
    );

    // Continuous figure and table numbers across the whole document
    const allFigures = doc.sections.flatMap(s => s.figures);
    const allTables = doc.sections.flatMap(s => s.tables);
    expect(allFigures.length).toBe(2);
    expect(allFigures.map(f => f.number)).toEqual([1, 2]);
    expect(doc.meta.figures.map(f => f.number)).toEqual([1, 2]);
    expect(allTables.map(t => t.number)).toEqual([1]);
    expect(doc.meta.tables.map(t => t.number)).toEqual([1]);

    // Assertive captions & source lines citing Appendix A
    expect(allFigures[0].caption).toContain('mysql:3306');
    expect(allFigures[0].source).toContain('Tempo');
    expect(allFigures[0].source).toContain('附录 A-2');
    expect(allFigures[1].caption).toContain('7.8 s');
    expect(allFigures[1].source).toContain('Prometheus');
    expect(allFigures[1].source).toContain('附录 A-1');
    expect(allFigures[1].source).toContain('Asia/Shanghai');

    // Appendix A has exact 1:1 entries with snapshot.sources and preserves masked query
    const appA = doc.appendices.find(a => a.letter === 'A');
    expect(appA).toBeDefined();
    expect(appA!.items).toHaveLength(snap.sources.length);
    expect(appA!.items.map(i => i.id)).toEqual(['A-1', 'A-2', 'A-3']);
    expect(appA!.items[0].query).toContain('[REDACTED]');
    expect(appA!.items[0].window).toContain('Asia/Shanghai');

    // Appendices B, C, D present
    expect(doc.appendices.map(a => a.letter)).toEqual(['A', 'B', 'C', 'D']);
    const appC = doc.appendices.find(a => a.letter === 'C');
    expect(appC?.items.some(i => i.body.includes('AI 生成'))).toBe(true);
    expect(doc.meta.footer).toContain('AI 生成，待人工确认');

    // Filename follows 报告类型-对象-日期
    expect(formatExportFileName(doc, 'html')).toBe('根因调查报告-ruoyi-20261125-v1.html');
  });

  it('never leaks raw enums, raw template keys, relative times, or Chinese text in English mode', () => {
    const snap: PageSnapshot = {
      timezone: 'UTC',
      header: {
        title: 'checkout error rate stayed 0% and P99 dropped to 120 ms',
        summary: 'checkout had zero errors in the past 30 minutes and P99 improved from 480 ms to 120 ms.',
        tone: 'ok',
        ...({
          status: 'confirmed',
          object: 'checkout',
          period: { start: '2026-11-25T04:23:00Z', end: '2026-11-25T04:53:00Z' },
          confirmed_by: 'Alice',
          confirmed_at: '2026-11-25T05:00:00Z',
        } as Record<string, unknown>),
      },
      sources: [
        {
          ref: 'E1',
          kind: 'query_promql',
          min_role: 'viewer',
          ...({
            meta: {
              title: 'checkout latency',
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
          type: 'stats',
          key: 'metrics',
          width: 'full',
          state: 'ok',
          data: {
            items: [
              { label_key: 'pages.slots.error_rate', ref: 'E1', pick: 'value', value: 0, unit: 'ratio', state: 'ok' },
              { label_key: 'pages.slots.p99', ref: 'E1', pick: 'value', value: 0.12, unit: 's', state: 'ok' },
            ],
          },
        },
        {
          type: 'chart',
          key: 'signals',
          title_key: 'templates.titles.error-latency-dual-axis',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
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
          title_key: 'pages.panels.serviceHealth',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: {
            columns: [{ key: 'name' }, { key: 'status' }, { key: 'p99_seconds' }],
            rows: [{ name: 'checkout', status: 'healthy', p99_seconds: 0.12 }],
          },
        },
      ],
    };

    const doc = buildReportDoc(snap, 'error-latency-dual-axis', 'en', 'UTC');
    const serialized = JSON.stringify(doc);

    expect(serialized).not.toMatch(/[\u4e00-\u9fff]/);
    expect(serialized).not.toContain('awaiting_review');
    expect(serialized).not.toContain('error-latency-dual-axis');
    expect(serialized).not.toContain('rca-investigation');
    expect(serialized).not.toContain('ago');
    expect(doc.cover.timestamp.value).toContain('UTC');
    expect(doc.cover.status).toBe('Confirmed');
    expect(doc.meta.figures[0].number).toBe(1);
    expect(doc.meta.tables[0].number).toBe(1);
    expect(doc.sections[0].figures[0].source).toContain('Appendix A-1');
  });

  it('skips empty sections cleanly and renumbers remaining sections consecutively', () => {
    const snap: PageSnapshot = {
      timezone: 'UTC',
      header: {
        title: 'node-2 disk reached 93%',
        summary: '3 checks failed on node-2 disk.',
        ...({ status: 'ready', generated_at: '2026-11-25T08:00:00Z' } as Record<string, unknown>),
      },
      sources: [],
      blocks: [
        {
          type: 'table',
          key: 'changes',
          title: 'Failed checks',
          width: 'full',
          state: 'ok',
          data: { columns: [{ key: 'device_name' }], rows: [{ device_name: 'node-2' }] },
        },
        {
          type: 'checklist',
          key: 'checks',
          title: 'All checks',
          width: 'full',
          state: 'ok',
          data: { items: [{ text: 'disk check', result: 'fail', refs: [] }] },
        },
      ],
    };

    // Section 2 ('score', 'distribution') is absent; sections 1 and 3 must renumber to '1' and '2'.
    const doc = buildReportDoc(snap, 'scheduled-inspection', 'en', 'UTC');
    expect(doc.sections.map(s => s.number)).toEqual(['1', '2']);
    expect(doc.sections[0].tables).toHaveLength(1);
    expect(doc.sections[0].tables[0].number).toBe(1);
  });
});
