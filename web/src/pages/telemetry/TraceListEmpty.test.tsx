import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { beforeAll, expect, it } from 'vitest';
import i18n from '../../i18n';
import { TraceListEmpty } from './TraceListEmpty';

beforeAll(async () => {
  await i18n.changeLanguage('en');
  await i18n.loadNamespaces('telemetry');
});

const text = (props: { truncated?: boolean; nextCursor?: string; filtered?: boolean }) =>
  renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TraceListEmpty truncated={false} nextCursor="" filtered noServices={false} onNext={() => {}} onClearFilters={() => {}} onRefresh={() => {}} {...props} />
    </I18nextProvider>,
  ).replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ');

it('does not call a budget-cut empty page "no matching traces" and offers the earlier results', () => {
  const html = text({ truncated: true, nextCursor: 'page2' });
  expect(html).toContain('Nothing matched in the part checked so far');
  expect(html).toContain('Check earlier traces');
  expect(html).not.toContain('No traces match these filters');
});

it('says the range was not fully checked when the budget ran out without a cursor', () => {
  const html = text({ truncated: true });
  expect(html).toContain('was not fully checked');
  expect(html).not.toContain('Check earlier traces');
});

it('keeps the ordinary empty state when the search was complete', () => {
  expect(text({})).toContain('No traces match these filters');
});
