import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it, vi } from 'vitest';
import assistantZh from '../locales/zh-CN/assistant.json';
import { fullCatalog } from './basicCatalog';
import { A2uiReplyContext, PanelViewContext } from './context';
import { CrossHighlightProvider, normalizeEntityName, useCrossHighlight } from './crossHighlight';
import { isValidActionIntent, parseAction, resolveActionIntentPath, uiText } from './format';
import {
  ActionBarView,
  buildActionBarMessage,
  buildWhatIfOverrideSnapshot,
  CompareCardView,
  computeWhatIfTone,
  defaultControlStep,
  formatWhatIfNumber,
  readSegmentThumbRect,
  resolveViewSwitchValue,
  segmentThumbStyle,
  ViewSwitchView,
  WhatIfView,
} from './InteractiveViews';
import { projectPanels } from './panels';
import { evaluateSafeExpr, validateSafeExpr } from './safeExpr';
import { SourceContext } from './source';
import { buildWhatIfValues } from './whatIfContext';
import { alignedWhatIfValue, whatIfGrid } from './whatIfGrid';
import { prepareSurface, rendererSurface } from './surface';

function makeTestI18n() {
  const instance = createInstance();
  void instance.init({ lng: 'zh-CN', ns: ['assistant'], defaultNS: 'assistant', resources: { 'zh-CN': { assistant: assistantZh } }, initAsync: false });
  return instance;
}

