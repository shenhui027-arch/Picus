import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import type { WhatIfOverrideSnapshot } from '../../genui/InteractiveViews';
import assistantZh from '../../locales/zh-CN/assistant.json';
import reportsZh from '../../locales/zh-CN/reports.json';
import { Popover, TooltipProvider } from '../../ui';
import type { PageTemplate } from '../reports/types';
import type { AssistantCustomTemplate } from './api';
import { buildConvertReportPayload, ConvertReportForm } from './ConvertReportDialog';
import { filterTemplates, SlashTemplateMenu, TemplateChip, TemplateToolbarButton } from './TemplatePicker';
import { mergeAssistantTemplates, rankTemplatesForConversation, resolveInitialTemplate } from './templates';
import type { Message } from './types';
import {
  collectTurnWhatIfState,
  extractMessageWhatIfTargets,
  resolveConvertTargetMessage,
  whatIfOverrideKey,
} from './whatIfOverrides';

vi.mock('../../i18n', () => ({ default: { language: 'zh-CN' } }));

function makeI18n() {
  const instance = createInstance();
  void instance.init({
    lng: 'zh-CN',
    ns: ['assistant', 'reports'],
    defaultNS: 'assistant',
    resources: { 'zh-CN': { assistant: assistantZh, reports: reportsZh } },
    initAsync: false,
  });
  return instance;
}

const builtinTemplates: PageTemplate[] = [
  {
    key: 'capacity-forecast',
    version: 2,
    title: '容量预测',
    purpose: '评估水位与扩容余量',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    blocks: [
      { key: 'kpi', type: 'stats', width: 'full', slots: null },
      { key: 'trend', type: 'chart', kind: 'line', width: 'two-thirds', slots: null },
      { key: 'detail', type: 'table', width: 'one-third', slots: null },
    ],
    cover: ['kpi', 'trend'],
    example: true,
    assistant_eligible: true,
    category: 'analysis',
  },
  {
    key: 'rca-investigation',
    version: 1,
    title: '根因调查',
    purpose: '故障根因与时间线复盘',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    blocks: [
      { key: 'tl', type: 'timeline', width: 'full', slots: null },
      { key: 'rank', type: 'ranking', width: 'half', slots: null },
    ],
    cover: ['tl'],
    example: true,
    assistant_eligible: true,
    category: 'incident',
  },
];

const customTemplates: AssistantCustomTemplate[] = [
  {
    id: 12,
    key: 'custom:12',
    name: '核心链路扩容评审卡',
    description: '包含 QPS 推演与容量水位的团队标准模板',
    category: 'analysis',
    scope: 'platform',
    theme: 'executive',
    base_template_key: 'capacity-forecast',
    template_key: 'capacity-forecast',
    template_version: 2,
    layout_spec: {
      layout_preset: 'executive',
      blocks: [
        { key: 'hero', type: 'stats', width: 'full', slots: null },
        { key: 'sim', type: 'chart', kind: 'area', width: 'half', slots: null },
        { key: 'cmp', type: 'comparison', width: 'half', slots: null },
      ],
    },
    bindings: {},
    owner_id: 1,
    assistant_eligible: true,
    can_edit: true,
    can_delete: true,
    created_at: '2026-12-25T08:00:00Z',
    updated_at: '2026-12-25T09:00:00Z',
  },
  {
    id: 13,
    key: 'custom:13',
    name: '仅平台巡检模板',
    description: '不可在助手使用',
    category: 'periodic',
    scope: 'personal',
    theme: 'compact',
    template_key: 'daily-health-brief',
    template_version: 1,
    bindings: {},
    owner_id: 1,
    assistant_eligible: false,
    can_edit: true,
    can_delete: true,
    created_at: '2026-12-25T08:00:00Z',
    updated_at: '2026-12-25T09:00:00Z',
  },
];

function makeWhatIfMessage(id: number, stepId: number, componentId = 'cap-sim'): Message {
  return {
    id,
    role: 'assistant',
    content: '已构建扩容容量推演模型，可调整副本数观察单副本 QPS。',
    status: 'complete',
    error: '',
    notice: '',
    model_name: 'gpt-5',
    run_id: 1,
    created_at: '2026-12-25T10:00:00Z',
    steps: [
      {
        id: stepId,
        run_id: 1,
        seq: 1,
        parent_step_id: null,
        kind: 'tool',
        name: 'show_ui',
        arguments: {
          panel_id: 'capacity',
          components: [
            {
              id: componentId,
              component: 'WhatIf',
              title: '扩容推演',
              controls: [
                { key: 'replicas', label: '副本数', min: 1, max: 16, step: 1, value: 4 },
              ],
              metrics: [
                { label: '单副本 QPS', expr: '1200 / replicas', unit: 'req/s' },
              ],
            },
          ],
        },
        text: '',
        summary: '',
        result: '',
        truncated: false,
        status: 'ok',
        error: '',
        ref: '',
        started_at: '2026-12-25T10:00:00Z',
        duration_ms: 10,
      },
    ],
  };
}

