import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '../../lib/api';
import enLlm from '../../locales/en/llm.json';
import zhUsage from '../../locales/zh-CN/usage.json';
import { TooltipProvider, type HorizontalBarItem } from '../../ui';
import { UsagePanel } from '../llm/UsagePanel';
import { AiEfficacyTab } from './AiEfficacyTab';
import {
  computeDeltaRatio, formatCurrencyCost, formatCurrencyList, formatSavingsList,
  type InvestigationAnalyticsReport, type UsageDashboardReport, type UsageRunItem,
} from './api';
import { TokenUsageTab } from './TokenUsageTab';

const mockState = vi.hoisted(() => ({
  navigate: vi.fn(),
  scatterClick: undefined as ((key: string) => void) | undefined,
  bars: [] as HorizontalBarItem[],
  items: [] as UsageRunItem[],
  dashboard: null as UsageDashboardReport | null,
  dashboardError: null as Error | null,
  analytics: null as InvestigationAnalyticsReport | null,
  analyticsError: null as Error | null,
}));

vi.mock('react-router', async importOriginal => ({
  ...(await importOriginal<typeof import('react-router')>()),
  useNavigate: () => mockState.navigate,
}));
vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    TrendComboChart: ({ ariaLabel }: { ariaLabel: string }) => <div data-chart="trend">{ariaLabel}</div>,
    HorizontalBarChart: ({ ariaLabel, items }: { ariaLabel: string; items: HorizontalBarItem[] }) => {
      mockState.bars = items;
      return <div data-chart="hbar">{ariaLabel}</div>;
    },
    QuadrantScatterChart: ({ ariaLabel, onPointClick }: { ariaLabel: string; onPointClick: (key: string) => void }) => {
      mockState.scatterClick = onPointClick;
      return <div data-chart="scatter">{ariaLabel}</div>;
    },
    SankeyFlowChart: ({ ariaLabel }: { ariaLabel: string }) => <div data-chart="sankey">{ariaLabel}</div>,
    MatrixHeatmapChart: ({ ariaLabel }: { ariaLabel: string }) => <div data-chart="heatmap">{ariaLabel}</div>,
  };
});
vi.mock('./api', async importOriginal => {
  const actual = await importOriginal<typeof import('./api')>();
  return {
    ...actual,
    useUsageDashboard: () => ({ data: mockState.dashboard, isPending: false, isError: Boolean(mockState.dashboardError), error: mockState.dashboardError, refetch: vi.fn() }),
    useUsageHeatmap: () => ({ data: { days: 14, tz: 'UTC', scope: 'all', cells: [] }, isPending: false, isError: false, error: null }),
    useUsageRuns: () => ({ data: { items: mockState.items, total: mockState.items.length, limit: 20, offset: 0, sort: 'tokens', tz: 'UTC', scope: 'all' }, isPending: false, isError: false, error: null }),
    useInvestigationAnalytics: () => ({ data: mockState.analytics, isPending: false, isError: Boolean(mockState.analyticsError), error: mockState.analyticsError, refetch: vi.fn() }),
  };
});
vi.mock('../llm/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../llm/api')>();
  return {
    ...actual,
    useLlmUsage: () => ({
      isPending: false,
      isError: false,
      error: null,
      data: {
        days: 14,
        totals: {
          runs: 3, calls: 12, errors: 1, retries: 2, limit_hits: 0, compactions: 0,
          input: 1000, cache_read: 500, cache_write: 0, output: 200, thinking: 0,
          total_input: 1500, total_output: 200, cache_hit_ratio: 0.333, p50_ms: 400, p95_ms: 900,
        },
        daily: [], by_kind: [], by_model: [], top_users: [],
      },
    }),
  };
});

