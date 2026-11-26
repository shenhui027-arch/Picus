import { describe, expect, it, vi } from 'vitest';
import { buildDeck, DECK_TABLE_ROWS } from './reportDeck';
import { buildReportDoc } from './reportDoc';
import type { PageSnapshot } from './types';

vi.mock('../../i18n', async () => ({
  default: (await import('i18next')).createInstance(),
}));

function makeBaseSnapshot(overrides?: Partial<PageSnapshot>): PageSnapshot {
  const t0 = Date.parse('2026-11-25T13:45:00Z');
  const t1 = Date.parse('2026-11-25T13:55:00Z');
  return {
    timezone: 'Asia/Shanghai',
    header: {
      title: 'haproxy 到 mysql 往返延迟升高拖慢 ruoyi',
      summary: 'ruoyi 在 21:48–21:56 的 P99 延迟升到 7.8 s（阈值 2 s），原因是 haproxy 到 mysql 往返多出约 300 ms。',
      verdict: 'root_cause',
      points: [
        '仅 ruoyi 受影响，P99 峰值 7.8 s [E1]',
        'haproxy 到 mysql:3306 链路 RTT 增加 300 ms [E2]',
      ],
      ...({
        status: 'awaiting_review',
        object: 'ruoyi',
        impact: '1 个服务 · P99 超阈值 3.9 倍 · 8 分钟',
        recommendations: [
          { text: '清理 node-2 netem 规则', kind: 'approval', owner: 'oncall' },
          { text: '核对链路抓包确认恢复', kind: 'read_only' },
        ],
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
          threshold: { ref: 'E1', pick: 'thr', value: 2, unit: 's', state: 'ok' },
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
    ],
    ...overrides,
  };
}

function contentBlockCount(page: ReturnType<typeof buildDeck>['pages'][number]): number {
  if (page.kind === 'figure') {
    return page.figures.length + (page.notes.length > 0 ? 1 : 0);
  }
  if (page.kind === 'table') {
    return 1;
  }
  return 1;
}

describe('reportDeck (buildDeck)', () => {
  it('separates cover (no KPIs or conclusion card) from summary and keeps at most two content blocks per page', () => {
    const snap = makeBaseSnapshot({
      blocks: [
        ...(makeBaseSnapshot().blocks ?? []),
        {
          type: 'chart',
          key: 'error_rate',
          title: '错误率',
          width: 'half',
          state: 'ok',
          refs: ['E1'],
          ...({ takeaway: '发布后错误率保持 0.02%' } as Record<string, unknown>),
          data: {
            kind: 'line',
            unit: '%',
            series: [{ label: 'Error', unit: '%', points: [[Date.parse('2026-11-25T13:45:00Z'), 0.02], [Date.parse('2026-11-25T13:55:00Z'), 0.02]] }],
          },
        },
        {
          type: 'chart',
          key: 'p99',
          title: 'P99 延迟',
          width: 'half',
          state: 'ok',
          refs: ['E1'],
          ...({ takeaway: '发布后 P99 降至 142 ms' } as Record<string, unknown>),
          data: {
            kind: 'line',
            unit: 'ms',
            series: [{ label: 'P99', unit: 'ms', points: [[Date.parse('2026-11-25T13:45:00Z'), 148], [Date.parse('2026-11-25T13:55:00Z'), 142]] }],
          },
        },
      ],
    });

    const doc = buildReportDoc(snap, 'post-release-verify', 'zh-CN', 'Asia/Shanghai');
    const deck = buildDeck(doc, 'zh-CN');

    // Page 1: Cover only (no KPIs, no conclusion, no points)
    expect(deck.pages[0].kind).toBe('cover');
    expect(Object.keys(deck.pages[0])).toEqual(['kind', 'cover']);

    // Page 2: Summary holds conclusion, points, impact, recommendations, and KPIs
    expect(deck.pages[1].kind).toBe('summary');
    if (deck.pages[1].kind === 'summary') {
      expect(deck.pages[1].kpis.length).toBeGreaterThan(0);
      expect(deck.pages[1].conclusion).toContain('7.8 s');
      expect(deck.pages[1].points.length).toBe(2);
      expect(deck.pages[1].recommendations.length).toBe(2);
    }

    // Content block count <= 2 on every page; paired figures have 0 notes
    for (const page of deck.pages) {
      if (page.kind === 'figure' || page.kind === 'table') {
        expect(contentBlockCount(page)).toBeLessThanOrEqual(2);
        if (page.kind === 'figure' && page.figures.length === 2) {
          expect(page.notes).toEqual([]);
        }
        if (page.kind === 'figure') {
          expect(page.notes.length).toBeLessThanOrEqual(3);
        }
        // No joined block-name titles like "A · B"
        expect(page.title).not.toContain(' · ');
      }
    }

    expect(deck.footer.reportNo).toBe('INC-84');
    expect(deck.footer.unconfirmed).toBe(true);
  });

  it('caps table pages at 8 rows without splitting into multiple slides and sends the full list to appendix', () => {
    const rows = Array.from({ length: 12 }, (_, idx) => ({
      service: `svc-${idx + 1}`,
      status: idx < 2 ? 'degraded' : 'healthy',
      p99_seconds: Number((0.1 + idx * 0.05).toFixed(2)),
    }));
    const snap = makeBaseSnapshot({
      blocks: [
        {
          type: 'table',
          key: 'services',
          title: '服务健康明细',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          ...({ takeaway: '共 12 个服务中 2 个出现降级' } as Record<string, unknown>),
          data: {
            columns: [{ key: 'service' }, { key: 'status' }, { key: 'p99_seconds' }],
            rows,
          },
        },
      ],
    });

    const doc = buildReportDoc(snap, 'daily-health-brief', 'zh-CN', 'Asia/Shanghai');
    const deck = buildDeck(doc, 'zh-CN');

    const tablePages = deck.pages.filter(p => p.kind === 'table');
    expect(tablePages).toHaveLength(1);
    if (tablePages[0].kind === 'table') {
      expect(tablePages[0].shownRows).toBe(DECK_TABLE_ROWS);
      expect(tablePages[0].totalRows).toBe(12);
      expect(tablePages[0].appendixRef).toBe('附录 B');
      const slicedRows = (tablePages[0].table.block.data as { rows?: unknown[] }).rows ?? [];
      expect(slicedRows).toHaveLength(8);
    }

    const appBPages = deck.pages.filter(
      (p): p is Extract<typeof p, { kind: 'appendix' }> => p.kind === 'appendix' && p.appendix.letter === 'B',
    );
    expect(appBPages.length).toBe(2);
    const totalAppBItems = appBPages.reduce((acc, p) => acc + p.items.length, 0);
    expect(totalAppBItems).toBe(12);
  });

  it('inserts an agenda page after summary only when deck reaches >= 8 pages', () => {
    // Small snapshot (< 8 pages) -> no agenda
    const smallDoc = buildReportDoc(makeBaseSnapshot(), 'general-analysis', 'zh-CN', 'Asia/Shanghai');
    const smallDeck = buildDeck(smallDoc, 'zh-CN');
    expect(smallDeck.pages.length).toBeLessThan(8);
    expect(smallDeck.pages.some(p => p.kind === 'agenda')).toBe(false);

    // Larger snapshot (>= 8 pages) -> agenda inserted at index 2
    const t0 = Date.parse('2026-11-25T13:45:00Z');
    const t1 = Date.parse('2026-11-25T13:55:00Z');
    const makeChart = (key: string, takeaway: string) => ({
      type: 'chart' as const,
      key,
      title: key,
      width: 'full' as const,
      state: 'ok' as const,
      refs: ['E1'],
      ...({ takeaway } as Record<string, unknown>),
      data: {
        kind: 'line' as const,
        unit: 's',
        series: [{ label: key, unit: 's', points: [[t0, 0.1], [t1, 0.5]] as [number, number][] }],
      },
    });
    const largeSnap = makeBaseSnapshot({
      blocks: [
        makeChart('signals', '错误率保持 0%'),
        makeChart('error_rate', '接口 5xx 集中在支付路径'),
        makeChart('hotspots', '下游 mysql 占总耗时 72%'),
        makeChart('distribution', 'P99 长尾集中在 200–400 ms'),
        {
          type: 'log_excerpt',
          key: 'logs',
          title: '错误日志',
          width: 'full',
          state: 'ok',
          data: { lines: [{ index: 1, level: 'error', service: 'ruoyi', line: 'timeout connecting to mysql' }] },
        },
        {
          type: 'evidence',
          key: 'evidence',
          title: '依据',
          width: 'full',
          state: 'ok',
          data: {
            rows: [
              { ref: 'E1', tool: 'query_promql', finding: 'P99 升高', state: 'abnormal' },
              { ref: 'E2', tool: 'query_logql', finding: '连接超时', state: 'abnormal' },
            ],
          },
        },
      ],
    });

    const largeDoc = buildReportDoc(largeSnap, 'service-health', 'zh-CN', 'Asia/Shanghai');
    const largeDeck = buildDeck(largeDoc, 'zh-CN');

    expect(largeDeck.pages.length).toBeGreaterThanOrEqual(8);
    expect(largeDeck.pages[2].kind).toBe('agenda');
    if (largeDeck.pages[2].kind === 'agenda') {
      expect(largeDeck.pages[2].items.length).toBeGreaterThanOrEqual(5);
      for (const item of largeDeck.pages[2].items) {
        expect(item.page).toBeGreaterThanOrEqual(4);
        expect(item.page).toBeLessThanOrEqual(largeDeck.pages.length);
      }
    }
  });

  it('produces English deck without Chinese characters or raw enums when language is en', () => {
    const enSnap: PageSnapshot = {
      timezone: 'UTC',
      header: {
        title: 'checkout P99 improved to 120 ms with zero errors',
        summary: 'checkout had 0% errors in the last 30 minutes and P99 dropped to 120 ms.',
        tone: 'ok',
        ...({
          status: 'confirmed',
          object: 'checkout',
          impact: '1 service · 0% error rate · 30 min',
          recommendations: [{ text: 'Keep current canary ratio', kind: 'follow_up' }],
          period: { start: '2026-11-25T04:23:00Z', end: '2026-11-25T04:53:00Z' },
          confirmed_by: 'Alice',
          confirmed_at: '2026-11-25T05:00:00Z',
          report_no: 'RPT-12',
        } as Record<string, unknown>),
      },
      sources: [{ ref: 'E1', kind: 'query_promql', min_role: 'viewer' }],
      blocks: [
        {
          type: 'table',
          key: 'services',
          title: 'Service breakdown',
          width: 'full',
          state: 'ok',
          data: {
            columns: [{ key: 'service' }, { key: 'status' }],
            rows: Array.from({ length: 10 }, (_, idx) => ({
              service: `svc-${idx + 1}`,
              status: 'healthy',
            })),
          },
        },
      ],
    };

    const doc = buildReportDoc(enSnap, 'general-analysis', 'en', 'UTC');
    const deck = buildDeck(doc, 'en');
    const serialized = JSON.stringify(deck);

    expect(serialized).not.toMatch(/[\u4e00-\u9fff]/);
    expect(serialized).not.toContain('awaiting_review');
    expect(deck.footer.unconfirmed).toBe(false);
    expect(deck.footer.reportNo).toBe('RPT-12');
  });
  it('sets a short key-value block beside the timeline instead of giving it a page', () => {
    const t0 = Date.parse('2026-11-25T13:48:00Z');
    const snap = makeBaseSnapshot({
      blocks: [
        {
          type: 'timeline', key: 'timeline', title: '时间线', width: 'two-thirds', state: 'ok',
          data: { events: [{ at: t0, kind: 'onset' }, { at: t0 + 60_000, kind: 'first_alert' }] },
        },
        {
          type: 'kv', key: 'impact', title: '属性概览', width: 'one-third', state: 'ok',
          data: { pairs: [{ key: '影响对象', text: 'ruoyi' }, { key: '持续', text: '8 分钟' }] },
        },
      ],
    });
    const deck = buildDeck(buildReportDoc(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const tables = deck.pages.filter(page => page.kind === 'table');
    expect(tables.map(page => page.table.block.key)).toEqual(['timeline']);
    expect(tables[0].aside?.block.key).toBe('impact');
  });

  it('keeps KPIs without a value off the summary page', () => {
    const snap = makeBaseSnapshot();
    const items = (snap.blocks[0].data as { items: { value: number | null; state: string }[] }).items;
    items[0].value = null;
    items[0].state = 'missing';
    const deck = buildDeck(buildReportDoc(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const summary = deck.pages.find(page => page.kind === 'summary');
    expect(summary?.kpis.length).toBeGreaterThan(0);
    expect(summary?.kpis.every(kpi => kpi.value !== '—')).toBe(true);
  });

  it('lets short appendices share a page', () => {
    const snap = makeBaseSnapshot({ sources: [{ ref: 'E1', kind: 'query_promql', min_role: 'viewer' }] });
    const deck = buildDeck(buildReportDoc(snap, 'general-analysis', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const appendixPages = deck.pages.filter(page => page.kind === 'appendix');
    const letters = appendixPages.flatMap(page => [page.appendix.letter, ...(page.more ?? []).map(part => part.appendix.letter)]);
    expect(new Set(letters).size).toBe(letters.length);
    expect(letters.length).toBeGreaterThan(1);
    expect(appendixPages.length).toBeLessThan(letters.length);
  });

  it('carries postmortem draft footer notice and keeps missing timing KPIs with noReliableTime explanation', () => {
    const snap = makeBaseSnapshot({
      header: {
        ...makeBaseSnapshot().header,
        review: 'draft',
        footer_key: 'doc.cover.postmortemDraft',
        ...({ status: 'draft', object: '交易网关' } as Record<string, unknown>),
      },
      blocks: [
        {
          type: 'stats',
          key: 'metrics',
          width: 'one-third',
          state: 'ok',
          data: {
            items: [
              { label_key: 'pages.postmortem.duration', ref: 'postmortem:5', pick: 'duration_seconds', value: 480, unit: 's', state: 'ok' },
              { label_key: 'pages.postmortem.detect', ref: 'postmortem:5', pick: 'detect_seconds', value: null, unit: 's', state: 'missing' },
            ],
          },
        },
        {
          type: 'text',
          key: 'lessons',
          title_key: 'pages.postmortem.lessons',
          width: 'full',
          state: 'ok',
          data: { body: '隔离批处理任务连接池。' },
        },
      ],
    });
    const doc = buildReportDoc(snap, 'incident-postmortem', 'zh-CN', 'Asia/Shanghai');
    const deck = buildDeck(doc, 'zh-CN', 'Asia/Shanghai');

    expect(deck.footer.unconfirmed).toBe(true);
    expect(deck.footer.notice).toBe('复盘草稿，待人工确认');
    const summary = deck.pages.find(p => p.kind === 'summary');
    expect(summary?.kind).toBe('summary');
    if (summary?.kind === 'summary') {
      expect(summary.kpis).toHaveLength(2);
      expect(summary.kpis[1].value).toBe('—');
      expect(summary.kpis[1].compare).toBe('缺少可靠的时间点');
    }
  });
});