describe('whatIfOverrides turn extraction & scoping', () => {
  it('resolves target message and scopes live WhatIf overrides strictly to that turn', () => {
    const turn1 = makeWhatIfMessage(10, 101, 'sim-old');
    const turn2 = makeWhatIfMessage(20, 202, 'sim-new');
    expect(resolveConvertTargetMessage([turn1, turn2])?.id).toBe(20);
    expect(resolveConvertTargetMessage([turn1, turn2], 10)?.id).toBe(10);

    expect(extractMessageWhatIfTargets(turn2)).toEqual([
      { stepId: 202, componentId: 'sim-new', title: '扩容推演' },
    ]);

    const overrides = new Map<string, WhatIfOverrideSnapshot>([
      [
        whatIfOverrideKey(101, 'sim-old'),
        {
          messageId: 10,
          stepId: 101,
          componentId: 'sim-old',
          title: '旧推演',
          values: { replicas: 12 },
          defaults: { replicas: 4 },
          changed: true,
          summaryPairs: [{ kind: 'control', label: '副本数', baselineDisplay: '4', currentDisplay: '12' }],
        },
      ],
      [
        whatIfOverrideKey(202, 'sim-new'),
        {
          messageId: 20,
          stepId: 202,
          componentId: 'sim-new',
          title: '扩容推演',
          values: { replicas: 8 },
          defaults: { replicas: 4 },
          changed: true,
          summaryPairs: [
            { kind: 'control', label: '副本数', baselineDisplay: '4', currentDisplay: '8' },
            { kind: 'metric', label: '单副本 QPS', baselineDisplay: '300 req/s', currentDisplay: '150 req/s' },
          ],
        },
      ],
    ]);

    // Turn 2 only receives step 202 override — never leaks turn 1's step 101
    const state = collectTurnWhatIfState(turn2, overrides);
    expect(state.hasWhatIf).toBe(true);
    expect(state.payloadOverrides).toEqual([
      { step_id: 202, component_id: 'sim-new', values: { replicas: 8 } },
    ]);
    expect(state.adjustedOverrides).toHaveLength(1);

    // Cleared map after Reset returns hasWhatIf=true with empty overrides
    const resetState = collectTurnWhatIfState(turn2, new Map());
    expect(resetState.hasWhatIf).toBe(true);
    expect(resetState.payloadOverrides).toEqual([]);
    expect(resetState.adjustedOverrides).toEqual([]);
  });
});

