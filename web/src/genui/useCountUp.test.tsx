import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it } from 'vitest';
import { TooltipProvider } from '../ui';
import { A2uiReplyContext } from './context';
import { CalloutView, ReadingGroup, SummaryView } from './layout';
import { StatView } from './ScalarViews';
import { TableView } from './TableView';
import { formatCountedReading, parseCountableReading, useCountUp } from './useCountUp';

function CountProbe({ value, enabled }: { value: number | undefined; enabled: boolean }) {
  const shown = useCountUp(value, enabled, 280);
  return <span>{shown === undefined ? 'none' : shown}</span>;
}

describe('useCountUp', () => {
  it('returns exact target immediately on SSR and when disabled or undefined', () => {
    expect(renderToStaticMarkup(<CountProbe value={42.75} enabled={true} />)).toBe('<span>42.75</span>');
    expect(renderToStaticMarkup(<CountProbe value={1234} enabled={false} />)).toBe('<span>1234</span>');
    expect(renderToStaticMarkup(<CountProbe value={undefined} enabled={true} />)).toBe('<span>none</span>');
  });

  it('parses and formats countable readings while preserving sign, grouping and decimal precision', () => {
    const grouped = parseCountableReading('1,234.50');
    expect(grouped).toEqual({ value: 1234.5, plusSign: false, decimals: 2, grouped: true });
    expect(formatCountedReading(1000, grouped!)).toBe('1,000.00');

    const signed = parseCountableReading('+12.3');
    expect(signed).toEqual({ value: 12.3, plusSign: true, decimals: 1, grouped: false });
    expect(formatCountedReading(6.15, signed!)).toBe('+6.2');

    expect(parseCountableReading('—')).toBeNull();
    expect(parseCountableReading('healthy')).toBeNull();
    expect(parseCountableReading('12ms')).toBeNull();
  });
});

describe('Phase 1B visual polish primitives', () => {
  it('renders StatView tone accent, Hero SummaryView with warn/bad pulse dot, and CalloutView accent rail', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { assistant: { a2ui: { details: 'Show details ({{count}})' } } } } });
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <A2uiReplyContext.Provider value={{ streamed: true }}>
            <SummaryView title="Checkout latency spike" status="Degraded" tone="bad" text="Elevated P99 on payment gateway"
              kids={<StatView componentId="s1" label="P99 Latency" value="482.5" unit="ms" tone="bad" />} />
            <CalloutView tone="warn" title="Retry storm" text="Upstream retries exceeded budget" />
            <ReadingGroup
              group={{ main: 0, more: [{ index: 1, rows: 5, duplicate: false }] }}
              kids={[<div key="a">Primary</div>, <div key="b">Hidden detail</div>]}
              ids={['main', 'extra']}
              shared={false}
            />
          </A2uiReplyContext.Provider>
        </TooltipProvider>
      </I18nextProvider>,
    );
    expect(html).toContain('picus-a2ui-card--hero');
    expect(html).toContain('home-pulse');
    expect(html).toContain('482.5');
    expect(html).toContain('Retry storm');
    expect(html).toContain('chat-fold');
    expect(html).toContain('data-open="false"');
    expect(html).toContain('aria-expanded="false"');
    expect(html).not.toContain('Hidden detail');
  });

  it('renders semantic status pills for clear status cells in TableView while preserving cell text', async () => {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { assistant: { a2ui: { table: { all: 'All ({{count}})' } } } } } });
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <TableView
            componentId="t1"
            title="Service health"
            columns={['Service', 'Status', 'Latency']}
            rows={[
              ['gateway', 'healthy', '12ms'],
              ['billing', 'degraded', '420ms'],
              ['payments', 'down', '—'],
            ]}
          />
        </TooltipProvider>
      </I18nextProvider>,
    );
    expect(html).toContain('picus-a2ui-card--elevated');
    expect(html).toContain('bg-ok-soft text-ok');
    expect(html).toContain('bg-warn-soft text-warn');
    expect(html).toContain('bg-bad-soft text-bad-text');
    expect(html).toContain('>healthy<');
    expect(html).toContain('>degraded<');
    expect(html).toContain('>down<');
  });
});
