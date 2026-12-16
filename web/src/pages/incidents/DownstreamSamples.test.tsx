import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it } from 'vitest';
import type { ApmCoverage } from '../telemetry/apmApi';
import { DownstreamSamples } from './DownstreamSamples';
import { formatDuration } from '../telemetry/common';

async function render(paths: ApmCoverage['paths']) {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: {}, fallbackLng: false });
  const data: ApmCoverage = {
    window: [1, 301], traces_found: 1, traces_inspected: 1, search_limit_reached: false,
    traces_unavailable: 0, partial_traces: 0, instrumentation: [], sampling: 'unknown',
    downstream: [{ service: 'legacy', traces: 1, connection_type: '' }], downstream_truncated: false,
    paths, paths_incomplete: true,
  };
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><MemoryRouter><DownstreamSamples data={data} /></MemoryRouter></I18nextProvider>,
  );
}

it('keeps observed scope changes and inferred targets tied to their own trace', async () => {
  const entry = { service: 'checkout', environment: 'prod', namespace: 'shop' };
  const html = await render([
    { trace_id: 'abcdef0123456789', hops: [entry, { ...entry, environment: 'qa', failed: true }] },
    { trace_id: 'abcdef0123456790', hops: [entry, { service: 'orders' }], inferred: true },
  ]);
  expect(html).toMatch(/prod.*failedSpan.*qa.*observed.*trace=abcdef0123456789/);
  expect(html).toMatch(/orders.*inferred.*trace=abcdef0123456790/);
  expect(html).toContain('pathLimited');
  expect(html).toContain('pathCaution');
  expect(html).not.toContain('legacy');
  expect(html).not.toContain('scopeMissing');
});

it('does not invent a path from a flat downstream list', async () => {
  for (const paths of [undefined, []]) {
    const html = await render(paths);
    expect(html).toContain('insufficient');
    expect(html).not.toContain('legacy');
    expect(html).not.toContain('trace=');
  }
});

it('distinguishes simultaneous, missing and conflicting start times and only labels observed dependencies', async () => {
  const entry = { service: 'checkout', environment: 'prod', namespace: 'shop' };
  const html = await render([
    { trace_id: 'abcdef0123456789', hops: [entry, { ...entry, service: 'cart', start_offset_ms: 0 },
      { ...entry, service: 'orders', shared_callers: 2, start_offset_ms: 12 }] },
    { trace_id: 'abcdef0123456790', hops: [entry, { service: 'bank' },
      { ...entry, service: 'inventory', clock_conflict: true }] },
    { trace_id: 'abcdef0123456791', hops: [entry, { service: 'peer' }], inferred: true },
  ]);
  expect(html).toContain('scopeMissing');
  expect(html).toContain('+' + formatDuration(0));
  expect(html).toContain('+' + formatDuration(12));
  expect(html).toMatch(/orders.*sharedDependency.*bank.*timeMissing.*inventory.*clockConflict.*peer/);
  expect(html.match(/timeMissing/g)).toHaveLength(1);
  expect(html.match(/sharedDependency/g)).toHaveLength(1);
});
