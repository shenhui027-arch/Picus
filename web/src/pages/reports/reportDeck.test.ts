import { describe, expect, it, vi } from 'vitest';
import { A4_LAYOUT, DECK_LAYOUT, REPORT_SPACE } from './layoutTokens';
import { deckStyles, slots } from './deckTemplates';
import { buildDeck, shouldUseSectionDividers } from './reportDeck';
import { DECK_LOG_LINES, DECK_TABLE_ROWS } from './deckRows';
import { packBoards } from './deckBoard';
import { actionsCoveredBySummary } from './deckNotes';
import { layoutDeck } from './pptxPlan';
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
  if (page.kind === 'board') {
    return page.cells.length;
  }
  return 1;
}

function visibleText(pages: ReturnType<typeof layoutDeck>['pages']) {
  return pages.flatMap(page => page.items.flatMap(item => item.kind === 'text' ? [item.text]
    : item.kind === 'table' ? item.rows.flat().map(cell => cell.text) : [])).join('\n');
}

function scenario(blocks: PageSnapshot['blocks'], language = 'en') {
  const snapshot = makeBaseSnapshot({ header: { title: 'Evidence review' }, sources: [], blocks });
  const doc = buildReportDoc(snapshot, 'general-analysis', language, 'America/Chicago');
  return buildDeck(doc, language, 'UTC');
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
    expect(Object.keys(deck.pages[0])).toEqual(['kind', 'rhythm', 'cover']);

    // Page 2: Summary holds conclusion, points, impact, recommendations, KPIs, and leadFigure
    expect(deck.pages[1].kind).toBe('summary');
    if (deck.pages[1].kind === 'summary') {
      expect(deck.pages[1].kpis.length).toBeGreaterThan(0);
      expect(deck.pages[1].conclusion).toContain('7.8 s');
      expect(deck.pages[1].points.length).toBe(2);
      expect(deck.pages[1].recommendations.length).toBe(2);
      expect(deck.pages[1].leadFigure).toBeDefined();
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

  it('caps table pages at the rows that fit one slide and sends the full list to appendix', () => {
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
      // One-line rows of about 50px under the column header and the numbered caption: five fit.
      expect(tablePages[0].shownRows).toBe(5);
      expect(tablePages[0].shownRows).toBeLessThanOrEqual(DECK_TABLE_ROWS);
      expect(tablePages[0].totalRows).toBe(12);
      expect(tablePages[0].appendixRef).toBe('附录 B');
      const slicedRows = (tablePages[0].table.block.data as { rows?: unknown[] }).rows ?? [];
      expect(slicedRows).toHaveLength(5);
    }

    const appBPages = deck.pages.filter(
      (p): p is Extract<typeof p, { kind: 'appendix' }> => p.kind === 'appendix' && p.appendix.letter === 'B',
    );
    expect(appBPages).toHaveLength(1);
    expect(appBPages[0].items).toHaveLength(1);
    expect(deck.details.get(appBPages[0].items[0])).toBe(doc.sections[0].tables[0]);
    const appendix = layoutDeck(deck).pages.filter(page => page.appendices?.includes('B'));
    expect(appendix.length).toBeGreaterThan(1);
    const serviceIds = appendix.flatMap(page => page.items.flatMap(item =>
      item.kind === 'table' ? item.rows.slice(1).map(row => row[0].text) : []));
    expect(serviceIds).toEqual(rows.map(r => r.service));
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
        makeChart('qps', '请求量平稳在 1.2k rps'),
        makeChart('quantiles', 'P99 在 17:27 升到 890 ms'),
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
    // Chapters average under three pages, so the agenda and running header carry navigation: no divider pages.
    expect(largeDeck.pages.some(p => p.kind === 'section')).toBe(false);
    expect(largeDeck.pages[largeDeck.pages.length - 1].kind).toBe('closing');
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
  it('puts a short timeline and key-value block on one board slide instead of a page each', () => {
    const t0 = Date.parse('2026-11-25T13:48:00Z');
    const snap = makeBaseSnapshot({
      blocks: [
        {
          type: 'timeline', key: 'timeline', title: '时间线', width: 'two-thirds', state: 'ok',
          data: { events: [{ at: t0, kind: 'onset' }, { at: t0 + 60_000, kind: 'first_alert' }] },
        },
        {
          type: 'kv', key: 'impact', title: '属性概览', width: 'one-third', state: 'ok', refs: ['E1'],
          data: { pairs: [{ key: '影响对象', text: 'ruoyi' }, { key: '持续', text: '8 分钟' }] },
        },
      ],
    });
    const deck = buildDeck(buildReportDoc(snap, 'rca-investigation', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    expect(deck.pages.filter(page => page.kind === 'table')).toHaveLength(0);
    const boards = deck.pages.filter(page => page.kind === 'board');
    expect(boards).toHaveLength(1);
    if (boards[0].kind === 'board') {
      expect(boards[0].cells.map(cell => cell.block.key)).toEqual(['timeline', 'impact']);
      expect(boards[0].cells.map(cell => cell.source)).toEqual([undefined, expect.stringContaining('A-1')]);
    }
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

  it('enforces layout token arithmetic invariants for 16:9 deck and A4 document', () => {
    expect(Object.values(REPORT_SPACE)).toEqual([8, 12, 16, 20, 24, 32, 48, 64]);
    expect(slots.masthead.title.y).toBeGreaterThan(DECK_LAYOUT.headerHeight);
    expect(slots.masthead.title.y + slots.masthead.title.h).toBeLessThan(slots.body.y);
    expect(slots.body.y + slots.body.h).toBeLessThan(DECK_LAYOUT.footerLineY);
    expect(DECK_LAYOUT.marginX * 2 + DECK_LAYOUT.contentWidth).toBe(DECK_LAYOUT.width);
    expect(slots.table.full).toMatchObject({ x: slots.body.x, y: slots.body.y, w: slots.body.w });
    expect(slots.table.full.y + slots.table.full.h).toBeLessThan(slots.table.source.y);
    expect(slots.table.source.y + slots.table.source.h).toBe(slots.body.y + slots.body.h);
    for (const [a, b] of [slots.chart.pair, slots.chart.split, slots.agenda.columns]) {
      expect(a.x).toBe(slots.body.x);
      expect(a.x + a.w).toBeLessThan(b.x);
      expect(b.x + b.w).toBe(slots.body.x + slots.body.w);
      expect(a.h).toBe(slots.body.h);
      expect(b.h).toBe(slots.body.h);
    }
    for (const region of Object.values(slots.overview).flatMap(layout => Object.values(layout))) {
      expect(region.y + region.h).toBeLessThanOrEqual(slots.body.y + slots.body.h);
      expect(region.x + region.w).toBeLessThanOrEqual(slots.body.x + slots.body.w);
    }
    expect(A4_LAYOUT.marginXMm).toBeCloseTo((A4_LAYOUT.marginPx / A4_LAYOUT.canvasWidthPx) * A4_LAYOUT.pageWidthMm, 0);
  });

  it('uses bottom-strip for figures with <= 2 notes and split for >= 3 notes', () => {
    const t0 = Date.parse('2026-11-25T13:45:00Z');
    const t1 = Date.parse('2026-11-25T13:55:00Z');
    // 1-2 notes (peak+latest only) -> bottom-strip
    const twoNoteSnap = makeBaseSnapshot({
      blocks: [
        {
          type: 'chart',
          key: 'main',
          title: '请求速率',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: {
            kind: 'line',
            unit: 'rps',
            series: [{ label: 'QPS', unit: 'rps', points: [[t0, 100], [t1, 200]] }],
          },
        },
      ],
    });
    const twoNoteDeck = buildDeck(buildReportDoc(twoNoteSnap, 'general-analysis', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const twoNoteFig = twoNoteDeck.pages.find(p => p.kind === 'figure');
    expect(twoNoteFig?.kind).toBe('figure');
    if (twoNoteFig?.kind === 'figure') {
      expect(twoNoteFig.notes.length).toBeLessThanOrEqual(2);
      expect(twoNoteFig.layout).toBe('bottom-strip');
    }

    // >= 3 notes (threshold + 2 series or highlight + threshold + series) -> split (800 + 360)
    const threeNoteSnap = makeBaseSnapshot({
      blocks: [
        {
          type: 'chart',
          key: 'main',
          title: '下单服务延迟与错误率',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: {
            kind: 'line',
            unit: '%',
            threshold: { ref: 'E1', pick: 'thr', value: 2, unit: '%', state: 'ok' },
            series: [
              { label: '错误率', unit: '%', points: [[t0, 0.4], [t1, 5.6]] },
              { label: 'P99 延迟', unit: 'ms', points: [[t0, 120], [t1, 890]] },
            ],
          },
        },
      ],
    });
    const threeNoteDeck = buildDeck(buildReportDoc(threeNoteSnap, 'general-analysis', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const threeNoteFig = threeNoteDeck.pages.find(p => p.kind === 'figure');
    expect(threeNoteFig?.kind).toBe('figure');
    if (threeNoteFig?.kind === 'figure') {
      expect(threeNoteFig.notes.length).toBe(3);
      expect(threeNoteFig.layout).toBe('split');
    }
  });

  it('packs adjacent short ranking and waterfall blocks in the same section onto a board slide and gives standalone short tables a summary panel', () => {
    const snap = makeBaseSnapshot({
      blocks: [
        {
          type: 'ranking',
          key: 'hotspots',
          title: '慢接口排行',
          width: 'full',
          state: 'ok',
          data: {
            items: [
              { label: 'POST /orders/submit', value: 890, unit: 'ms' },
              { label: 'POST /inventory/lock', value: 520, unit: 'ms' },
              { label: 'GET /orders/detail', value: 96, unit: 'ms' },
            ],
          },
        },
        {
          type: 'waterfall',
          key: 'trace',
          title: '慢调用链',
          width: 'full',
          state: 'ok',
          data: {
            duration_ms: 890,
            rows: [
              { id: '1', service: 'gateway', operation: 'POST /orders/submit', offset_ms: 0, duration_ms: 890 },
              { id: '2', service: 'order', operation: 'createOrder', offset_ms: 20, duration_ms: 842, status: 'bad' },
              { id: '3', service: 'stock', operation: 'reserveStock', offset_ms: 40, duration_ms: 785, status: 'bad' },
            ],
          },
        },
      ],
    });
    const pairedDeck = buildDeck(buildReportDoc(snap, 'latency-degradation', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    expect(pairedDeck.pages.filter(p => p.kind === 'table')).toHaveLength(0);
    const boardPages = pairedDeck.pages.filter(p => p.kind === 'board');
    expect(boardPages).toHaveLength(1);
    if (boardPages[0].kind === 'board') {
      expect(boardPages[0].cells.map(cell => cell.block.key)).toEqual(['hotspots', 'trace']);
    }

    // Standalone short table -> layout 'summary' with summaryNotes (856 + 304)
    const singleSnap = makeBaseSnapshot({
      blocks: [
        {
          type: 'table',
          key: 'services',
          title: '受影响服务',
          width: 'full',
          state: 'ok',
          data: {
            columns: [{ key: 'service' }, { key: 'status' }, { key: 'p99_seconds' }],
            rows: [
              { service: 'orders', status: 'degraded', p99_seconds: 0.89 },
              { service: 'stock', status: 'healthy', p99_seconds: 0.12 },
            ],
          },
        },
      ],
    });
    const singleDeck = buildDeck(buildReportDoc(singleSnap, 'daily-health-brief', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const singleTbl = singleDeck.pages.find(p => p.kind === 'table');
    expect(singleTbl?.kind).toBe('table');
    if (singleTbl?.kind === 'table') {
      expect(singleTbl.layout).toBe('summary');
      expect(singleTbl.summaryNotes?.length).toBeGreaterThan(0);
    }
  });

  it('cites the same appendix on scorecards and numbered tables without renumbering embedded plots', () => {
    const snap = makeBaseSnapshot({ header: { title: '周末健康检查' } });
    snap.sources.push({ ref: 'E5', kind: 'health', min_role: 'viewer',
      meta: { datasource: 'platform', title: 'PRIVATE_TITLE', query: 'PRIVATE_QUERY' } });
    snap.blocks.push(
      { type: 'scorecard', key: 'score', title: '服务健康分', width: 'full', state: 'ok', refs: ['E5', 'E5'],
        data: { score: 94, dimensions: [{ key: 'services', score: 88 }, { key: 'hosts', score: 100 }] } },
      { type: 'table', key: 'checks', title: '检查明细', width: 'full', state: 'ok', refs: ['E5'],
        data: { columns: [{ key: 'service' }], rows: [{ service: 'checkout' }] } },
    );
    const doc = buildReportDoc(snap, 'service-health', 'zh-CN', 'Asia/Shanghai');
    expect(doc.meta.figures.map(f => f.number)).toEqual([1]);
    expect(doc.meta.tables.map(t => t.number)).toEqual([1]);
    const source = doc.sections.flatMap(s => s.tables)[0].source;
    expect(source).toMatch(/Picus 平台.*Asia\/Shanghai.*A-2$/);
    const deck = buildDeck(doc, 'zh-CN');
    expect(JSON.stringify(deck)).not.toContain('PRIVATE_');
    for (const style of deckStyles) {
      const { pages } = layoutDeck(deck, style);
      const scores = pages.filter(p => p.layout === 'metrics');
      expect(scores).toHaveLength(1);
      expect(scores[0].items.find(item => item.kind === 'text' && item.role === 'source')).toMatchObject({ text: source });
      const plots = pages.filter(p => p.kind === 'summary' || p.kind === 'figure');
      expect(plots.map(p => visibleText([p]).includes('A-1'))).toEqual([true, true]);
    }
  });

  it('splits log_excerpt blocks into continuation slides of at most 18 lines', () => {
    const lines = Array.from({ length: 25 }, (_, i) => ({
      index: i + 1,
      level: 'error',
      service: 'order',
      line: `timeout waiting for lock #${i + 1}`,
    }));
    const snap = makeBaseSnapshot({
      sources: [{ ref: 'E1', kind: 'query_logql', min_role: 'viewer' }],
      blocks: [
        {
          type: 'log_excerpt',
          key: 'logs',
          title: '错误日志样本',
          width: 'full',
          state: 'ok',
          refs: ['E1'],
          data: { lines },
        },
      ],
    });
    const deck = buildDeck(buildReportDoc(snap, 'service-health', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const logPages = deck.pages.filter((p): p is Extract<typeof p, { kind: 'log' }> => p.kind === 'log');
    expect(logPages).toHaveLength(2);
    expect(logPages[0].part).toEqual({ index: 1, total: 2 });
    expect(logPages[1].part).toEqual({ index: 2, total: 2 });
    expect(logPages[1].title).toContain('（续）');
    for (const lp of logPages) {
      expect(lp.source).toMatch(/Loki.*Asia\/Shanghai.*A-1/);
      const chunkLines = ((lp.block.data as { lines?: unknown[] }).lines ?? []);
      expect(chunkLines.length).toBeLessThanOrEqual(DECK_LOG_LINES);
    }
  });

  it('inserts chapter dividers only for several chapters averaging three pages or more', () => {
    expect(shouldUseSectionDividers([])).toBe(false);
    expect(shouldUseSectionDividers([9])).toBe(false);
    expect(shouldUseSectionDividers([2, 1, 3, 1, 1])).toBe(false);
    expect(shouldUseSectionDividers([3, 3])).toBe(true);
    expect(shouldUseSectionDividers([5, 1, 3])).toBe(true);
  });

  it('drops an action list page only when the summary already states every item', () => {
    const block = (items: { kind: string; title: string; command?: string }[]) => ({
      type: 'action_list' as const,
      key: 'actions',
      title: '建议动作',
      width: 'full' as const,
      state: 'ok' as const,
      data: { items },
    });
    const recs = [{ text: '核查库存服务锁竞争与下游超时配置', risk: 'read_only' as const }];
    expect(actionsCoveredBySummary(block([{ kind: 'read_only', title: '核查库存服务锁竞争与下游超时配置' }]), recs)).toBe(true);
    expect(
      actionsCoveredBySummary(
        block([
          { kind: 'read_only', title: '核查库存服务锁竞争与下游超时配置' },
          { kind: 'manual', title: '扩容库存服务' },
        ]),
        recs,
      ),
    ).toBe(false);
    // A command is detail the summary does not carry.
    expect(
      actionsCoveredBySummary(
        block([{ kind: 'read_only', title: '核查库存服务锁竞争与下游超时配置', command: 'kubectl top pod' }]),
        recs,
      ),
    ).toBe(false);
    expect(actionsCoveredBySummary(block([]), recs)).toBe(false);
    expect(actionsCoveredBySummary(block([{ kind: 'read_only', title: '库存服务' }]), recs)).toBe(false);
    expect(actionsCoveredBySummary(block([{ kind: 'approval', title: recs[0].text }]), recs)).toBe(false);
    expect(actionsCoveredBySummary({ ...block([{ kind: 'read_only', title: recs[0].text }]), truncated: true }, recs)).toBe(false);
  });

  it.each(['en', 'zh-CN', 'zh-TW'])('keeps every interleaved callout, paragraph and figure in source order (%s)', language => {
    const points = Array.from({ length: 13 }, (_, i) => 'observation-' + String(i).padStart(2, '0'));
    const plot = (key: string) => ({
      key, type: 'chart' as const, state: 'ok', width: 'half' as const,
      data: { kind: 'line', unit: 'ms', series: [{ label: key, points: [[1000, 25], [2000, 92]] }] },
    });
    const deck = scenario([
      plot('first-plot'),
      { type: 'callout', key: 'observations', title: 'Observations', state: 'ok', width: 'full', data: { points } },
      { type: 'text', key: 'context', title: 'Context', state: 'ok', width: 'full',
        data: { body: 'First remark\nSecond remark\nThird remark\nFourth remark' } },
      plot('last-plot'),
    ], language);
    const sequence = deck.pages.flatMap(page => page.kind === 'figure' ? page.figures.map(f => f.block.key)
      : page.kind === 'table' ? [page.table.block.key] : []);
    expect(sequence).toEqual(['first-plot', 'observations', 'context', 'last-plot']);
    const text = visibleText(layoutDeck(deck).pages.filter(p => p.kind === 'table'));
    expect(text.match(/observation-\d{2}/g)).toEqual(points);
    expect(text).toContain('Fourth remark');
  });

  it('passes long text to the compositor verbatim and balances the lines of a continuous paragraph', () => {
    const body = '原始标点。连续句子！'.repeat(99) + '正文结束';
    const deck = scenario([{ type: 'text', key: 'discussion', title: 'Discussion', state: 'ok', width: 'full', data: { body } }]);
    const narrative = deck.pages.filter(p => p.kind === 'table');
    expect(narrative).toHaveLength(1);
    expect(narrative[0].table.block.data).toEqual({ body });
    const pages = layoutDeck(deck).pages.filter(p => p.kind === 'table');
    expect(pages.length).toBeGreaterThan(1);
    const chunks = pages.map(page => page.items.flatMap(x => x.kind === 'text' && !x.role ? [x.text] : []).join(''));
    expect(chunks.join('').replaceAll('\n', '')).toBe(body);
    expect(chunks.at(-1)!.split('\n').length).toBeGreaterThan(1);
  });

  it('shows both short actions with their risks and owners, but never repeats a referenced action as a closing note', () => {
    const snap = makeBaseSnapshot({ blocks: [{
      type: 'action_list', key: 'actions', state: 'ok', width: 'full',
      data: { items: [{ kind: 'approval', title: '清理 node-2 netem 规则' }, { kind: 'read_only', title: '核对链路抓包确认恢复' }] },
    }] });
    const deck = buildDeck(buildReportDoc(snap, 'general-analysis', 'zh-CN', 'Asia/Shanghai'), 'zh-CN');
    const closing = visibleText(layoutDeck(deck).pages.filter(p => p.kind === 'closing'));
    expect(closing).toContain('清理 node-2 netem 规则');
    expect(closing).toContain('oncall');
    expect(closing).toContain('需审批');
    expect(closing).toContain('核对链路抓包确认恢复');
    expect(closing).toContain('只读');
    expect(deck.pages.some(p => p.kind === 'table' && p.table.block.type === 'action_list')).toBe(false);

    const detailed = scenario([{ type: 'action_list', key: 'operations', state: 'ok', width: 'full',
      data: { items: [{ title: 'Check the active links', kind: 'read_only', refs: ['E7'] }] } }]);
    const text = visibleText(layoutDeck(detailed).pages);
    expect(text.match(/Check the active links/g)).toHaveLength(1);
    expect(text).toContain('E7');
  });

  it('keeps a partial table bound to the actual rows, local time and precise appendix page without promising a full list', () => {
    const rows = Array.from({ length: 36 }, (_, i) => ({
      service: 'service-' + String(i).padStart(2, '0'), at: Date.parse('2026-11-25T13:45:00.321Z') + i * 1000,
    }));
    const deck = scenario([{ type: 'table', key: 'services', title: 'Services', state: 'ok', width: 'full',
      data: { columns: [{ key: 'service' }, { key: 'at' }], rows, total: 90 } }]);
    expect(deck.timezone).toBe('Asia/Shanghai');
    expect(deck.pages.find(p => p.kind === 'table')).toMatchObject({ shownRows: 5, totalRows: 90, completeDetails: false });
    const pages = layoutDeck(deck).pages;
    const text = visibleText(pages);
    expect(text).not.toMatch(/Full list in|Full Data Tables/);
    expect(text).toContain('21:45:00.321');
    const appendix = pages.filter(page => page.appendices?.includes('B'));
    expect(visibleText(appendix).match(/service-\d\d/g)).toEqual(rows.map(r => r.service));
    const first = pages.indexOf(appendix[0]) + 1;
    const agenda = pages.find(page => page.kind === 'agenda')!;
    const label = agenda.items.find(i => i.kind === 'text' && i.text === 'B')!;
    expect(agenda.items.some(i => i.kind === 'text' && i.pos.y === label.pos.y &&
      i.align === 'right' && Number(i.text) === first)).toBe(true);
  });

  it('derives a ranking finding from the complete input and never reports an earlier value as the latest sample', () => {
    const items = Array.from({ length: 9 }, (_, i) => ({ label: 'target-' + i, value: i + 1, unit: 'ms' }));
    const deck = scenario([
      { type: 'ranking', key: 'targets', title: 'Targets', state: 'ok', width: 'full', data: { items } },
      { type: 'chart', key: 'latencies', title: 'Latency', state: 'ok', width: 'full', data: {
        kind: 'line', unit: 'ms', series: [{ label: 'Latency', points: [[1000, 37], [2000, null]] }],
      } },
    ]);
    expect(deck.pages.find(p => p.kind === 'table')?.summaryNotes?.join(' ')).toContain('target-8');
    expect(deck.pages.find(p => p.kind === 'figure')?.notes).toEqual([]);
    expect(deck.pages.find(p => p.kind === 'summary')?.leadFigure).toBeUndefined();
  });

  it('leaves comparison values, units and deltas to the change layout and never surfaces stale missing values', () => {
    const field = (value: number, state = 'ok') => ({ ref: 'E1', value, state, unit: 'ms', pick: 'metric_peak' });
    const deck = scenario([{ type: 'comparison', key: 'comparison', title: 'Before and after', state: 'ok', width: 'full',
      data: { items: [
        { label: 'Gateway', before: field(152), after: field(156), delta: 4, change: 4 / 152, tone: 'bad', state: 'ok' },
        { label: 'Cache', before: field(76123, 'missing'), after: field(48), state: 'missing' },
      ] },
    }]);
    expect(deck.pages.find(p => p.kind === 'table')?.kpis).toBeUndefined();
    const text = visibleText(layoutDeck(deck).pages.filter(p => p.kind === 'table'));
    expect(text).toContain('152 ms');
    expect(text).toContain('156 ms');
    expect(text).toContain('+4 ms');
    expect(text).toContain('48 ms');
    expect(text).not.toContain('76123');
  });

  it('retains the original bindings when adjacent folded blocks share a source key', () => {
    const entries = ['alpha', 'beta', 'gamma'].map((title, index) => ({
      title, block: {
        key: 'shared-source', type: 'kv' as const, title, width: 'half' as const, fold: index === 0, state: 'ok',
        data: { pairs: [{ key: 'service', text: title }] },
      },
    }));
    const order = packBoards(entries).flatMap(page => Array.isArray(page) ? page.map(cell => cell.block) : [page.block]);
    expect(order).toHaveLength(entries.length);
    order.forEach((block, i) => expect(block).toBe(entries[i].block));
  });

  it('keeps missing content unavailable, without treating an incomplete log excerpt as a complete board', () => {
    const deck = scenario([
      { type: 'log_excerpt', key: 'short-log', title: 'Logs', state: 'ok', width: 'full',
        data: { total: 45, lines: [{ index: 1, line: 'Visible event' }] } },
      { type: 'text', key: 'previous', title: 'Old sample', state: 'missing', width: 'full',
        data: { body: 'STALE_DATA' } },
    ]);
    expect(deck.pages.find(p => p.kind === 'log')?.block.truncated).toBe(true);
    const text = visibleText(layoutDeck(deck).pages);
    expect(text).toContain('Visible event');
    expect(text).not.toContain('STALE_DATA');
  });
});
