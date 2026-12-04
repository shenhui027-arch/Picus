import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { TraceFlameGraph } from './TraceFlameGraph';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

it('lays each call under its caller with its width the share of the trace', () => {
  const html = renderToStaticMarkup(
    <TraceFlameGraph
      spans={[
        { span_id: 'b', parent_id: 'a', service: 'cart', name: 'GET cart', start: 125, duration_ms: 50, status: 'error' },
        { span_id: 'a', service: 'checkout', name: 'POST /orders', start: 100, duration_ms: 100, status: 'ok' },
      ]}
      startTime={100}
      totalDurationMs={100}
      serviceColorMap={new Map([['checkout', 'bg-series-1']])}
      selfTimes={new Map()}
      formatSpanDuration={ms => `${ms} ms`}
      onSelectSpan={() => {}}
    />,
  );

  const bars = [...html.matchAll(/aria-level="(\d)"[^>]*aria-label="([^"]+)"[^>]*class="([^"]+)"[^>]*style="([^"]+)"/g)];
  expect(bars.map(([, level, label]) => [level, label])).toEqual([
    ['1', 'checkout · POST /orders · 100 ms'],
    ['2', 'cart · GET cart · 50 ms'],
  ]);
  expect(bars[0][4]).toContain('top:1px');
  expect(bars[1][4]).toContain('top:23px;height:20px;left:25%;width:max(50%, 1px)');
  expect(bars[1][3]).toContain('ring-bad');
  expect(html).not.toContain('role="tooltip"');
});