describe('ViewSwitch', () => {
  const options = [
    { label: '按服务', value: 'service', badge: '4', child: 'pane-svc' },
    { label: '按节点', value: 'host', child: 'pane-host' },
  ];

  it('renders segmented and pill variants and restores active pane from PanelViewContext', () => {
    const i18n = makeTestI18n();
    const render = (variant: 'segmented' | 'pills', saved?: string) => {
      const views = saved ? new Map([['sw', new Map<string, unknown>([['value', saved]])]]) : undefined;
      return renderToStaticMarkup(
        <I18nextProvider i18n={i18n}>
          <PanelViewContext.Provider value={views}>
            <ViewSwitchView
              componentId="sw"
              title="维度切换"
              variant={variant}
              defaultValue="service"
              options={options}
              renderChild={id => <div data-child={id}>Child {id}</div>}
            />
          </PanelViewContext.Provider>
        </I18nextProvider>,
      );
    };

    const initial = render('segmented');
    expect(initial).toContain('role="tablist"');
    expect(initial).toContain('维度切换');
    expect(initial).toContain('data-child="pane-svc"');
    expect(initial).not.toContain('data-child="pane-host"');
    expect(initial).toContain('ui-swap');

    const switched = render('pills', 'host');
    expect(switched).toContain('data-child="pane-host"');
    expect(switched).not.toContain('data-child="pane-svc"');
    expect(switched).toMatch(/aria-selected="true"[^>]*><span>按节点<\/span>/);
  });

  it('resolves fallback option cleanly when default or saved value is missing', () => {
    expect(resolveViewSwitchValue(options, 'host')).toBe('host');
    expect(resolveViewSwitchValue(options, 'missing')).toBe('service');
    expect(resolveViewSwitchValue(options, 'service', 'host')).toBe('host');
    expect(resolveViewSwitchValue(options, 'host', 'stale')).toBe('host');
  });

  it('measures 2D segmented thumb geometry for wrapped multi-row tabs', () => {
    const firstRow = readSegmentThumbRect({ offsetLeft: 2, offsetTop: 2, offsetWidth: 74, offsetHeight: 28 });
    expect(firstRow).toEqual({ left: 2, top: 2, width: 74, height: 28 });
    expect(segmentThumbStyle(firstRow!)).toEqual({
      transform: 'translate(2px, 2px)',
      width: '74px',
      height: '28px',
    });

    // Wrapped onto second row in narrow dock/mobile
    const secondRow = readSegmentThumbRect({ offsetLeft: 18, offsetTop: 32, offsetWidth: 96, offsetHeight: 30 });
    expect(secondRow).toEqual({ left: 18, top: 32, width: 96, height: 30 });
    expect(segmentThumbStyle(secondRow!)).toEqual({
      transform: 'translate(18px, 32px)',
      width: '96px',
      height: '30px',
    });

    expect(readSegmentThumbRect(null)).toBeNull();
    expect(readSegmentThumbRect({ offsetLeft: 0, offsetTop: 0, offsetWidth: 0, offsetHeight: 28 })).toBeNull();
    expect(readSegmentThumbRect({ offsetLeft: 0, offsetTop: 0, offsetWidth: 80, offsetHeight: 0 })).toBeNull();
  });

  it('validates children, remaps hyphenated child IDs, and reserves pane footprint in surface.ts', () => {
    const valid = prepareSurface(
      {
        components: [
          {
            id: 'root',
            component: 'ViewSwitch',
            title: '视图',
            defaultValue: 'chart',
            options: [
              { label: '摘要', value: 'text', child: 'pane-text' },
              { label: '趋势', value: 'chart', child: 'pane-chart' },
            ],
          },
          { id: 'pane-text', component: 'Text', text: 'Overview' },
          { id: 'pane-chart', component: 'Chart', kind: 'line', query: 'up' },
        ],
      },
      fullCatalog,
    );
    expect(valid).not.toBeNull();
    expect(valid!.partial).toBe(false);

    const { render, names } = rendererSurface(valid!.args);
    const rootNode = render.components.find(c => c.id === 'root')!;
    const mappedOpts = rootNode.options as { child: string }[];
    expect(mappedOpts[0].child).toBe(names.get('pane-text'));
    expect(mappedOpts[1].child).toBe(names.get('pane-chart'));

    const wrapped = rendererSurface({
      components: [
        { id: 'root', component: 'Grid', children: ['sw'] },
        ...valid!.args.components.map(c => (c.id === 'root' ? { ...c, id: 'sw' } : c)),
      ],
    });
    expect(wrapped.modes.get('root')).toBe('plot');

    // Rejects duplicate option values, invalid defaultValue, and < 2 options
    const dupValues = prepareSurface(
      {
        components: [
          {
            id: 'root',
            component: 'ViewSwitch',
            options: [
              { label: 'A', value: 'same', child: 'c1' },
              { label: 'B', value: 'same', child: 'c2' },
            ],
          },
          { id: 'c1', component: 'Text', text: '1' },
          { id: 'c2', component: 'Text', text: '2' },
        ],
      },
      fullCatalog,
    );
    expect(dupValues).toBeNull();

    const badDefault = prepareSurface(
      {
        components: [
          {
            id: 'root',
            component: 'ViewSwitch',
            defaultValue: 'unknown',
            options: [
              { label: 'A', value: 'a', child: 'c1' },
              { label: 'B', value: 'b', child: 'c2' },
            ],
          },
          { id: 'c1', component: 'Text', text: '1' },
          { id: 'c2', component: 'Text', text: '2' },
        ],
      },
      fullCatalog,
    );
    expect(badDefault).toBeNull();
  });
});

