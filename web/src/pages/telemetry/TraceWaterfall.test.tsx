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
