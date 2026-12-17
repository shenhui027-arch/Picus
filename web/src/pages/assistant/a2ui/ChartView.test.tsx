import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { TooltipProvider } from '../../../ui';
import { ChartView } from './ChartView';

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