describe('CompareCard & CrossHighlight', () => {
  it('renders comparison header pills, formatted rows, delta badges, summary and figure selection', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
    const onSelect = vi.fn();
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <CrossHighlightProvider>
          <SourceContext.Provider value={{ stepId: 9, originals: new Map([['_picus_0', 'cmp']]) }}>
            <A2uiReplyContext.Provider
              value={{
                messageId: 5,
                onSelect,
                selections: [
                  {
                    label: '发布前后对比',
                    ref: { message_id: 5, step_id: 9, component_id: 'cmp', kind: 'component', field: 'items', rows: [0] },
                  },
                ],
              }}
            >
              <CompareCardView
                componentId="_picus_0"
                title="发布前后对比"
                subtitle="v2.3 -> v2.4"
                leftLabel="发布前"
                rightLabel="发布后"
                items={[
                  { label: 'P99 延迟', left: 120, right: 340, delta: '+183%', unit: 'ms', tone: 'bad' },
                  { label: '错误率', left: 0.5, right: 0.4, delta: '-0.1pp', unit: '%', tone: 'good' },
                  { label: '缺测项', left: null, right: 12 },
                ]}
                summary="发布后 P99 显著上升，建议回滚或检查连接池配置。"
              />
            </A2uiReplyContext.Provider>
          </SourceContext.Provider>
        </CrossHighlightProvider>
      </I18nextProvider>,
    );

    expect(html).toContain('发布前后对比');
    expect(html).toContain('发布前');
    expect(html).toContain('发布后');
    expect(html).toContain('120ms');
    expect(html).toContain('340ms');
    expect(html).toContain('+183%');
    expect(html).toContain('0.50%');
    expect(html).toContain('—');
    expect(html).toContain('发布后 P99 显著上升');
    expect(html).toMatch(/data-figure-target="0"[^>]*aria-pressed="true"/);
    expect(onSelect).not.toHaveBeenCalled();
  });

  it('normalizes entity names case-insensitively and provides safe defaults outside provider', () => {
    expect(normalizeEntityName('  Order-Service  ')).toBe('order-service');
    expect(normalizeEntityName('   ')).toBeNull();
    expect(normalizeEntityName(null)).toBeNull();

    function Probe() {
      const { activeEntity, matchesEntity } = useCrossHighlight();
      return <output>{`${activeEntity ?? 'none'}:${matchesEntity('api')}`}</output>;
    }
    expect(renderToStaticMarkup(<Probe />)).toContain('<output>none:false</output>');
  });
});

