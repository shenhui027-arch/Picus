import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { TooltipProvider } from '../../../ui';
import { ChartView } from './ChartView';
import { BarList, Sparkline } from './figures';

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
  expect(rows).toContainEqual(['down', '69', '6.9%']);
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
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <Sparkline query="up" unit="pct" evidence={{
        query: 'up', source: 'test', start: 0, end: 900,
        items: [{ labels: {}, points: [[90000, 2], [180000, 3], [270000, null], [630000, 1], [900000, 0.001]] }],
      }} />
    </I18nextProvider>,
  );
  expect(html).toMatch(/d="M12\.0,[\d.]+L24\.0,[\d.]+M84\.0,[\d.]+L120\.0,[\d.]+"/);
  expect(html.replace(/<[^>]+>/g, '')).toContain((0.001).toLocaleString() + '%');
});

it('uses a 100 percent scale for aliases and never rounds small non-zero readings to zero', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><BarList items={[{ label: 'a', value: 42 }, { label: 'b', value: 0.001 }]} unit="percent" /></TooltipProvider>
    </I18nextProvider>,
  );
  expect(html).toContain('width:42%');
  expect(html.replace(/<[^>]+>/g, '')).toContain((0.001).toLocaleString() + '%');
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
  expect(html.replace(/<[^>]+>/g, '').match(/25%/g)).toHaveLength(2);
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
  expect(html).toContain('&lt;0.1%');
  expect(html).toContain('&gt;99.9%');
});

it('exposes the precise sample and ordinal to keyboard readers without rounding to the headline', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <Sparkline label="CPU" values={[0.1, 0.29012345]} unit="ratio" />
    </I18nextProvider>,
  );
  expect(html).toContain('aria-valuetext="#2 · 29.012345%"');
  expect(html).toContain('aria-label="CPU"');
});