describe('ConvertReportDialog payload & visual rendering', () => {
  const turn = makeWhatIfMessage(20, 202, 'cap-sim');
  const adjustedSnapshot: WhatIfOverrideSnapshot = {
    messageId: 20,
    stepId: 202,
    componentId: 'cap-sim',
    title: '扩容推演',
    values: { replicas: 8 },
    defaults: { replicas: 4 },
    changed: true,
    summaryPairs: [
      { kind: 'control', label: '副本数', baselineDisplay: '4', currentDisplay: '8' },
      { kind: 'metric', label: '单副本 QPS', baselineDisplay: '300 req/s', currentDisplay: '150 req/s' },
    ],
  };

  it('builds default original payload without overrides and explicit adjusted payload with overrides', () => {
    const whatIfAdjusted = collectTurnWhatIfState(
      turn,
      new Map([[whatIfOverrideKey(202, 'cap-sim'), adjustedSnapshot]]),
    );

    // Default original mode NEVER sends what_if_overrides
    expect(
      buildConvertReportPayload({
        templateKey: 'custom:12',
        messageId: 20,
        language: 'zh-CN',
        whatIfState: whatIfAdjusted,
        whatIfMode: 'original',
      }),
    ).toEqual({
      template_key: 'custom:12',
      message_id: 20,
      language: 'zh-CN',
      what_if_mode: 'original',
    });

    // Explicit adjusted mode sends exact step_id, component_id, values
    expect(
      buildConvertReportPayload({
        templateKey: 'custom:12',
        messageId: 20,
        language: 'zh-CN',
        whatIfState: whatIfAdjusted,
        whatIfMode: 'adjusted',
      }),
    ).toEqual({
      template_key: 'custom:12',
      message_id: 20,
      language: 'zh-CN',
      what_if_mode: 'adjusted',
      what_if_overrides: [{ step_id: 202, component_id: 'cap-sim', values: { replicas: 8 } }],
    });

    // After Reset (empty overrides), even requesting adjusted safely degrades to original
    const whatIfReset = collectTurnWhatIfState(turn, new Map());
    expect(
      buildConvertReportPayload({
        templateKey: 'capacity-forecast',
        messageId: 20,
        language: 'zh-CN',
        whatIfState: whatIfReset,
        whatIfMode: 'adjusted',
      }),
    ).toEqual({
      template_key: 'capacity-forecast',
      message_id: 20,
      language: 'zh-CN',
      what_if_mode: 'original',
    });

    // Turns without WhatIf omit what_if_mode entirely
    expect(
      buildConvertReportPayload({
        templateKey: 'capacity-forecast',
        messageId: 20,
        language: 'zh-CN',
        whatIfState: { hasWhatIf: false, targets: [], adjustedOverrides: [], payloadOverrides: [] },
        whatIfMode: 'original',
      }),
    ).toEqual({
      template_key: 'capacity-forecast',
      message_id: 20,
      language: 'zh-CN',
    });
  });

  it('keeps the first template keyboard reachable when no template is recommended', () => {
    const client = new QueryClient();
    client.setQueryData(['pages', 'templates', 'assistant'], { items: builtinTemplates });
    client.setQueryData(['pages', 'custom-templates', 'assistant'], { items: [], total: 0 });
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={makeI18n()}>
        <QueryClientProvider client={client}>
          <MemoryRouter>
            <TooltipProvider>
              <ConvertReportForm conversationId="55" language="zh-CN" onClose={vi.fn()} />
            </TooltipProvider>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    expect(html.match(/role="radio" aria-checked="true" tabindex="0"/gi)).toHaveLength(1);
  });

  it('renders custom + built-in visual template cards, recommendation badge, and Issue #836 WhatIf selector', () => {
    const client = new QueryClient();
    client.setQueryData(['pages', 'templates', 'assistant'], { items: builtinTemplates });
    client.setQueryData(['pages', 'custom-templates', 'assistant'], { items: customTemplates, total: 2 });
    const i18n = makeI18n();

    const whatIfAdjusted = collectTurnWhatIfState(
      turn,
      new Map([[whatIfOverrideKey(202, 'cap-sim'), adjustedSnapshot]]),
    );

    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter>
            <TooltipProvider>
              <ConvertReportForm
                conversationId="55"
                messageId={20}
                language="zh-CN"
                messages={[turn]}
                targetMessage={turn}
                whatIfState={whatIfAdjusted}
                onClose={vi.fn()}
              />
            </TooltipProvider>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );

    // Custom & built-in grouped templates (ineligible custom:13 excluded)
    expect(html).toContain('自定义模板');
    expect(html).toContain('内置模板');
    expect(html).toContain('核心链路扩容评审卡');
    expect(html).toContain('团队共享');
    expect(html).not.toContain('仅平台巡检模板');
    expect(html).toContain('推荐');
    expect(html).toContain('3 块');
    // Category filter chips & evidence match indicator
    expect(html).toContain('data-convert-category-filters');
    expect(html).toContain('全部');
    expect(html).toContain('事件');
    expect(html).toContain('分析');
    expect(html).toContain('定期');
    expect(html).toContain('图表');
    expect(html).toContain('data-template-match');
    expect(html).toContain('匹配 1 项依据');

    // Explicit #836 WhatIf assumption selector with default original checked + inline diff preview
    expect(html).toContain('推演假设处理方式');
    expect(html).toContain('保留原回答的假设（默认）');
    expect(html).toContain('未保存本次调整，报告与导出将标注为原回答假设');
    expect(html).toContain('保存当前推演数值');
    expect(html).toContain('服务端重算并标注为用户调整的假设，不影响原回答、不计入观测证据');
    expect(html).toContain('副本数:');
    expect(html).toContain('4');
    expect(html).toContain('8');
    expect(html).toContain('单副本 QPS:');
    expect(html).toContain('300 req/s');
    expect(html).toContain('150 req/s');

    // Reset state disables adjusted option and shows fallback hint
    const whatIfReset = collectTurnWhatIfState(turn, new Map());
    const resetHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter>
            <TooltipProvider>
              <ConvertReportForm
                conversationId="55"
                messageId={20}
                language="zh-CN"
                messages={[turn]}
                targetMessage={turn}
                whatIfState={whatIfReset}
                onClose={vi.fn()}
              />
            </TooltipProvider>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
    expect(resetHtml).toContain('未调整');
    expect(resetHtml).toContain('当前无未保存的推演调整（重置后自动回退为原回答假设）');
    expect(resetHtml).toMatch(/disabled=""[^>]*>.*保存当前推演数值/);
  });

  it('ranks capacity templates higher when the conversation includes WhatIf capacity evidence', () => {
    const merged = mergeAssistantTemplates(builtinTemplates, customTemplates);
    const ranked = rankTemplatesForConversation(merged, [turn], turn);
    expect(ranked.get('custom:12')?.recommended).toBe(true);
    expect(ranked.get('capacity-forecast')?.recommended).toBe(true);
    expect(ranked.get('capacity-forecast')?.matchedEvidence).toBeGreaterThan(0);
    expect(ranked.get('rca-investigation')?.recommended).toBe(false);
  });

  it('computes slot match counts when templates declare data slots', () => {
    const slottedTemplates = mergeAssistantTemplates(
      [
        {
          ...builtinTemplates[0],
          slots: [
            { key: 'sim', label: '推演', required: false, sources: [{ kind: 'show_ui', pick: 'frozen' }] },
            { key: 'trend', label: '趋势', required: false, sources: [{ kind: 'query_promql', pick: 'series' }] },
          ],
        },
      ],
      [],
    );
    const ranked = rankTemplatesForConversation(slottedTemplates, [turn], turn);
    expect(ranked.get('capacity-forecast')?.matchedSlots).toBe(1);
    expect(ranked.get('capacity-forecast')?.totalSlots).toBe(2);
  });

  it('guards URL ?template= consumption until the matching query finishes loading', () => {
    const customOnly = mergeAssistantTemplates([], customTemplates);
    const allItems = mergeAssistantTemplates(builtinTemplates, customTemplates);

    // Built-in key must WAIT while builtinPending is true even if custom templates resolved first
    expect(
      resolveInitialTemplate({
        initialTemplateKey: 'capacity-forecast',
        templateItems: customOnly,
        builtinPending: true,
        customPending: false,
      }),
    ).toEqual({ status: 'wait' });

    // Once built-in templates resolve, built-in key matches and consumes
    const resolvedBuiltin = resolveInitialTemplate({
      initialTemplateKey: 'capacity-forecast',
      templateItems: allItems,
      builtinPending: false,
      customPending: false,
    });
    expect(resolvedBuiltin.status).toBe('consumed');
    expect(resolvedBuiltin.match?.key).toBe('capacity-forecast');

    // Custom key must WAIT while customPending is true even if built-ins resolved first
    expect(
      resolveInitialTemplate({
        initialTemplateKey: 'custom:12',
        templateItems: builtinTemplates,
        builtinPending: false,
        customPending: true,
      }),
    ).toEqual({ status: 'wait' });
  });
});

