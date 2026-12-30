import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { TooltipProvider } from '../../ui';
import { FailureContext, readSnapshot, SnapshotSlot } from '../../genui/evidence';
import { uiArgs } from '../../genui/format';
import { ChartView } from './ChartView';
import { sampleRange, sampleTimes, selectedSpans } from '../../ui/chart/sampleRange';
import { SourceContext, useSource } from '../../genui/source';
import { BarList, Sparkline } from '../../genui/figures';
import { buildLineOrAreaOption } from '../../ui/chart/buildLineOption';
import { reportChartTheme } from '../../ui/chart/reportChartTheme';

it('selects only observed timestamps from the original component, including reverse drags', () => {
  const times = sampleTimes({
    start: 0, end: 4, source: 'test', query: 'demo',
    items: [
      { labels: {}, points: [[0, 1], [1000, null], [2000, 0]] },
      { labels: {}, points: [[0, 2], [3000, 1]] },
    ],
  });
  expect(times).toEqual([0, 2000, 3000]);
  expect(sampleRange(times, 3100, 1500)).toEqual([2000, 3000]);
  expect(sampleRange(times, 200, 1700)).toBeUndefined();
  expect(sampleRange(times, 2400, 2400)).toEqual([2000, 2000]);
  expect(selectedSpans(times, new Set([0, 1000, 3000]))).toEqual([[0, 0], [3000, 3000]]);
  function Probe() {
    const source = useSource('_picus_0');
    return source ? <span>{source.step_id}/{source.component_id}</span> : null;
  }
  expect(renderToStaticMarkup(<Probe />)).toBe('');
  expect(renderToStaticMarkup(
    <SourceContext.Provider value={{ stepId: 73, originals: new Map([['_picus_0', 'errors-plot']]) }}>
      <Probe />
    </SourceContext.Provider>,
  )).toBe('<span>73/errors-plot</span>');
});

it('renders a donut immediately and keeps the smallest category distinct in the legend', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, reports: {} } } });
  const items = [
    { label: 'ok', value: 559 }, { label: 'degraded', value: 137 }, { label: 'down', value: 69 },
    { label: 'idle', value: 127 }, { label: 'traffic_unknown', value: 108 },
  ];
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><ChartView kind="donut" items={items} /></TooltipProvider>
    </I18nextProvider>,
  );
  expect(html.match(/stroke-dasharray=/g)).toHaveLength(items.length);
  const rows = [...html.matchAll(/<li\b[^>]*>(.*?)<\/li>/g)].map(([, row]) => row.replace(/<[^>]+>/g, ' ').trim().split(/\s+/));
  expect(rows).toHaveLength(items.length);
  expect(html.match(/<li[^>]*tabindex="0"/gi)).toHaveLength(items.length);
  expect(rows).toContainEqual(['down', '69', '6.90%']);
});

it('keeps close readings distinct in the ranking without printing the source beside the label', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const items = [{ label: 'cart', value: 31.91 }, { label: 'checkout', value: 31.99, hint: '[E4]' }];
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><BarList items={items} unit="%" /></TooltipProvider>
    </I18nextProvider>,
  );
  const rows = [...html.matchAll(/<li\b[^>]*>(.*?)<\/li>/g)].map(([, row]) => row.replace(/<[^>]+>/g, ''));
  expect(rows).toEqual([`checkout${(31.99).toLocaleString()}%`, `cart${(31.91).toLocaleString()}%`]);
});

it('preserves sample times and gaps in snapshot sparklines', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const draw = (sampling?: 'irregular') => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <Sparkline query="up" unit="pct" evidence={{
        query: 'up', source: 'test', start: 0, end: 900,
        items: [{ sampling, labels: {}, points: [[90000, 2], [180000, 3], [270000, null], [630000, 1], [900000, 0.001]] }],
      }} />
    </I18nextProvider>,
  );
  const html = draw();
  // A gap in a legacy snapshot isn't evidence of a steady series. The isolated
  // readings still render at the original timestamps as individual dots.
  expect(html).toMatch(/d="M12\.0,[\d.]+L24\.0,[\d.]+M84\.0,[\d.]+l0,0M120\.0,[\d.]+l0,0"/);
  // Irregular observations break only at the explicitly absent sample.
  expect(draw('irregular')).toMatch(/d="M12\.0,[\d.]+L24\.0,[\d.]+M84\.0,[\d.]+L120\.0,[\d.]+"/);
  expect(html.replace(/<[^>]+>/g, '')).toContain('0.00%');
});

