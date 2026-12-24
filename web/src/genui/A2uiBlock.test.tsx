import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it, vi } from 'vitest';
import assistantZh from '../locales/zh-CN/assistant.json';
import {
  applyChartCrossHighlight,
  extractHoveredEntityName,
  matchesCrossHighlightEntity,
  resolveChartHighlightTargets,
} from '../pages/reports/blocks/chart/ChartBlock';
import A2uiBlock, { hasInteractiveActions } from './A2uiBlock';
import { A2uiPlaceholder } from './A2uiPlaceholder';
import { A2uiReplyContext } from './context';

vi.mock('@a2ui/react', async () => {
  const actual = await vi.importActual<typeof import('@a2ui/react')>('@a2ui/react');
  return {
    ...actual,
    A2uiSurface: ({ surface }: { surface: { id: string } }) => <div data-mock-surface={surface.id} />,
  };
});

function makeI18n() {
  const instance = createInstance();
  void instance.init({
    lng: 'zh-CN',
    ns: ['assistant'],
    defaultNS: 'assistant',
    resources: { 'zh-CN': { assistant: assistantZh } },
    initAsync: false,
  });
  return instance;
}

describe('A2uiBlock historical ActionBar pastAction notice', () => {
  it('treats ActionBar items with chat actions as interactive, while keeping pure intent navigation non-historical-blocked', () => {
    expect(
      hasInteractiveActions(
        [{ id: 'ab', component: 'ActionBar', items: [{ label: '查日志', action: { event: { name: 'logs' } } }] }],
        new Set(),
      ),
    ).toBe(true);

    expect(
      hasInteractiveActions(
        [{ id: 'ab', component: 'ActionBar', items: [{ label: '打开审批', intent: 'open_approvals' }] }],
        new Set(),
      ),
    ).toBe(false);

    expect(
      hasInteractiveActions(
        [
          {
            id: 'ab',
            component: 'ActionBar',
            items: [
              { label: '打开审批', intent: 'open_approvals' },
              { label: '查慢查询', action: { event: { name: 'slow_sql' } } },
            ],
          },
        ],
        new Set(),
      ),
    ).toBe(true);

    expect(
      hasInteractiveActions([{ id: 'btn', component: 'Button', child: 't', action: { event: { name: 'go' } } }], new Set(['btn'])),
    ).toBe(false);
  });

  it('renders pastAction notice in historical replies only when ActionBar includes a chat action', () => {
    const i18n = makeI18n();
    const renderBlock = (items: Record<string, unknown>[], historical: boolean) =>
      renderToStaticMarkup(
        <I18nextProvider i18n={i18n}>
          <A2uiReplyContext.Provider value={{ messageId: 1, historical, onAction: vi.fn(), onNavigate: vi.fn() }}>
            <A2uiBlock
              steps={[
                {
                  id: 10,
                  seq: 1,
                  kind: 'tool',
                  name: 'show_ui',
                  status: 'ok',
                  arguments: {
                    components: [{ id: 'root', component: 'ActionBar', items }],
                  },
                },
              ]}
            />
          </A2uiReplyContext.Provider>
        </I18nextProvider>,
      );

    const historicalAction = renderBlock(
      [{ label: '查看慢日志', action: { event: { name: 'inspect_logs' } } }],
      true,
    );
    expect(historicalAction).toContain(assistantZh.a2ui.pastAction);

    const activeAction = renderBlock(
      [{ label: '查看慢日志', action: { event: { name: 'inspect_logs' } } }],
      false,
    );
    expect(activeAction).not.toContain(assistantZh.a2ui.pastAction);

    const historicalPureIntent = renderBlock(
      [{ label: '查看拓扑', intent: 'topology_focus', target: 'order-api' }],
      true,
    );
    expect(historicalPureIntent).not.toContain(assistantZh.a2ui.pastAction);
  });
});

describe('A2uiPlaceholder tailored shimmer skeletons', () => {
  it('renders dedicated 2-column WhatIf skeleton and horizontal ActionBar pill chips', () => {
    const i18n = makeI18n();

    const whatIfHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <A2uiPlaceholder shape="WhatIf" />
      </I18nextProvider>,
    );
    expect(whatIfHtml).toContain('data-draft-shape="WhatIf"');
    expect(whatIfHtml).toContain(assistantZh.a2ui.buildingShape.WhatIf);
    expect(whatIfHtml).toContain('sm:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)]');
    expect(whatIfHtml).toContain('grid-cols-2');

    const actionBarHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <A2uiPlaceholder shape="ActionBar" />
      </I18nextProvider>,
    );
    expect(actionBarHtml).toContain('data-draft-shape="ActionBar"');
    expect(actionBarHtml.match(/rounded-full border border-line\/60/g)).toHaveLength(3);
  });
});

describe('ChartBlock ECharts cross-highlight helpers', () => {
  it('matches entities case-insensitively with substring support and resolves series/category targets', () => {
    expect(matchesCrossHighlightEntity('order-api', 'ORDER-API')).toBe(true);
    expect(matchesCrossHighlightEntity('order-api', 'order-api · P99')).toBe(true);
    expect(matchesCrossHighlightEntity('order-api · P99', 'order-api')).toBe(true);
    expect(matchesCrossHighlightEntity('payment', 'order-api')).toBe(false);
    expect(matchesCrossHighlightEntity(null, 'order-api')).toBe(false);

    const lineOption = {
      series: [
        { type: 'line', name: 'order-api (p99)', data: [] },
        { type: 'line', name: 'payment-svc (p99)', data: [] },
      ],
    };
    expect(resolveChartHighlightTargets(lineOption, 'order-api')).toEqual([{ seriesName: 'order-api (p99)' }]);

    const barOption = {
      xAxis: { type: 'category', data: ['gateway', 'order-api', 'redis'] },
      series: [{ type: 'bar', name: 'value', data: [10, 42, 7] }],
    };
    expect(resolveChartHighlightTargets(barOption, 'ORDER-API')).toEqual([{ seriesIndex: 0, dataIndex: 1 }]);

    const pieOption = {
      series: [{ type: 'pie', data: [{ name: 'order-api', value: 12 }, { name: 'auth-svc', value: 4 }] }],
    };
    expect(resolveChartHighlightTargets(pieOption, 'auth-svc')).toEqual([{ seriesIndex: 0, name: 'auth-svc' }]);
  });

  it('dispatches downplay before highlight and extracts hovered entity names across chart types', () => {
    const actions: unknown[] = [];
    const mockChart = {
      isDisposed: () => false,
      dispatchAction: (payload: unknown) => actions.push(payload),
    };
    const option = {
      series: [{ type: 'line', name: 'order-api', data: [] }],
    };

    applyChartCrossHighlight(mockChart, option, 'order-api');
    expect(actions).toEqual([
      { type: 'downplay' },
      { type: 'highlight', seriesName: 'order-api' },
    ]);

    actions.length = 0;
    applyChartCrossHighlight(mockChart, option, null);
    expect(actions).toEqual([{ type: 'downplay' }]);

    expect(extractHoveredEntityName({ seriesType: 'line', seriesName: 'order-api', name: '12:00' })).toBe('order-api');
    expect(extractHoveredEntityName({ seriesType: 'bar', seriesName: 'value', name: 'order-api' })).toBe('order-api');
    expect(extractHoveredEntityName({ seriesType: 'pie', seriesName: '', name: 'payment-svc' })).toBe('payment-svc');
    expect(extractHoveredEntityName({ seriesType: 'bar', seriesName: 'value', name: '' })).toBeNull();
  });
});