describe('TemplatePicker custom + built-in grouping & filtering', () => {
  it('merges, filters, and renders custom templates alongside presets with category pills and block counts', () => {
    const i18n = makeI18n();
    const tReports = i18n.getFixedT('zh-CN', 'reports');
    const merged = mergeAssistantTemplates(builtinTemplates, customTemplates);

    // Only assistant-eligible custom templates appear, ordered before built-ins
    expect(merged.map(t => t.key)).toEqual(['custom:12', 'capacity-forecast', 'rca-investigation']);

    // Filter matches custom template by description & keeps custom-first order
    const matched = filterTemplates(merged, 'QPS', tReports);
    expect(matched.map(t => t.key)).toEqual(['custom:12']);

    const allHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <Popover open>
            <SlashTemplateMenu
              id="slash-test"
              templates={merged}
              activeIndex={0}
              selectedKey="custom:12"
              onHover={vi.fn()}
              onSelect={vi.fn()}
            />
          </Popover>
          <TemplateChip template={merged[0]} onDismiss={vi.fn()} />
          <TemplateToolbarButton
            templates={merged}
            selected={merged[0]}
            disabled={false}
            open={false}
            onOpenChange={vi.fn()}
            onSelect={vi.fn()}
          />
        </TooltipProvider>
      </I18nextProvider>,
    );

    expect(allHtml).toContain('模板：核心链路扩容评审卡');
    expect(allHtml).toContain('aria-label="模板"');
  });
});