describe('ActionBar', () => {
  const items = [
    {
      label: '查看慢日志',
      detail: '最近 15 分钟耗时 > 500ms',
      icon: 'search',
      variant: 'primary' as const,
      action: { event: { name: 'inspect_logs', userMessage: '查看最近 15 分钟慢日志', context: { service: 'orders' } } },
    },
    {
      label: '对比上一版本',
      action: { event: { name: 'compare_release' } },
    },
  ];

  it('enables buttons only on active replies and formats actionMessage payloads', () => {
    const activeHtml = renderToStaticMarkup(
      <A2uiReplyContext.Provider value={{ onAction: vi.fn(), historical: false }}>
        <ActionBarView componentId="ab" title="推荐下一步" items={items} />
      </A2uiReplyContext.Provider>,
    );
    expect(activeHtml).toContain('推荐下一步');
    expect(activeHtml).toContain('查看慢日志');
    expect(activeHtml).not.toContain('disabled=""');

    const historicalHtml = renderToStaticMarkup(
      <A2uiReplyContext.Provider value={{ onAction: vi.fn(), historical: true }}>
        <ActionBarView componentId="ab" items={items} />
      </A2uiReplyContext.Provider>,
    );
    expect(historicalHtml.match(/disabled=""/g)).toHaveLength(2);

    const payload = buildActionBarMessage(items[0], { step_id: 12, component_id: 'ab' }, [
      { component_id: 'chart', start: 100, end: 200, source: 'Prometheus' },
    ]);
    expect(parseAction(payload)).toEqual({
      name: 'inspect_logs',
      label: '查看最近 15 分钟慢日志',
      context: { service: 'orders' },
      source: {
        step_id: 12,
        component_id: 'ab',
        evidence: [{ component_id: 'chart', start: 100, end: 200, source: 'Prometheus' }],
      },
    });
  });

  it('prevents ActionBar inside Button and rejects empty event names in surface.ts', () => {
    const nested = prepareSurface(
      {
        components: [
          { id: 'root', component: 'Button', child: 'ab', action: { event: { name: 'go' } } },
          { id: 'ab', component: 'ActionBar', items },
        ],
      },
      fullCatalog,
    );
    expect(nested).toBeNull();

    const blankEvent = prepareSurface(
      {
        components: [
          { id: 'root', component: 'ActionBar', items: [{ label: 'Run', action: { event: { name: '   ' } } }] },
        ],
      },
      fullCatalog,
    );
    expect(blankEvent).toBeNull();
  });

  it('validates typed platform route intents and renders direct navigation cues', () => {
    expect(resolveActionIntentPath('topology_focus', 'order-api')).toBe('/topology?focus=order-api');
    expect(resolveActionIntentPath('topology_focus', 'redis@host:6379')).toBe('/topology?focus=redis%40host%3A6379');
    expect(resolveActionIntentPath('open_approvals')).toBe('/approvals');
    expect(resolveActionIntentPath('open_silences')).toBe('/incidents?view=silences');
    expect(resolveActionIntentPath('open_workflows')).toBe('/workflows');
    expect(resolveActionIntentPath('open_incident', '42')).toBe('/incidents/42');

    // Reject arbitrary external URLs, path traversal, and invalid IDs
    expect(isValidActionIntent('topology_focus', 'https://evil.example')).toBe(false);
    expect(isValidActionIntent('topology_focus', '../admin')).toBe(false);
    expect(isValidActionIntent('topology_focus', 'a..b')).toBe(false);
    expect(isValidActionIntent('topology_focus')).toBe(false);
    expect(isValidActionIntent('open_incident', '0')).toBe(false);
    expect(isValidActionIntent('open_incident', 'abc')).toBe(false);
    expect(isValidActionIntent('open_approvals', 'extra')).toBe(false);

    const intentItems = [
      { label: '查看拓扑', detail: '聚焦 order-api', variant: 'primary' as const, intent: 'topology_focus' as const, target: 'order-api' },
      { label: '审批中心', intent: 'open_approvals' as const },
      { label: '事件 #42', intent: 'open_incident' as const, target: '42' },
    ];
    const validIntentSurface = prepareSurface(
      { components: [{ id: 'root', component: 'ActionBar', items: intentItems }] },
      fullCatalog,
    );
    expect(validIntentSurface).not.toBeNull();
    expect(validIntentSurface!.partial).toBe(false);

    const badUrlSurface = prepareSurface(
      { components: [{ id: 'root', component: 'ActionBar', items: [{ label: 'Bad', intent: 'topology_focus', target: 'https://evil.example' }] }] },
      fullCatalog,
    );
    expect(badUrlSurface).toBeNull();

    // Intent items stay navigable even on historical replies when onNavigate is wired
    const historicalWithNav = renderToStaticMarkup(
      <A2uiReplyContext.Provider value={{ onNavigate: vi.fn(), historical: true }}>
        <ActionBarView componentId="ab" items={intentItems} />
      </A2uiReplyContext.Provider>,
    );
    expect(historicalWithNav).toContain('data-action-intent="topology_focus"');
    expect(historicalWithNav).toContain('data-intent-path="/topology?focus=order-api"');
    expect(historicalWithNav).toContain('data-intent-path="/approvals"');
    expect(historicalWithNav).toContain('data-intent-path="/incidents/42"');
    expect(historicalWithNav).not.toContain('disabled=""');

    // Without onNavigate handler, intent items disable safely
    const withoutNav = renderToStaticMarkup(
      <A2uiReplyContext.Provider value={{ historical: false }}>
        <ActionBarView componentId="ab" items={intentItems} />
      </A2uiReplyContext.Provider>,
    );
    expect(withoutNav.match(/disabled=""/g)).toHaveLength(3);
  });
});

