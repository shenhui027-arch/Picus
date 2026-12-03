import { expect, it, vi } from 'vitest';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));
const api = vi.fn();
vi.mock('../../lib/api', async importOriginal => ({ ...await importOriginal<object>(), api: (...args: unknown[]) => api(...args) }));

const { previewReset, resetSource, sourcePath } = await import('./api');

it('previews the unbinding, then saves naming the confirmed set', () => {
  expect(sourcePath('grafana', { dryRun: true })).toBe('/datasources/grafana?dry_run=1');
  expect(new URL(sourcePath('grafana', { confirmed: ['loki:1', 'prometheus:2'] }), 'http://x').searchParams.get('confirm_unbind')).toBe('loki:1,prometheus:2');
  // Nothing to unbind is still a confirmation: a binding that appears meanwhile is refused rather than dropped unseen.
  expect(sourcePath('grafana', { confirmed: [] })).toBe('/datasources/grafana?confirm_unbind=');
  expect(sourcePath('loki')).toBe('/datasources/loki');
});

it('resets Grafana the same way: preview on DELETE, then name the confirmed set', async () => {
  api.mockResolvedValue({ items: [], total: 0 });
  await previewReset('grafana');
  expect(api).toHaveBeenLastCalledWith('/datasources/grafana?dry_run=1', { method: 'DELETE' });
  await resetSource({ kind: 'grafana', confirmed: [] });
  expect(api).toHaveBeenLastCalledWith('/datasources/grafana?confirm_unbind=', { method: 'DELETE' });
  await resetSource({ kind: 'loki' });
  expect(api).toHaveBeenLastCalledWith('/datasources/loki', { method: 'DELETE' });
});
