import { describe, expect, it, vi } from 'vitest';
import { formatMetricValue } from './format';
import { buildReportDoc, buildVersionExportDoc, formatExportFileName, prepareDocTimelineEvents, TEMPLATE_SECTIONS } from './reportDoc';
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

it('keeps server info comparisons neutral and lists legacy threshold numbers independently', () => {
  const peak = { label: 'Peak', ref: 'series', pick: 'metric_peak', value: 7.8, unit: 's', state: 'ok' };
  const threshold = { label: 'Threshold', ref: 'alert', pick: 'metric_threshold', value: 2, unit: 's', state: 'ok' };
  const snapshot: PageSnapshot = {
    header: { title: 'Checkout latency' },
    sources: [],
    blocks: [{ key: 'metrics', type: 'stats', width: 'full', state: 'ok', data: { items: [peak, threshold] } }],
  };
  const legacy = buildReportDoc(snapshot, 'rca-investigation', 'en', 'UTC').summary.kpis;
  expect(legacy.map(({ label, value, tone }) => ({ label, value, tone }))).toEqual([
    { label: 'Peak', value: '7.8 s', tone: 'neutral' },
    { label: 'Threshold', value: '2 s', tone: 'neutral' },
  ]);
  expect(legacy[0].compare).not.toContain('2 s');

  const compare = { kind: 'threshold', ref: 'alert', value: 2, unit: 's', delta: 5.8, direction: 'up', tone: 'info' };
  const resolved = buildReportDoc({
    ...snapshot,
    blocks: [{ ...snapshot.blocks[0], data: { items: [{ ...peak, compare }, threshold] } }],
  }, 'rca-investigation', 'en', 'UTC').summary.kpis;
  expect(resolved).toHaveLength(1);
  expect(resolved[0]).toMatchObject({ label: 'Peak', value: '7.8 s', tone: 'neutral' });
  expect(resolved[0].compare).toContain('2 s');
});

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
      'monthly-ops-review',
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

  it.each(['zh-CN', 'zh-TW', 'en'])('keeps uncovered callout details, tones and citations in %s without reviving hidden content', language => {
    const snapshot: PageSnapshot = {
      header: {
        title: 'Checkout', summary: 'Cache pressure', points: ['Heap growth [E1]', 'Retry rate', 'Latency [E1]'],
        recommendations: [{ text: 'Verify the cache' }],
      },
      sources: [{ ref: 'E1', kind: 'query_promql', min_role: 'viewer' }],
      warnings: [{ at: 'header.summary', code: 'number_unverified', hint: 'PRIVATE_HINT' }],
      blocks: [
        { type: 'callout', key: 'PRIVATE_BLOCK', title: 'PRIVATE_TITLE', state: 'hidden', width: 'full', data: { points: ['PRIVATE_BODY'] } },
        { type: 'callout', key: 'denied', refs: ['E89'], title: 'PRIVATE_REF', state: 'ok', width: 'full', data: { points: ['PRIVATE_ROW'] } },
        { type: 'callout', key: 'risk', width: 'full', state: 'ok', title: 'New risk', refs: ['E1'],
          data: { tone: 'bad', debug: 'PRIVATE_METADATA', points: ['Cache pressure', 'Heap growth [E1]', 'Retry rate', 'Latency [E1]', 'No downstream samples PRIVATE_HINT'] } },
        { type: 'callout', key: 'conclusion', width: 'full', state: 'ok', title: 'Cache pressure',
          data: { tone: 'warn', points: ['Verify the cache', 'Check the replicas', 'number_unverified'] } },
        { type: 'callout', key: 'gaps', width: 'full', state: 'ok', title_key: 'pages.conclusion.insufficient_evidence',
          data: { tone: 'warn', points: ['Extend the observation window'] } },
        { type: 'callout', key: 'summary', width: 'full', state: 'ok', title: 'Cache pressure', data: { points: ['Latency [E1]'] } },
      ],
    };
    const before = structuredClone(snapshot);
    const doc = buildVersionExportDoc({ id: 8, status: 'published', version: 3, language, timezone: 'UTC', partial: true,
      exported_at: '2026-11-24T00:00:00Z', snapshot }, language);
    expect(doc.summary.points.map(point => point.text)).toEqual(['Heap growth', 'Retry rate', 'Latency']);
    const blocks = doc.sections.flatMap(s => s.blocks);
    expect(blocks).toHaveLength(3);
    expect(blocks[0]).toMatchObject({ title: 'New risk', refs: ['E1'], data: { tone: 'bad', points: ['No downstream samples'] } });
    expect(blocks[1]).toMatchObject({ data: { tone: 'warn', points: ['Check the replicas'] } });
    expect(blocks[1].title).not.toBe('Cache pressure');
    expect(blocks[2]).toMatchObject({ title: language === 'en' ? 'Insufficient evidence' : language === 'zh-TW' ? '證據不足' : '证据不足',
      data: { points: ['Extend the observation window'] } });
    expect(doc.appendices.find(a => a.letter === 'C')?.items).toHaveLength(2);
    expect(JSON.stringify(doc)).not.toMatch(/PRIVATE_|number_unverified|E89/);
    expect(snapshot).toEqual(before);
  });

  it('uses the first visible point as a fallback and retains the independent title and every remaining point', () => {
    const doc = buildVersionExportDoc({
      id: 8, status: 'published', version: 3, language: 'en', timezone: 'UTC', partial: true,
      object: 'PRIVATE_OBJECT', exported_at: '2026-11-24T00:00:00Z',
      snapshot: {
        header: { title: 'PRIVATE_HEADER', summary: 'PRIVATE_SUMMARY', refs: ['E9'] },
        sources: [],
        blocks: [
          { type: 'callout', key: 'hidden', state: 'hidden', width: 'full', title: 'PRIVATE_TITLE', data: { points: ['PRIVATE_TEXT'] } },
          { type: 'callout', key: 'conclusion', state: 'ok', width: 'full', title: 'Unverified hypothesis',
            data: { tone: 'warn', points: ['Timeouts increased', 'No trace', 'Check capacity', 'Inspect retries'] } },
        ],
      },
    }, 'en', 'general-analysis');
    expect(doc.summary.conclusion).toBe('Timeouts increased');
    expect(doc.sections.flatMap(s => s.blocks)).toMatchObject([{ title: 'Unverified hypothesis',
      data: { tone: 'warn', points: ['No trace', 'Check capacity', 'Inspect retries'] } }]);
    expect(JSON.stringify(doc)).not.toContain('PRIVATE_');
  });

  it.each(['zh-CN', 'zh-TW', 'en'])('formats derived captions in %s and keeps every original chart sample', language => {
    const peak = 31.969938421452067;
    const points = [[1000, 0], [2000, null], [3000, peak]];
    const raw = [
      { kind: 'line', series: [{ label: 'Requests', unit: 'req/s', points }] },
      { kind: 'line', series: [{ label: 'Delay', unit: 'ms', points: [[1000, peak], [2000, peak + 0.001]] }] },
      { kind: 'bar', categories: [{ label: 'checkout', value: peak, unit: 'ms' }] },
      { kind: 'gauge', field: { state: 'ok', value: peak / 100, unit: 'ratio' } },
      { kind: 'line', series: [{ label: 'Duration', unit: 's', points: [[1000, 0], [2000, 120.00000002]] }] },
    ];
    const snapshot: PageSnapshot = { header: { title: 'Latency' }, sources: [],
      blocks: raw.map((data, i) => ({ type: 'chart', state: 'ok', width: 'full', key: 'trend-' + i, data })) };
    const before = structuredClone(snapshot);
    const doc = buildReportDoc(snapshot, 'general-analysis', language, 'UTC');
    const figures = doc.sections.flatMap(section => section.figures);
    expect(figures[0].caption).toContain(formatMetricValue(peak, 'req/s'));
    expect(figures[1].caption).toContain(formatMetricValue(peak, 'ms'));
    expect(figures[1].caption).not.toContain('–');
    expect(figures[2].caption).toContain(formatMetricValue(peak, 'ms'));
    expect(figures[3].caption).toContain('31.97%');
    expect(figures[4].caption).toContain(language === 'en' ? '2 min' : language === 'zh-TW' ? '2 分鐘' : '2 分钟');
    expect(JSON.stringify([doc.summary.points, doc.meta.figures])).not.toContain('31.969938');
    figures.forEach(({ block }, index) => expect(block.data).toMatchObject(before.blocks[index].data as object));
    expect(snapshot).toEqual(before);
  });

  it('uses only the frozen investigation review and keeps rejected or inconclusive findings out of the review queue', () => {
    const version = (status: string, verdict: 'no_fault' | 'inconclusive' = 'no_fault') => buildVersionExportDoc({
      id: 7, version: 2, language: 'zh-TW', timezone: 'UTC', exported_at: '2026-11-24T00:00:00Z', status,
      snapshot: {
        header: { title: 'Checkout', verdict, review: 'confirmed', confirmed_by: 'Reviewer', confirmed_at: '2026-11-24T00:00:00Z',
          footer_key: 'doc.cover.postmortemDraft' },
        blocks: [], sources: [],
      },
    }, 'zh-TW');
    for (const status of ['', 'passed', 'resolved', 'done', 'completed', 'awaiting_review', 'rejected']) {
      const doc = version(status);
      expect(doc.cover.review).toBeUndefined();
      expect(doc.cover.confirmedBy).toBeUndefined();
      expect(doc.cover.confirmedAt).toBeUndefined();
      expect(doc.meta.aiUnconfirmed).toBe(true);
      expect(doc.meta.footer).not.toContain('復盤草稿');
    }
    expect(version('awaiting_review').cover.status).toContain('待人工確認');
    expect(version('rejected').meta.footer).toContain('已否定的無故障判斷');
    expect(version('inconclusive', 'inconclusive').meta.footer).toContain('未能確定根因');
    for (const doc of [version('rejected'), version('inconclusive', 'inconclusive')]) {
      expect(JSON.stringify(doc)).not.toContain('待人工確認');
    }
    const confirmed = version('confirmed');
    expect(confirmed.cover.confirmedBy).toBe('Reviewer');
    expect(confirmed.cover.status).toContain('已人工確認無故障');
    expect(confirmed.meta.footerNotice).toBeUndefined();
  });

  it('keeps an observed zero, missing impact and an unknown chart source distinct in an investigation', () => {
    const snap: PageSnapshot = {
      header: { title: 'Checkout', verdict: 'inconclusive' },
      sources: [{ ref: 'E1', kind: 'query_promql', min_role: 'viewer', meta: { samples: 0 } }],
      blocks: [{
        type: 'chart', key: 'metric-1', width: 'full', state: 'ok', refs: ['prom:E9'],
        subject: { object: 'api-1' },
        data: { kind: 'line', series: [
          { label: 'Unavailable', points: [[1000, null]] },
          { label: 'Errors', points: [[1000, 0], [2000, 0]] },
        ] },
      }],
    };
    const doc = buildReportDoc(snap, 'rca-investigation', 'en', 'UTC');
    expect(doc.summary.impact).toBe('— (no quantified impact data)');
    expect(doc.appendices[0].items[0].body).toContain('0 samples');
    expect(doc.summary.points[0].text).toContain('Errors');
    expect(doc.sections[0].figures[0].source).toContain('Source: Unknown');
    expect(doc.sections[0].figures[0].source).not.toContain('A-1');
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

    // Appendix A has exact 1:1 entries with snapshot.sources and excludes query text
    const appA = doc.appendices.find(a => a.letter === 'A');
    expect(appA).toBeDefined();
    expect(appA!.items).toHaveLength(snap.sources.length);
    expect(appA!.items.map(i => i.id)).toEqual(['A-1', 'A-2', 'A-3']);
    expect(JSON.stringify(appA)).not.toContain('[REDACTED]');
    expect(JSON.stringify(appA)).not.toContain('histogram_quantile');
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

  it('titles the cover with the report name and carries headline/summary/inconclusive text as the conclusion, keeping timestamp colons', () => {
    const baseBlocks: PageSnapshot['blocks'] = [
      {
        type: 'callout',
        key: 'conclusion',
        width: 'two-thirds',
        state: 'ok',
        title_key: 'pages.conclusion.insufficient_evidence',
        data: { tone: 'warn', points: [] },
      },
    ];

    // 1) header.headline wins when header.title is empty + generic title_key
    const withHeadline = buildReportDoc(
      {
        timezone: 'Asia/Shanghai',
        header: {
          title: '',
          title_key: 'pages.report.title',
          ...({ headline: 'ruoyi 在 21:48–21:56 延迟升高，基线不足未能确定根因' } as Record<string, unknown>),
          verdict: 'inconclusive',
        },
        sources: [],
        blocks: baseBlocks,
      },
      'rca-investigation',
      'zh-CN',
      'Asia/Shanghai',
    );
    expect(withHeadline.cover.kind).toBe('根因调查报告');
    expect(withHeadline.cover.title).toBe('根因调查报告');
    expect(withHeadline.summary.conclusion).toContain('ruoyi 在 21:48–21:56 延迟升高');

    // 2) header.summary wins over inconclusive callout when headline is absent
    const withSummary = buildReportDoc(
      {
        timezone: 'Asia/Shanghai',
        header: {
          title: '',
          title_key: 'pages.report.title',
          summary: 'ruoyi 在 19:43–19:56 出现延迟升高，但缺少 node 指标。',
          verdict: 'inconclusive',
        },
        sources: [],
        blocks: baseBlocks,
      },
      'rca-investigation',
      'zh-CN',
      'Asia/Shanghai',
    );
    expect(withSummary.cover.title).toBe('根因调查报告');
    expect(withSummary.summary.conclusion).toContain('ruoyi 在 19:43–19:56 出现延迟升高');

    // 3) inconclusive callout expands to cover conclusion when title/headline/summary are empty
    const inconclusiveOnly = buildReportDoc(
      {
        timezone: 'Asia/Shanghai',
        header: {
          title: '',
          title_key: 'pages.report.title',
          verdict: 'inconclusive',
        },
        sources: [],
        blocks: baseBlocks,
      },
      'rca-investigation',
      'zh-CN',
      'Asia/Shanghai',
    );
    expect(inconclusiveOnly.cover.title).toBe('根因调查报告');
    expect(inconclusiveOnly.summary.conclusion).toBe('未能确定根因：证据不足');

    const inconclusiveEn = buildReportDoc(
      {
        timezone: 'UTC',
        header: {
          title: '',
          title_key: 'pages.report.title',
          verdict: 'inconclusive',
        },
        sources: [],
        blocks: baseBlocks,
      },
      'rca-investigation',
      'en',
      'UTC',
    );
    expect(inconclusiveEn.cover.title).toBe('Root-Cause Investigation Report');
    expect(inconclusiveEn.summary.conclusion).toBe('Inconclusive: insufficient evidence');

    // 4) falls back to report kind when no conclusion exists anywhere
    const noConclusion = buildReportDoc(
      {
        timezone: 'Asia/Shanghai',
        header: { title: '', title_key: 'pages.report.title' },
        sources: [],
        blocks: [],
      },
      'rca-investigation',
      'zh-CN',
      'Asia/Shanghai',
    );
    expect(noConclusion.cover.title).toBe('根因调查报告');
  });

  it('formats same-day vs cross-day timeline timestamps and merges consecutive identical minute+label entries', () => {
    const t1943 = Date.parse('2026-11-23T11:43:10.000Z'); // 19:43 Asia/Shanghai
    const t1954 = Date.parse('2026-11-23T11:54:05.000Z'); // 19:54
    const t1954b = Date.parse('2026-11-23T11:54:40.000Z'); // 19:54 same minute
    const t1955 = Date.parse('2026-11-23T11:55:10.000Z'); // 19:55 different minute

    const sameDayRes = prepareDocTimelineEvents(
      [
        { at: t1943, kind: 'onset', label: '异常最早变化' },
        { at: t1954, kind: 'window_end', label: '窗口续采' },
        { at: t1954b, kind: 'window_end', label: '窗口续采' },
        { at: t1954b, kind: 'window_end', label: '窗口续采' },
        { at: t1955, kind: 'window_end', label: '窗口续采' },
        { at: t1955, kind: 'investigation_finished', label: '结束调查' },
        { at: t1955, kind: 'window_end', label: '窗口续采' },
      ],
      'Asia/Shanghai',
    );

    expect(sameDayRes.sameDay).toBe(true);
    expect(sameDayRes.date).toBe('2026-11-23');
    expect(sameDayRes.rows.map(r => ({ time: r.time, label: r.label, count: r.count }))).toEqual([
      { time: '19:43', label: '异常最早变化', count: 1 },
      { time: '19:54', label: '窗口续采', count: 3 },
      { time: '19:55', label: '窗口续采', count: 1 },
      { time: '19:55', label: '结束调查', count: 1 },
      { time: '19:55', label: '窗口续采', count: 1 },
    ]);

    const crossDayRes = prepareDocTimelineEvents(
      [
        { at: Date.parse('2026-11-23T15:55:00.000Z'), kind: 'onset', label: 'Start' }, // 23:55
        { at: Date.parse('2026-11-23T16:05:00.000Z'), kind: 'recovery', label: 'End' }, // 11-24 00:05
      ],
      'Asia/Shanghai',
    );
    expect(crossDayRes.sameDay).toBe(false);
    expect(crossDayRes.date).toBeUndefined();
    expect(crossDayRes.rows.map(r => r.time)).toEqual(['11-23 23:55', '11-24 00:05']);
  });

  it('resolves Appendix A/B tool names and evidence states and maps recommendation risk kinds accurately', () => {
    const snap: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: {
        title: 'ruoyi 延迟排查未得出结论',
        ...({
          recommendations: [
            { text: '立即检查连接池', kind: 'immediate' },
            { text: '补充 node 监控', kind: 'follow_up' },
            { text: '增加长稳基线', kind: 'prevent' },
          ],
        } as Record<string, unknown>),
      },
      sources: [
        { ref: 'E1', kind: 'get_trace', min_role: 'viewer' },
        { ref: 'E2', kind: 'log_overview', min_role: 'viewer' },
        { ref: 'E3', kind: 'service_anomalies', min_role: 'viewer' },
        { ref: 'E4', kind: 'trace_error_summary', min_role: 'viewer' },
      ],
      blocks: [
        {
          type: 'evidence',
          key: 'evidence',
          width: 'full',
          state: 'ok',
          data: {
            rows: [
              { ref: 'E1', tool: 'get_trace', finding: '慢调用链', state: 'unknown' },
              { ref: 'E2', tool: 'log_overview', finding: '11 个模板有变化', state: 'OK' },
              { ref: 'E3', tool: 'service_anomalies', finding: '已观测起点', state: 'observed' },
              { ref: 'E4', tool: 'trace_error_summary', finding: '调用链报错', state: 'abnormal' },
              { ref: 'E5', tool: 'query_promql', finding: '部分扫描', state: 'partial_scan' },
              { ref: 'E6', tool: 'query_logql', finding: '多作用域', state: 'ambiguous_scope' },
              { ref: 'E7', tool: 'query_devices', finding: '无记录', state: 'not_found' },
              { ref: 'E8', tool: 'get_service_overview', finding: '服务降级', state: 'degraded' },
              { ref: 'E9', tool: 'query_incidents', finding: '告警中', state: 'warn' },
              { ref: 'E10', tool: 'get_rca_candidates', finding: '缺失', state: 'missing' },
              { ref: 'E11', tool: 'query_promql', finding: '执行出错', state: 'error' },
              { ref: 'E12', tool: 'query_promql', finding: '', state: 'unknown' },
              { ref: 'E13', tool: 'query_promql', finding: '正常', state: 'normal' },
              { ref: 'E14', tool: 'query_promql', finding: '空', state: 'empty' },
              { ref: 'E15', tool: 'query_promql', finding: '新状态', state: 'future_unmapped_state' },
            ],
          },
        },
        {
          type: 'action_list',
          key: 'actions',
          width: 'full',
          state: 'ok',
          data: {
            items: [
              { kind: 'readonly', title: '只读核查' },
              { kind: 'approval', title: '审批清理' },
              { kind: 'ticket', title: '提工单' },
            ],
          },
        },
      ],
    };

    const zhDoc = buildReportDoc(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai');
    expect(zhDoc.summary.recommendations.map(r => r.risk)).toEqual(['immediate', 'follow_up', 'prevent']);

    const appA = zhDoc.appendices.find(a => a.letter === 'A')!;
    expect(appA.items.map(i => i.body)).toEqual(['调用链详情', '日志变化概览', '指标异常起点', '调用链错误汇总']);

    const appB = zhDoc.appendices.find(a => a.letter === 'B')!;
    expect(appB.items.map(i => i.title)).toEqual([
      '调用链详情 · 未判定',
      '日志变化概览 · 已观测',
      '指标异常起点 · 已观测',
      '调用链错误汇总 · 异常',
      '指标查询 · 部分覆盖',
      '日志查询 · 作用域待定',
      '设备查询 · 未找到对象',
      '服务健康概览 · 降级',
      '事件查询 · 告警',
      '根因候选 · 缺失',
      '指标查询 · 执行失败',
      '指标查询 · 未知',
      '指标查询 · 未知',
      '正常',
      '无结果',
    ]);

    const enDoc = buildReportDoc(snap, 'rca-investigation', 'en', 'UTC');
    const enAppB = enDoc.appendices.find(a => a.letter === 'B')!;
    expect(enAppB.items[0].title).toBe('Trace detail · Unclassified');
    expect(enAppB.items[4].title).toBe('Metric query · Partial scan');
    expect(enAppB.items[11].title).toBe('Metric query · Unknown');
  });

  it('builds monthly-ops-review sections, report number prefix, and tables without Chinese leaks in English', () => {
    const snap: PageSnapshot = {
      timezone: 'UTC',
      header: {
        title: 'Monthly Operations Review',
        summary: 'Monthly incident trends and follow-up actions.',
        ...({ status: 'published', generated_at: '2026-11-25T08:00:00Z' } as Record<string, unknown>),
      },
      sources: [
        { ref: 'E1', kind: 'brief_month', min_role: 'viewer' },
        { ref: 'E2', kind: 'brief_month_services', min_role: 'viewer' },
        { ref: 'E3', kind: 'brief_month_rules', min_role: 'viewer' },
        { ref: 'E4', kind: 'brief_month_actions', min_role: 'viewer' },
      ],
      blocks: [
        {
          type: 'stats',
          key: 'metrics',
          width: 'full',
          state: 'ok',
          data: {
            items: [
              { label_key: 'pages.briefSlots.monthIncidents', ref: 'E1', pick: 'incidents', value: 42, unit: 'count', state: 'ok' },
              { label_key: 'pages.briefSlots.monthAdoption', ref: 'E1', pick: 'adoption_pct', value: 82, unit: '%', state: 'ok' },
            ],
          },
        },
        {
          type: 'chart',
          key: 'trend',
          title_key: 'pages.panels.monthlyIncidentTrend',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: {
            kind: 'stacked_bar',
            unit: 'count',
            categories: [
              { label: '11-24', series: 'P1', value: 1, unit: 'count' },
              { label: '11-25', series: 'P2', value: 2, unit: 'count' },
            ],
          },
        },
        {
          type: 'chart',
          key: 'services',
          title_key: 'pages.panels.incidentsByService',
          width: 'half',
          state: 'ok',
          refs: ['E2'],
          data: {
            kind: 'bar',
            orientation: 'horizontal',
            unit: 'count',
            categories: [{ label: 'api-gateway', value: 8, unit: 'count' }],
          },
        },
        {
          type: 'chart',
          key: 'rules',
          title_key: 'pages.panels.repeatedAlertRules',
          width: 'half',
          state: 'ok',
          refs: ['E3'],
          data: {
            kind: 'bar',
            orientation: 'horizontal',
            unit: 'count',
            categories: [{ label: 'high-p99', value: 10, unit: 'count' }],
          },
        },
        {
          type: 'table',
          key: 'major',
          title_key: 'pages.panels.majorIncidents',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: {
            columns: [{ key: 'title' }, { key: 'severity' }, { key: 'duration_minutes' }, { key: 'postmortem' }],
            rows: [{ title: 'checkout latency spike', severity: 'P1', duration_minutes: 42, postmortem: 'confirmed' }],
          },
        },
        {
          type: 'table',
          key: 'actions',
          title_key: 'pages.panels.postmortemActions',
          width: 'full',
          state: 'ok',
          refs: ['E4'],
          data: {
            columns: [{ key: 'text' }, { key: 'owner' }, { key: 'status' }, { key: 'incident' }],
            rows: [{ text: 'Add pool exhaustion alert', owner: 'oncall', status: 'open', incident: 'checkout latency spike' }],
          },
        },
      ],
    };

    const enDoc = buildReportDoc(snap, 'monthly-ops-review', 'en', 'UTC');
    expect(enDoc.sections.map(s => s.number)).toEqual(['1', '2', '3', '4']);
    expect(enDoc.sections.map(s => s.title)).toEqual([
      'Incident trend',
      'Where problems concentrate',
      'Major incidents',
      'Follow-up actions',
    ]);
    expect(enDoc.sections[0].figures).toHaveLength(1);
    expect(enDoc.sections[1].figures).toHaveLength(2);
    expect(enDoc.sections[2].tables).toHaveLength(1);
    expect(enDoc.sections[3].tables).toHaveLength(1);
    expect(enDoc.summary.kpis).toHaveLength(2);
    expect(enDoc.cover.kind).toBe('Monthly Operations Report');
    expect(enDoc.cover.reportNo).toMatch(/^MTH-/);
    expect(JSON.stringify(enDoc)).not.toMatch(/[\u4e00-\u9fff]/);

    const zhDoc = buildReportDoc(snap, 'monthly-ops-review', 'zh-CN', 'Asia/Shanghai');
    expect(zhDoc.sections.map(s => s.title)).toEqual([
      '事件趋势',
      '问题集中在哪',
      '重大事件',
      '改进措施跟踪',
    ]);
    expect(zhDoc.cover.kind).toBe('运行月报');
    expect(zhDoc.cover.reportNo).toMatch(/^MTH-/);
  });

  it('projects incident-postmortem into 7 numbered sections + appendices B/C/D, event-scoped KPIs, and draft/confirmed review marks', () => {
    const t0 = Date.parse('2026-11-25T13:45:00Z');
    const draftSnap: PageSnapshot = {
      timezone: 'Asia/Shanghai',
      header: {
        title: '账务主库连接池耗尽导致交易网关延迟升高',
        summary: '连接池耗尽拖慢下游结算。',
        points: ['P99 峰值 3.42 s，阈值 0.5 s', '锁等待队列积压导致请求排队'],
        review: 'draft',
        footer_key: 'doc.cover.postmortemDraft',
        related: [{ kind: 'investigation', page_id: 41 }],
        period: { start: '2026-11-25T13:45:00Z', end: '2026-11-25T13:59:00Z' },
        ...({ status: 'draft', object: '交易网关', version: 2 } as Record<string, unknown>),
      },
      sources: [
        { ref: 'postmortem:9', kind: 'postmortem', min_role: 'viewer', source_id: 9 },
        { ref: 'E1', kind: 'query_promql', min_role: 'viewer' },
      ],
      blocks: [
        { type: 'callout', key: 'summary', width: 'two-thirds', state: 'ok', title: '连接池耗尽拖慢下游结算。', data: { tone: 'info', points: [] } },
        {
          type: 'stats',
          key: 'metrics',
          width: 'one-third',
          state: 'ok',
          data: {
            items: [
              { label_key: 'pages.postmortem.duration', ref: 'postmortem:9', pick: 'duration_seconds', value: 840, unit: 's', state: 'ok' },
              {
                label_key: 'pages.postmortem.peak',
                ref: 'postmortem:9',
                pick: 'metric_peak',
                value: 3.42,
                unit: 's',
                state: 'ok',
                compare: { kind: 'threshold', label_key: 'kpiCompare.threshold', ref: 'postmortem:9', value: 0.5, unit: 's', delta: 2.92, direction: 'up', tone: 'bad' },
              },
              { label_key: 'pages.postmortem.detect', ref: 'postmortem:9', pick: 'detect_seconds', value: null, unit: 's', state: 'missing' },
              { label_key: 'pages.postmortem.recover', ref: 'postmortem:9', pick: 'recover_seconds', value: 600, unit: 's', state: 'ok' },
            ],
          },
        },
        {
          type: 'chart',
          key: 'metric-1',
          title: 'P99 延迟',
          width: 'half',
          state: 'ok',
          refs: ['E1'],
          data: { kind: 'line', unit: 's', series: [{ label: 'P99', unit: 's', points: [[t0, 0.2], [t0 + 180_000, 3.42]] }] },
        },
        {
          type: 'kv',
          key: 'impact',
          width: 'one-third',
          state: 'ok',
          data: { pairs: [{ label_key: 'pages.postmortem.object', text: '交易网关' }] },
        },
        {
          type: 'timeline',
          key: 'timeline',
          width: 'full',
          state: 'ok',
          data: {
            events: [
              { at: t0, kind: 'onset', phase: 'onset', source: 'alert', label: '慢查占比上升' },
              { at: t0 + 840_000, kind: 'recovery', phase: 'recover', source: '', label: '指标恢复' },
            ],
          },
        },
        { type: 'text', key: 'root_cause', title_key: 'pages.postmortem.rootCause', width: 'two-thirds', state: 'ok', data: { body: '批处理占用长连接' } },
        { type: 'topology', key: 'topology', width: 'full', state: 'ok', data: { nodes: [{ id: 'a', name: '交易网关' }], edges: [] } },
        { type: 'evidence', key: 'evidence', width: 'full', state: 'ok', data: { rows: [{ ref: 'E1', tool: 'query_promql', state: 'abnormal', finding: 'P99 = 3.42 s' }] } },
        { type: 'ranking', key: 'candidates', width: 'full', state: 'ok', data: { items: [{ object: '账务主库', status: 'adopted', reason: '锁等待' }] } },
        { type: 'checklist', key: 'verification', width: 'full', state: 'ok', data: { items: [{ text: '缓存命中正常', result: 'pass' }] } },
        {
          type: 'table',
          key: 'disposal',
          title_key: 'pages.postmortem.disposal',
          width: 'full',
          state: 'ok',
          data: {
            columns: [{ key: 'at' }, { key: 'kind' }, { key: 'title' }, { key: 'object' }, { key: 'status' }, { key: 'finished_at' }],
            rows: [{ at: t0 + 240_000, kind: 'approval', title: '限制并发', object: '账务主库', status: 'succeeded', finished_at: t0 + 300_000 }],
          },
        },
        {
          type: 'table',
          key: 'action_items',
          title_key: 'pages.postmortem.actionItems',
          width: 'full',
          state: 'ok',
          data: {
            columns: [{ key: 'text' }, { key: 'type' }, { key: 'owner' }, { key: 'due' }, { key: 'status' }],
            rows: [{ text: '隔离批处理池', type: 'prevent', owner: '值班研发', due: '2026-11-10', status: 'open' }],
          },
        },
        { type: 'text', key: 'lessons', title_key: 'pages.postmortem.lessons', width: 'full', state: 'ok', data: { body: '核心库需独立连接池' } },
        { type: 'checklist', key: 'gaps', width: 'full', state: 'ok', data: { items: [{ text: '缺少下游独立采样', result: 'unknown' }] } },
        { type: 'stats', key: 'process', width: 'full', state: 'ok', data: { items: [{ label: '用时', ref: 'E1', pick: 'duration_ms', value: 1200, unit: 'ms', state: 'ok' }] } },
      ],
    };

    const draftDoc = buildReportDoc(draftSnap, 'incident-postmortem', 'zh-CN', 'Asia/Shanghai');
    expect(draftDoc.cover.reportNo).toBe('PM-9');
    expect(draftDoc.cover.review).toBe('draft');
    expect(draftDoc.cover.status).toBe('草稿');
    expect(draftDoc.meta.aiUnconfirmed).toBe(true);
    expect(draftDoc.meta.footerNotice).toBe('复盘草稿，待人工确认');
    expect(draftDoc.meta.footer).toContain('复盘草稿，待人工确认');

    expect(draftDoc.sections.map(s => s.number)).toEqual(['1', '2', '3', '4', '5', '6', '7']);
    expect(draftDoc.sections[0].title).toBe('影响范围与程度');
    expect(draftDoc.sections[4].title).toBe('处置与恢复');
    expect(draftDoc.sections[5].title).toBe('改进措施');
    expect(draftDoc.sections[6].title).toBe('经验');
    expect(draftDoc.appendices.map(a => a.letter)).toEqual(['A', 'B', 'C', 'D']);

    expect(draftDoc.summary.kpis).toHaveLength(4);
    expect(draftDoc.summary.kpis[1].compare).toContain('阈值');
    expect(draftDoc.summary.kpis[2].value).toBe('—');
    expect(draftDoc.summary.kpis[2].compare).toBe('缺少可靠的时间点');
    expect(draftDoc.summary.kpis[3].compare).toBe('告警 → 恢复');

    const confirmedSnap: PageSnapshot = {
      ...draftSnap,
      header: {
        ...draftSnap.header,
        title: 'Ledger DB pool saturation raised gateway P99',
        summary: 'Pool saturation slowed checkout.',
        review: 'confirmed',
        footer_key: '',
        confirmed_by: 'alice',
        confirmed_at: '2026-11-25T15:00:00Z',
        ...({ status: 'confirmed', object: 'trade-gw', version: 3 } as Record<string, unknown>),
      },
      blocks: draftSnap.blocks.filter(b => b.type === 'stats' || b.type === 'text'),
    };
    const confirmedDoc = buildReportDoc(confirmedSnap, 'incident-postmortem', 'en', 'UTC');
    expect(confirmedDoc.cover.review).toBe('confirmed');
    expect(confirmedDoc.cover.status).toBe('Confirmed');
    expect(confirmedDoc.cover.confirmedBy).toBe('alice');
    expect(confirmedDoc.meta.aiUnconfirmed).toBe(false);
    expect(confirmedDoc.meta.footerNotice).toBeUndefined();
    expect(confirmedDoc.summary.kpis[2].compare).toBe('No reliable time point');
  });
});
