import { beforeEach, expect, it, vi } from 'vitest';

const calls: { path: string; body: unknown }[] = [];
vi.mock('../../lib/api', async importOriginal => ({
  ...(await importOriginal<typeof import('../../lib/api')>()),
  api: vi.fn(async (path: string, init?: { body?: unknown }) => {
    calls.push({ path, body: init?.body });
    return path === '/changes' ? { id: 7 } : { id: 31 };
  }),
}));

const { requestTerminal } = await import('./api');
const base = { device_id: 2, reason: 'nginx upgrade', minutes: 60, upload: false, download: false, root: true };

beforeEach(() => {
  calls.length = 0;
});

it('creates a new change first and links the request to it', async () => {
  const change = { title: 'nginx 1.24 to 1.26', component: 'nginx', from_version: '1.24.0', to_version: '1.26.1' };
  await requestTerminal({ ...base, change });
  expect(calls).toEqual([
    { path: '/changes', body: change },
    { path: '/terminal/requests', body: { ...base, change_id: 7 } },
  ]);
});

it('joins an open change by id', async () => {
  await requestTerminal({ ...base, change: 5 });
  expect(calls).toEqual([{ path: '/terminal/requests', body: { ...base, change_id: 5 } }]);
});

it('sends no change_id when not recording', async () => {
  await requestTerminal(base);
  expect(calls).toEqual([{ path: '/terminal/requests', body: base }]);
});
