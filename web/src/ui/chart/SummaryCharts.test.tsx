import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import ui from '../../locales/en/ui.json';
import { TooltipProvider } from '../Tooltip';
import { HorizontalBarChart, InteractiveChartFrame, TrendComboChart } from './SummaryCharts';

async function withUi(node: React.ReactNode) {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { ui } } });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider>{node}</TooltipProvider>
    </I18nextProvider>,
  );
}

it('renders empty state honestly when trend dates are empty', async () => {
  const html = await withUi(
    <TrendComboChart sourceKey="empty" dates={[]} series={[]} ariaLabel="Empty trend" />,
  );
  expect(html).toContain('No data');
});

it('renders chart frame with table toggle and preserves chart view by default', async () => {
  const html = await withUi(
    <InteractiveChartFrame title="Trend" table={<table><tbody><tr><td>42</td></tr></tbody></table>}>
      <div data-chart-canvas="">canvas</div>
    </InteractiveChartFrame>,
  );
  expect(html).toContain('data-chart-canvas');
  expect(html).toContain('aria-label="Switch chart and data table"');
  expect(html).toContain('aria-pressed="false"');
});

it('renders horizontal bar empty text and populated toolbar', async () => {
  const emptyHtml = await withUi(
    <HorizontalBarChart sourceKey="h-empty" items={[]} ariaLabel="Services" emptyText="None yet" />,
  );
  expect(emptyHtml).toContain('None yet');

  const populatedHtml = await withUi(
    <HorizontalBarChart
      sourceKey="h-ok"
      items={[{ key: 'api', label: 'api', value: 12 }]}
      ariaLabel="Services"
      unit="docs"
    />,
  );
  expect(populatedHtml).toContain('aria-label="Switch chart and data table"');
  expect(populatedHtml).toContain('aria-label="Services"');
});
