import { expect, it, vi } from 'vitest';

vi.mock('../../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

const { logLabelPath } = await import('./logsApi');
const { logServiceSelector } = await import('./links');

it('probes identity labels only within the streams of the one service', () => {
  const path = logLabelPath('service_namespace', { start: 100, end: 400 }, logServiceSelector('service_name', 'check"out'));
  const params = new URL(path, 'http://x').searchParams;
  expect(params.get('label')).toBe('service_namespace');
  expect(params.get('query')).toBe('{service_name="check\\"out"}');
  expect(new URL(logLabelPath('service_namespace', { start: 100, end: 400 }), 'http://x').searchParams.has('query')).toBe(false);
});
