import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { TooltipProvider } from '../../../ui';
import { ChartView } from './ChartView';
import { BarList } from './figures';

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
