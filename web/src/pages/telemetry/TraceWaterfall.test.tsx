import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { TraceWaterfall } from './TraceWaterfall';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

it('keeps rounded tick labels at their time offsets on the same scale as span bars', () => {
  const html = renderToStaticMarkup(
    <TooltipProvider>
      <TraceWaterfall
        spans={[{ span_id: '1', service: 'checkout', name: 'charge', start: 100.5, duration_ms: 1, status: 'ok' }]}
        startTime={100}
        totalDurationMs={2}
        operationHeader="Operation"
        formatSpanDuration={ms => `${Math.round(ms)} ms`}
        detailedTicks
      />
    </TooltipProvider>,
  );

  const axis = html.split('aria-hidden="true">')[1].split('</div>')[0];
  expect([...axis.matchAll(/style="left:([^"]+)">([^<]+)</g)].map(match => match.slice(1))).toEqual([
    ['0%', '0'],
    ['25%', '1 ms'],
    ['100%', '2 ms'],
  ]);
  expect(html).toContain('style="left:25%;width:50%"');
});

it('fades the spans a search missed and marks the match being looked at', () => {
  const html = renderToStaticMarkup(
    <TooltipProvider>
      <TraceWaterfall
        spans={[
          { span_id: 'a', service: 'checkout', name: 'POST /orders', start: 0, duration_ms: 10, status: 'ok' },
          { span_id: 'b', parent_id: 'a', service: 'redis', name: 'GET cart', start: 2, duration_ms: 3, status: 'ok' },
        ]}
        startTime={0}
        totalDurationMs={10}
        operationHeader="Operation"
        formatSpanDuration={ms => `${ms} ms`}
        matchIds={new Set(['b'])}
        activeMatchId="b"
      />
    </TooltipProvider>,
  );
  const rows = [...html.matchAll(/data-span-id="(\w)" class="([^"]+)"><div class="([^"]+)"/g)];
  expect(rows.map(([, id]) => id)).toEqual(['a', 'b']);
  expect(rows[0][2]).toContain('opacity-35');
  expect(rows[1][2]).not.toContain('opacity-35');
  expect(rows[1][3]).toContain('bg-accent-soft');
});