describe('WhatIf', () => {
  const spec = {
    title: '扩容容量推演',
    subtitle: '调整副本数与流量预估 CPU 占用',
    controls: [
      { key: 'qps', label: '峰值 QPS', min: 100, max: 2000, step: 100, value: 800, unit: 'req/s' },
      { key: 'replicas', label: '副本数', min: 1, max: 16, step: 1, value: 4 },
    ],
    metrics: [
      { label: '单副本 CPU', expr: 'qps / (replicas * 4)', unit: '%', max: 100, warnAt: 70, badAt: 85 },
      { label: '可用余量', expr: 'clamp(100 - qps / (replicas * 4), 0, 100)', unit: '%', max: 100, warnAt: 30, badAt: 15, invertTone: true },
    ],
    note: '仅按线性关系估算，未计入缓存抖动。',
  };
  const props = { componentId: 'sim', ...spec };

  const fixture = resolve(dirname(fileURLToPath(import.meta.url)), '../../../server/internal/genui/testdata/whatif_v1.json');
  const cases = JSON.parse(readFileSync(fixture, 'utf8')) as {
    version: number;
    expressions: { expr: string; valid: boolean; value: number | null; display: string }[];
    controls: ({
      control: { min: number; max: number; step?: number; value: number; unit?: string };
      valid: boolean;
      aligned?: boolean;
      last: number;
      display?: string;
    } & ({ outOfRange: true } | { outOfRange?: false; snap: number }))[];
  };

  it('matches v1 validation, rounding, missing values and display for each server fixture', () => {
    expect(cases.version).toBe(1);
    for (const { expr, valid, value, display } of cases.expressions) {
      expect(validateSafeExpr(expr, new Set(['count'])), expr).toBe(valid);
      const result = evaluateSafeExpr(expr, { count: 3 });
      expect(result, expr).toBe(value);
      expect(formatWhatIfNumber(result), expr).toBe(display);
      const args = { components: [{
        id: 'root', component: 'WhatIf', title: 'Scenario',
        controls: [{ key: 'count', label: 'Count', min: 0, max: 10, value: 3 }],
        metrics: [{ label: 'Result', expr }],
      }] };
      expect(!!prepareSurface(args, fullCatalog), expr).toBe(valid);
      expect(uiText(args), expr).toBe(`Scenario\n- Result: ${display}`);
    }
  });

  it('validates the same decimal grids as the server and replays the nearest reachable value', () => {
    const metrics = [{ label: 'Next', expr: 'count + 1' }];
    for (const sample of cases.controls) {
      const { control, valid, last, display, aligned = valid } = sample;
      const slider = { key: 'count', label: 'Count', ...control };
      const grid = whatIfGrid(slider)!;
      const args = { components: [{ id: 'root', component: 'WhatIf', title: 'Scenario', controls: [slider], metrics }] };
      expect(!!prepareSurface(args, fullCatalog), JSON.stringify(control)).toBe(valid);
      expect(grid.max).toBe(control.max);
      expect(grid.last).toBe(last);
      expect(alignedWhatIfValue(grid, control.value)).toBe(aligned);
      const [panel] = projectPanels([{ id: 17, seq: 1, arguments: args }], fullCatalog);
      expect(panel.invalid).toBe(!!sample.outOfRange);
      if (sample.outOfRange) {
        expect(uiText(args)).toBe('Scenario\n- Next: —');
        continue;
      }
      const { snap } = sample;
      const defaults = buildWhatIfValues([{ ...slider, ...grid }]);
      expect(defaults.count).toBe(snap);
      expect(uiText(args)).toBe(`Scenario\n- Next: ${formatWhatIfNumber(snap + 1)}`);
      const values = buildWhatIfValues([{ ...slider, ...grid }], { count: grid.min });
      const snapshot = buildWhatIfOverrideSnapshot({ stepId: 17, componentId: 'root', controls: [slider], metrics, defaults, values });
      expect(snapshot.changed).toBe(snap !== grid.min);
      expect(snapshot.values.count).toBe(grid.min);
      if (display) expect(snapshot.summaryPairs[0].baselineDisplay).toBe(display);
      if (last === grid.min || (aligned && control.value > last)) {
        const html = renderToStaticMarkup(
          <I18nextProvider i18n={makeTestI18n()}>
            <WhatIfView componentId="root" title="Scenario" controls={[slider]} metrics={metrics} />
          </I18nextProvider>,
        );
        expect(/<input[^>]* disabled=""/.test(html)).toBe(last === grid.min);
        expect(html.includes('历史初值')).toBe(!aligned);
      }
    }
  });

  it('keeps old controls operable, marks only invalid formulas and recovers from division by zero', () => {
    const controls = [{ key: 'count', label: 'Count', min: 1, max: 12, step: 2, value: 4 }];
    const metrics = [
      { label: 'Invalid', expr: 'count +' },
      { label: 'Temporary', expr: '10 / (count - 5)' },
      { label: 'Delta', expr: 'round(-count / 2)', unit: 'pct' },
    ];
    const args = { components: [{ id: 'root', component: 'WhatIf', title: 'Scenario', controls, metrics }] };
    const [panel] = projectPanels([{ id: 17, seq: 1, arguments: args }], fullCatalog);
    expect(panel.invalid).toBe(false);
    const render = (count: number) => renderToStaticMarkup(
      <I18nextProvider i18n={makeTestI18n()}>
        <PanelViewContext.Provider value={new Map([['root', new Map<string, unknown>([['values', { count }]])]])}>
          <WhatIfView componentId="root" title="Scenario" controls={controls} metrics={metrics} />
        </PanelViewContext.Provider>
      </I18nextProvider>,
    );
    const base = render(4);
    expect(base).toContain('max="11"');
    expect(base).toContain('step="2"');
    expect(base).toContain('value="5"');
    expect(base).toContain('历史初值 4 已对齐到 5');
    expect(base).toContain('>-2%</output>');
    expect(base.match(/>—<\/output>/g)).toHaveLength(2);
    expect(base.split(assistantZh.a2ui.interactive.invalidFormula)).toHaveLength(2);
    const adjusted = render(7);
    expect(adjusted).toContain('>5</output>');
    expect(adjusted).toContain('>-3%</output>');
    expect(controls[0].value).toBe(4);
  });

  it('computes tones, steps, formatting, and live reactive outputs from slider state', () => {
    expect(computeWhatIfTone(50, 70, 85, false)).toBe('ok');
    expect(computeWhatIfTone(75, 70, 85, false)).toBe('warn');
    expect(computeWhatIfTone(90, 70, 85, false)).toBe('bad');
    expect(computeWhatIfTone(50, 30, 15, true)).toBe('ok');
    expect(computeWhatIfTone(25, 30, 15, true)).toBe('warn');
    expect(computeWhatIfTone(10, 30, 15, true)).toBe('bad');
    expect(computeWhatIfTone(null, 70, 85, false)).toBe('neutral');
    expect(defaultControlStep(0, 100)).toBe(1);
    expect(defaultControlStep(0, 1)).toBe(0.01);
    expect(formatWhatIfNumber(null, '%')).toBe('—');
    expect(formatWhatIfNumber(66.666, '%')).toBe('66.67%');

    const i18n = makeTestI18n();
    const baseline = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <WhatIfView {...props} />
      </I18nextProvider>,
    );
    expect(baseline).toContain('AI 示意推演');
    expect(baseline).toContain('50%'); // 800 / (4 * 4) = 50
    expect(baseline).toContain('data-whatif-tone="ok"');
    expect(baseline).toContain('type="range"');
    expect(baseline).toContain('仅按线性关系估算');

    // Simulating user moving slider to qps=1800, replicas=5 -> 1800 / 20 = 90% (bad) & 10% headroom (bad)
    const views = new Map([['sim', new Map<string, unknown>([['values', { qps: 1800, replicas: 5 }]])]]);
    const updated = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <PanelViewContext.Provider value={views}>
          <WhatIfView {...props} />
        </PanelViewContext.Provider>
      </I18nextProvider>,
    );
    expect(updated).toContain('90%');
    expect(updated).toContain('10%');
    expect(updated.match(/data-whatif-tone="bad"/g)).toHaveLength(2);
    expect(updated).not.toMatch(/disabled=""[^>]*>.*重置/);
  });

  it('tracks live WhatIf slider overrides with control & metric diff pairs and clears cleanly on reset', () => {
    const defaults = { qps: 800, replicas: 4 };
    const baselineSnap = buildWhatIfOverrideSnapshot({
      messageId: 10,
      stepId: 42,
      componentId: 'sim',
      title: spec.title,
      controls: spec.controls,
      metrics: spec.metrics,
      values: { qps: 800, replicas: 4 },
      defaults,
    });
    expect(baselineSnap.changed).toBe(false);
    expect(baselineSnap.summaryPairs).toEqual([]);

    // User drags replicas 4 -> 8: CPU drops 50% -> 25%, headroom rises 50% -> 75%
    const adjustedSnap = buildWhatIfOverrideSnapshot({
      messageId: 10,
      stepId: 42,
      componentId: 'sim',
      title: spec.title,
      controls: spec.controls,
      metrics: spec.metrics,
      values: { qps: 800, replicas: 8 },
      defaults,
    });
    expect(adjustedSnap.changed).toBe(true);
    expect(adjustedSnap.values).toEqual({ qps: 800, replicas: 8 });
    expect(adjustedSnap.defaults).toEqual(defaults);
    expect(adjustedSnap.summaryPairs).toEqual([
      { kind: 'control', label: '副本数', baselineDisplay: '4', currentDisplay: '8' },
      { kind: 'metric', label: '单副本 CPU', baselineDisplay: '50%', currentDisplay: '25%' },
      { kind: 'metric', label: '可用余量', baselineDisplay: '50%', currentDisplay: '75%' },
    ]);

    // Reset back to defaults clears changed & summaryPairs
    const resetSnap = buildWhatIfOverrideSnapshot({
      messageId: 10,
      stepId: 42,
      componentId: 'sim',
      title: spec.title,
      controls: spec.controls,
      metrics: spec.metrics,
      values: { ...defaults },
      defaults,
    });
    expect(resetSnap.changed).toBe(false);
    expect(resetSnap.summaryPairs).toEqual([]);
  });

  it('validates control bounds and safe expressions in surface.ts', () => {
    const ok = prepareSurface({ components: [{ id: 'root', component: 'WhatIf', ...spec }] }, fullCatalog);
    expect(ok).not.toBeNull();
    expect(ok!.partial).toBe(false);

    const badExpr = prepareSurface(
      {
        components: [
          {
            id: 'root',
            component: 'WhatIf',
            ...spec,
            metrics: [{ label: 'Bad', expr: 'eval(qps)' }],
          },
        ],
      },
      fullCatalog,
    );
    expect(badExpr).toBeNull();

    const undeclaredVar = prepareSurface(
      {
        components: [
          {
            id: 'root',
            component: 'WhatIf',
            ...spec,
            metrics: [{ label: 'Bad', expr: 'qps + ghost' }],
          },
        ],
      },
      fullCatalog,
    );
    expect(undeclaredVar).toBeNull();

    const outOfRange = prepareSurface(
      {
        components: [
          {
            id: 'root',
            component: 'WhatIf',
            ...spec,
            controls: [{ key: 'qps', label: 'QPS', min: 100, max: 200, value: 300 }],
          },
        ],
      },
      fullCatalog,
    );
    expect(outOfRange).toBeNull();
  });

  it('extracts readable uiText fallbacks for ViewSwitch, CompareCard, ActionBar, and WhatIf', () => {
    const text = uiText({
      components: [
        {
          id: 'sw',
          component: 'ViewSwitch',
          title: '视角',
          options: [
            { label: '汇总', value: 'sum', child: 'a' },
            { label: '明细', value: 'det', child: 'b' },
          ],
        },
        {
          id: 'cmp',
          component: 'CompareCard',
          title: '版本对比',
          leftLabel: '旧版',
          rightLabel: '新版',
          items: [{ label: '错误率', left: 1, right: 0.2, delta: '-0.8pp', unit: '%' }],
          summary: '整体改善',
        },
        {
          id: 'ab',
          component: 'ActionBar',
          title: '下一步',
          items: [{ label: '排查日志', detail: '按 traceId', action: { event: { name: 'logs' } } }],
        },
        { id: 'sim', component: 'WhatIf', ...props },
      ],
    });
    expect(text).toContain('视角：汇总 / 明细');
    expect(text).toContain('版本对比（旧版 → 新版）');
    expect(text).toContain('- 错误率: 1.00% → 0.20% (-0.8pp)');
    expect(text).toContain('- 排查日志：按 traceId');
    expect(text).toContain('- 单副本 CPU: 50%');
  });
});
