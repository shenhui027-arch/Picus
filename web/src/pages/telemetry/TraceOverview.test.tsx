import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { TraceOverview } from './TraceOverview';
import type { TraceSummary } from './tracesApi';

// Without resources the translator answers with the key, which is what the assertions read.
vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

function traces(count: number, slowestMs: number, failed = 0): TraceSummary[] {
  return Array.from({ length: count }, (_, i) => ({
    trace_id: i.toString(16).padStart(32, '0'),
    root_service: 'web',
    root_name: 'GET /orders',
    start: 1_790_000_000_000 + i * 1000,
    duration_ms: i === 0 ? slowestMs : 20,
    span_count: 3,
    error_count: i < failed ? 1 : 0,
    services: ['web'],
  }));
}

function render(items: TraceSummary[], truncated: boolean, dimmed = false) {
  return renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <TooltipProvider>
        <TraceOverview traces={items} truncated={truncated} dimmed={dimmed} onSelect={() => {}} />
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

it('disables scatter gestures and focus while the previous search is shown as a placeholder', () => {
  const items = traces(3, 500);
  expect(render(items, false, true)).toContain('inert=""');
  expect(render(items, false)).not.toContain('inert=""');
});

it('says the figures describe the returned sample when the search was cut off', () => {
  // The range also holds an 8 s failed trace that was not returned: nothing here may read as
  // "no failures, 150 ms at worst" for the whole range.
  const html = render(traces(50, 150), true);
  expect(html).toContain('traces.overview.sampleOnly');
  expect(html).toContain('traces.overview.slowestInSample');
  expect(html).not.toContain('traces.overview.slowest ');
  expect(html).not.toContain('traces.overview.traces');
});

it('counts failures as failures in the sample when the search was cut off', () => {
  const html = render(traces(50, 150, 2), true);
  expect(html).toContain('traces.overview.failedInSample');
  expect(html).not.toContain('traces.overview.failed<');
});

it('makes no such note for a complete result', () => {
  const html = render(traces(12, 150, 1), false);
  expect(html).not.toContain('sampleOnly');
  expect(html).not.toContain('InSample');
  expect(html).toContain('traces.overview.traces');
  expect(html).toContain('traces.overview.slowest');
  expect(html).toContain('traces.overview.failed');
});