async function renderWithI18n(node: React.ReactElement) {
  const i18n = createInstance();
  await i18n.init({ lng: 'zh-CN', interpolation: { escapeValue: false }, resources: { 'zh-CN': { usage: zhUsage, llm: enLlm } } });
  const client = new QueryClient();
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>
          <MemoryRouter>{node}</MemoryRouter>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const baseDashboard: UsageDashboardReport = {
  days: 14,
  tz: 'Asia/Shanghai',
  scope: 'all',
  include_system: true,
  totals: {
    runs: 5, model_runs: 4, calls: 16, errors: 2, retries: 1, limit_hits: 0, compactions: 0,
    rate_limited: 0, error_code_reported: 0,
    input: 20_000, cache_read: 80_000, cache_write: 0, output: 10_000, thinking: 0,
    total_input: 100_000, total_output: 10_000, total_tokens: 110_000,
    cache_hit_ratio: 0.8, cache_reported_ratio: 1, p50_ms: 500, p95_ms: 1500,
    avg_tokens_per_run: 27_500, avg_tokens_per_chat: 25_000, avg_tokens_per_investigation: 30_000,
  },
  prev_totals: {
    runs: 0, calls: 0, errors: 0, retries: 0, limit_hits: 0, compactions: 0,
    rate_limited: 0, error_code_reported: 0,
    input: 0, cache_read: 0, cache_write: 0, output: 0, thinking: 0,
    total_input: 0, total_output: 0, total_tokens: 0,
    cache_hit_ratio: null, cache_reported_ratio: null, p50_ms: null, p95_ms: null,
    avg_tokens_per_run: null, avg_tokens_per_chat: null, avg_tokens_per_investigation: null,
  },
  costs_by_currency: [],
  pricing_coverage: {
    total_tokens: 110_000, priced_tokens: 0, unpriced_tokens: 110_000, unmatched_tokens: 0, ambiguous_tokens: 0,
    priced_ratio: 0, unpriced_models: ['deepseek-chat'], unmatched_models: [], ambiguous_models: [],
  },
  daily: [], by_kind: [], by_model: [], by_user: [], scatter_models: [], scatter_users: [],
  sankey: { nodes: [], links: [] },
};

beforeEach(() => {
  mockState.navigate.mockReset();
  mockState.scatterClick = undefined;
  mockState.bars = [];
  mockState.items = [];
  mockState.dashboard = baseDashboard;
  mockState.dashboardError = null;
  mockState.analyticsError = null;
  mockState.analytics = {
    days: 14,
    tz: 'Asia/Shanghai',
    totals: {
      total_reports: 10, finished_reports: 8, awaiting_review: 2, confirmed: 5, rejected: 1,
      inconclusive: 1, failed: 1, skipped: 0, limit_hits: 0,
      confirm_rate: 5 / 6, limit_or_fail_rate: 0.1,
      rca_compared: 4, rca_top_count: 3, rca_top_rate: 0.75,
      feedback_useful: 3, feedback_not_useful: 1, feedback_useful_rate: 0.75,
      p50_duration_ms: 12_000, p95_duration_ms: 35_000,
      avg_steps: 6.5, avg_tool_calls: 9, total_tokens: 200_000, pending_site_notes: 2,
    },
    by_status: [],
    rca_agreement: [{ agreement: 'top', count: 3 }, { agreement: 'lower', count: 1 }],
    mttr_comparison: {
      with_ai_count: 5, with_ai_p50_ms: 600_000, with_ai_p95_ms: 1_200_000, with_ai_avg_ms: 700_000,
      without_ai_count: 3, without_ai_p50_ms: 1_500_000, without_ai_p95_ms: 2_400_000, without_ai_avg_ms: 1_600_000,
      note: 'observational_correlation',
    },
    scatter_runs: [], context_parts_daily: [], top_tools: [], feedback_daily: [],
  };
});

describe('usage pricing & honest formatting helpers', () => {
  it('never mixes currencies or coerces null to 0', () => {
    expect(formatCurrencyCost(null, 'USD')).toBe('—');
    expect(formatCurrencyCost(undefined, 'CNY')).toBe('—');
    expect(formatCurrencyCost(1.5, null)).toBe('—');
    expect(formatCurrencyList([])).toBeNull();
    expect(formatCurrencyList([
      { currency: 'CNY', total_cost: 2.5, input_cost: 2.5, cache_read_cost: 0, cache_write_cost: 0, output_cost: 0, thinking_cost: 0, cache_savings: 0.4 },
      { currency: 'USD', total_cost: 0.0052, input_cost: 0.0052, cache_read_cost: 0, cache_write_cost: 0, output_cost: 0, thinking_cost: 0, cache_savings: null },
    ])).toBe('¥2.500 + $0.0052');
    expect(formatSavingsList([
      { currency: 'CNY', total_cost: 2.5, input_cost: 2.5, cache_read_cost: 0, cache_write_cost: 0, output_cost: 0, thinking_cost: 0, cache_savings: 0.4 },
      { currency: 'USD', total_cost: 0.0052, input_cost: 0.0052, cache_read_cost: 0, cache_write_cost: 0, output_cost: 0, thinking_cost: 0, cache_savings: null },
    ])).toBe('¥0.400');
    expect(computeDeltaRatio(100, 0)).toBeNull();
    expect(computeDeltaRatio(150, 100)).toBeCloseTo(0.5);
  });
});

describe('TokenUsageTab & AiEfficacyTab rendering', () => {
  it('shows unpriced label + CTA and legacy rate-limit dash when unpriced', async () => {
    const html = await renderWithI18n(
      <TokenUsageTab
        params={{ days: 14, tz: 'Asia/Shanghai', kind: '', model: '', user: '', includeSystem: true }}
        metric="tokens"
        isAdmin
        selectedDate=""
        sort="tokens"
        onSelectDate={() => {}}
        onSelectModel={() => {}}
        onSelectUser={() => {}}
        onSelectKind={() => {}}
        onChangeSort={() => {}}
      />,
    );
    expect(html).toContain(zhUsage.kpi.unpriced);
    expect(html).toContain('/settings/models');
    expect(html).toContain('限流 —');
    expect(html).toContain('含模型调用的运行 4 次');
    expect(html).not.toContain('$0');
  });

  it.each([
    { priced: 110_000, expected: '100%' },
    { priced: 109_999, expected: '&lt;100%' },
    { priced: 1, expected: '&gt;0%' },
  ])('keeps multi-currency costs and coverage accurate for $priced priced tokens', async ({ priced, expected }) => {
    mockState.dashboard = {
      ...baseDashboard,
      costs_by_currency: [
        { currency: 'CNY', total_cost: 12.5, input_cost: 10, cache_read_cost: 1, cache_write_cost: 0, output_cost: 1.5, thinking_cost: 0, cache_savings: 2.5 },
        { currency: 'USD', total_cost: 1.25, input_cost: 1, cache_read_cost: 0.05, cache_write_cost: 0, output_cost: 0.2, thinking_cost: 0, cache_savings: null },
      ],
      pricing_coverage: { ...baseDashboard.pricing_coverage, priced_tokens: priced, unpriced_tokens: 110_000 - priced, priced_ratio: priced / 110_000 },
    };
    const html = await renderWithI18n(
      <TokenUsageTab
        params={{ days: 14, tz: 'Asia/Shanghai', kind: '', model: '', user: '', includeSystem: true }}
        metric="tokens"
        isAdmin
        selectedDate=""
        sort="tokens"
        onSelectDate={() => {}}
        onSelectModel={() => {}}
        onSelectUser={() => {}}
        onSelectKind={() => {}}
        onChangeSort={() => {}}
      />,
    );
    expect(html).toContain('¥12.50 + $1.250');
    expect(html).toContain('缓存节省 ¥2.500');
    expect(html).toContain(`覆盖 ${expected}`);
  });

  it('keeps separate currencies on partially priced models and marks a known zero on the run', async () => {
    const costs = [
      { currency: 'CNY', total_cost: 12.5, input_cost: 12.5, cache_read_cost: 0, cache_write_cost: 0, output_cost: 0, thinking_cost: 0, cache_savings: null },
      { currency: 'USD', total_cost: 0, input_cost: 0, cache_read_cost: 0, cache_write_cost: 0, output_cost: 0, thinking_cost: 0, cache_savings: null },
    ];
    mockState.dashboard = {
      ...baseDashboard, scope: 'self', costs_by_currency: costs,
      by_model: [{
        ...baseDashboard.totals, model: 'demo', model_id: null, pricing_status: 'partial',
        currency: null, input_price_per_m: null, output_price_per_m: null, cost: null, costs_by_currency: costs,
      }],
    };
    mockState.items = [{
      id: 2, kind: 'chat', actor_type: 'human', username: 'demo', status: '', stop_reason: '',
      title: 'Chat', model_name: 'demo', model_id: 2, started_at: '2026-12-01T00:00:00Z',
      duration_ms: 500, steps: 1, tool_calls: 0, input_tokens: 20, output_tokens: 10,
      cache_read_tokens: 0, cache_write_tokens: 0, thinking_tokens: 0, total_tokens: 30, cache_hit_ratio: null,
      errors: 0, retries: 0, rate_limited: 0, cost: 0, currency: 'USD', pricing_status: 'partial', drill_url: null,
    }];
    const html = await renderWithI18n(
      <TokenUsageTab
        params={{ days: 14, tz: 'Asia/Shanghai', kind: '', model: '', user: '', includeSystem: false }}
        metric="tokens" isAdmin={false} selectedDate="" sort="cost"
        onSelectDate={vi.fn()} onSelectModel={vi.fn()} onSelectUser={vi.fn()} onSelectKind={vi.fn()} onChangeSort={vi.fn()}
      />,
    );
    expect(mockState.bars[0].detail).toContain(`¥12.50 + $0.00 (${zhUsage.pricingStatus.partial})`);
    const cells = [...html.matchAll(/<td\b[^>]*>(.*?)<\/td>/g)].map(m => m[1].replace(/<[^>]*>/g, ''));
    expect(cells.at(-3)).toBe(`$0.00${zhUsage.pricingStatus.partial}`);
  });

  it('renders AI efficacy tab with observational MTTR note and RCA donut', async () => {
    const html = await renderWithI18n(<AiEfficacyTab days={14} tz="Asia/Shanghai" clampedFrom90={false} />);
    expect(html).toContain('观测相关性非因果');
    expect(html).toContain('11.7m / 26.7m'); // means, not P50 (10m / 25m)
    expect(html).toContain('待审站点笔记 2');
    expect(html).toContain('75%');
  });

  it('keeps the selected historical report when two points share a legacy incident link', async () => {
    mockState.analytics!.scatter_runs = [15, 17].map(id => ({
      report_id: id, incident_id: 13, run_id: id, status: 'confirmed', steps: 9, duration_ms: id * 1000,
      total_tokens: 25, tool_calls: 3, rca_agreement: 'top', model_name: 'demo',
      started_at: '2026-12-01T00:00:00Z', drill_url: '/incidents/13',
    }));
    await renderWithI18n(<AiEfficacyTab days={14} tz="Asia/Shanghai" clampedFrom90={false} />);
    mockState.scatterClick?.('15');
    expect(mockState.navigate).toHaveBeenCalledWith('/incidents/13?report=15#investigation');
  });

  it('flags denied tool requests independently of errors and truncation', async () => {
    mockState.analytics!.top_tools = [{
      tool: 'query', calls: 10, ok: 1, errors: 0, denied: 9, truncated: 0,
      error_rate: 0, denied_rate: 0.9, truncated_rate: 0, p50_ms: 10, p95_ms: 12,
    }];
    await renderWithI18n(<AiEfficacyTab days={14} tz="Asia/Shanghai" clampedFrom90={false} />);
    expect(mockState.bars[0]).toMatchObject({ value: 10, tone: 'warn', detail: expect.stringContaining('拒绝率 90%') });
  });

  it('keeps daily compaction usage without fabricating run duration or step counts', async () => {
    mockState.items = [{
      id: 1, kind: 'compaction', actor_type: 'human', username: 'demo', status: '', stop_reason: '',
      title: 'Summary', model_name: 'test-model', model_id: null, started_at: '2026-12-01T00:00:00Z',
      duration_ms: 0, steps: 0, tool_calls: 0, input_tokens: 120, output_tokens: 30,
      cache_read_tokens: 0, cache_write_tokens: 0, thinking_tokens: 0, total_tokens: 150, cache_hit_ratio: null,
      errors: 0, retries: 0, rate_limited: 0, cost: null, currency: null, pricing_status: 'unpriced', drill_url: null,
    }];
    const html = await renderWithI18n(
      <TokenUsageTab
        params={{ days: 14, tz: 'Asia/Shanghai', kind: 'compaction', model: '', user: '', includeSystem: true }}
        metric="tokens" isAdmin selectedDate="2026-12-01" sort="tokens"
        onSelectDate={vi.fn()} onSelectModel={vi.fn()} onSelectUser={vi.fn()} onSelectKind={vi.fn()} onChangeSort={vi.fn()}
      />,
    );
    const cells = [...html.matchAll(/<td\b[^>]*>([^<]*)<\/td>/g)].map(m => m[1]);
    expect(cells.slice(-5)).toEqual(['150', '—', '—', '—', '—']);
  });

  it('renders slim UsagePanel linking to /usage', async () => {
    const html = await renderWithI18n(<UsagePanel isAdmin />);
    expect(html).toContain('href="/usage"');
    expect(html).toContain(enLlm.usage.openDashboard);
  });

  it('shows neutral unavailable state on 404 instead of misleading report-not-found error', async () => {
    mockState.dashboard = null;
    mockState.dashboardError = new ApiError(404, '接口不存在');
    mockState.analytics = null;
    mockState.analyticsError = new ApiError(404, '报告不存在');
    const tokenHtml = await renderWithI18n(
      <TokenUsageTab
        params={{ days: 14, tz: 'Asia/Shanghai', kind: '', model: '', user: '', includeSystem: true }}
        metric="tokens"
        isAdmin
        selectedDate=""
        sort="tokens"
        onSelectDate={() => {}}
        onSelectModel={() => {}}
        onSelectUser={() => {}}
        onSelectKind={() => {}}
        onChangeSort={() => {}}
      />,
    );
    const aiHtml = await renderWithI18n(<AiEfficacyTab days={14} tz="Asia/Shanghai" clampedFrom90={false} />);
    expect(tokenHtml).toContain('统计接口尚未启用');
    expect(tokenHtml).not.toContain('text-bad');
    expect(aiHtml).toContain('统计接口尚未启用');
    expect(aiHtml).not.toContain('报告不存在');
    expect(aiHtml).not.toContain('text-bad');
  });
});