it('uses a 100 percent scale for aliases and rounds displayed readings to two decimal places', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><BarList items={[{ label: 'a', value: 42 }, { label: 'b', value: 0.001 }]} unit="percent" /></TooltipProvider>
    </I18nextProvider>,
  );
  expect(html).toContain('width:42%');
  expect(html.replace(/<[^>]+>/g, '')).toContain('0.00%');
});

it('keeps a trailing gap without presenting the previous reading as current', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <Sparkline query="up" unit="ratio" evidence={{
        query: 'up', source: 'test', start: 0, end: 900,
        items: [{ labels: {}, points: [[0, 0.1], [450000, 0.2], [900000, null]] }],
      }} />
    </I18nextProvider>,
  );
  expect(html).toContain('L60.0,');
  expect(html).toMatch(/aria-valuetext="[^"]+ · —"/);
  expect(html.replace(/<[^>]+>/g, '')).toContain('—');
  expect(html.replace(/<[^>]+>/g, '')).not.toContain('%');
});

it('displays ratios as percentages while retaining the raw ranking scale', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><BarList items={[{ label: 'api', value: 0.25 }]} unit="ratio" max={0.5} /></TooltipProvider>
      <Sparkline values={[0.25, 0.25]} unit="ratio" />
    </I18nextProvider>,
  );
  expect(html).toContain('width:50%');
  expect(html.replace(/<[^>]+>/g, '').match(/25\.00%/g)).toHaveLength(2);
});

it('does not label a small positive donut share as zero or the rest as 100%', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, reports: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><ChartView kind="donut" items={[{ label: 'ok', value: 9999 }, { label: 'down', value: 1 }]} /></TooltipProvider>
    </I18nextProvider>,
  );
  const arcs = [...html.matchAll(/stroke-dasharray="([\d.]+) /g)];
  expect(arcs).toHaveLength(2);
  expect(Number(arcs[1][1])).toBeGreaterThan(0);
  expect(html).toContain('0.01%');
  expect(html).toContain('99.99%');
});

it('exposes the same two-decimal sample and ordinal to keyboard readers', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <Sparkline label="CPU" values={[0.1, 0.29012345]} unit="ratio" />
    </I18nextProvider>,
  );
  expect(html).toContain('aria-valuetext="#2 · 29.01%"');
  expect(html).toContain('aria-label="CPU"');
});

it('isolates a failed, renamed chart instead of selecting or displaying a conflicting payload', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const args = uiArgs({ components: [{ id: 'a-b', query: 'up' }], presentation: {
    version: 1, failures: { 'a-b': 'unit_conflict' }, snapshots: { 'a-b': {
      source: 'test', start: 0, end: 3600, query: 'up', items: [{ labels: {}, points: [[1000, 1]] }],
    } },
  } })!;
  expect(readSnapshot(args, args.components[0])).toBeUndefined();
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <SourceContext.Provider value={{ stepId: 1, originals: new Map([['_picus_0', 'a-b']]) }}>
        <FailureContext.Provider value={args.presentation?.failures}>
          <SnapshotSlot id="_picus_0"><button>stale</button></SnapshotSlot>
          <SnapshotSlot id="other">healthy</SnapshotSlot>
        </FailureContext.Provider>
      </SourceContext.Provider>
    </I18nextProvider>,
  );
  expect(html).toContain('unit_conflict');
  expect(html).not.toContain('stale');
  expect(html).toContain('healthy');
});

it('applies a delicate vertical gradient wash to interactive single/dual line charts without altering static exports', () => {
  const start = 1763956800000;
  const data = {
    kind: 'line' as const,
    unit: 'ms',
    series: [{
      label: 'p99',
      points: [
        [start, 20],
        [start + 60_000, 25],
        [start + 120_000, 90],
        [start + 180_000, 22],
      ] as [number, number][],
    }],
  };
  const opts = { compact: true, resolveSliceLabel: () => '' };
  const interactive = buildLineOrAreaOption(data, false, reportChartTheme('screen-dark'), opts);
  const s0 = (interactive?.option.series as Record<string, unknown>[])[0];
  expect(s0.areaStyle).toMatchObject({
    color: {
      type: 'linear',
      x: 0,
      y: 0,
      x2: 0,
      y2: 1,
      colorStops: [
        { offset: 0, color: expect.stringContaining('0.18') },
        { offset: 1, color: expect.stringContaining('0)') },
      ],
    },
  });
  expect(s0.markPoint).toMatchObject({ symbolSize: 7, itemStyle: { borderWidth: 2 } });

  const staticExport = buildLineOrAreaOption(data, false, reportChartTheme('print-a4'), { ...opts, mode: 'print-a4' });
  const staticSeries = (staticExport?.option.series as Record<string, unknown>[])[0];
  expect(staticSeries.areaStyle).toBeUndefined();
});
