import { describe, expect, it, vi } from 'vitest';

// The translations are not what is under test, and loading them needs a browser.
vi.mock('../../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));
const api = vi.fn();
vi.mock('../../lib/api', () => ({ api: (...args: unknown[]) => api(...args) }));

const { deviceSelector, panelsQuery } = await import('./metricsApi');

const coverage = {
  objects: [{ object: 'host' as const, status: 'available' as const }],
  hosts: [
    { device_id: 1, device: 'web-1', state: 'bound' as const, schema: 'otel_hostmetrics', label: 'host_name', value: 'web-1' },
    { device_id: 2, device: 'db', state: 'unknown' as const },
  ],
};

describe('host panels follow the dialect the device was found in', () => {
  it('carries the binding schema with the selector', () => {
    expect(deviceSelector(coverage, 1, 'host')).toEqual({ sel: 'host_name="web-1"', schema: 'otel_hostmetrics' });
    expect(deviceSelector(coverage, 2, 'host')).toEqual({ unshown: 'unknown' });
  });

  it('asks for that dialect only when there is one', async () => {
    api.mockResolvedValue({});
    await panelsQuery('host', 'otel_hostmetrics').queryFn();
    await panelsQuery('host').queryFn();
    expect(api.mock.calls.map(call => call[0])).toEqual([
      '/telemetry/metrics/panels?object=host&schema=otel_hostmetrics',
      '/telemetry/metrics/panels?object=host',
    ]);
    expect(panelsQuery('host').queryKey).toEqual(['telemetry', 'metrics', 'panels', 'host']);
    expect(panelsQuery('host', 'otel_hostmetrics').queryKey).toEqual(['telemetry', 'metrics', 'panels', 'host', 'otel_hostmetrics']);
  });
});
