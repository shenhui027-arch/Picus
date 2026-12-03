import { afterEach, expect, it, vi } from 'vitest';
import { fetchApmProfiles } from './apmApi';
import { normalizeFlameTree, profileScopeHint } from './FlamegraphPanel';

afterEach(() => vi.unstubAllGlobals());

it('uses the site default first and requests the full profile with a selected type and service identity', async () => {
  const type = 'memory:alloc_space:bytes:space:bytes';
  const fetchApi = vi.fn(async (_path: string) => Response.json({ profile_types: [type] }));
  vi.stubGlobal('fetch', fetchApi);
  const range = { start: 100, end: 200 };
  const service = { service: 'checkout', namespace: 'shop', environment: 'prod' };
  const initial = await fetchApmProfiles(service, range);
  await fetchApmProfiles({ ...service, environment: 'test' }, range, { profileType: initial.profile_types?.[0] });
  await fetchApmProfiles(service, range, { summary: true });
  await fetchApmProfiles({ ...service, service: 'payments' }, range);
  const [first, second, summary, nextService] = fetchApi.mock.calls.map(([path]) => new URL(path, 'http://localhost').searchParams);
  expect(Object.fromEntries(first)).toMatchObject({
    service: 'checkout', namespace: 'shop', environment: 'prod', start: '100', end: '200',
  });
  expect(first.has('profile_type')).toBe(false);
  expect(first.has('summary')).toBe(false);
  expect(second.get('profile_type')).toBe(type);
  expect(second.get('environment')).toBe('test');
  expect(summary.get('summary')).toBe('1');
  expect(nextService.get('service')).toBe('payments');
  expect(nextService.has('profile_type')).toBe(false);
});

it('only hints when a requested profile identity field was not applied', () => {
  const service = { service: 'checkout' };
  const namespaced = { ...service, namespace: 'shop' };
  const deployed = { ...service, environment: 'prod' };
  const fullIdentity = { ...namespaced, environment: 'prod' };
  expect(profileScopeHint('service', service)).toBeUndefined();
  expect(profileScopeHint('namespace', namespaced)).toBeUndefined();
  expect(profileScopeHint('environment', deployed)).toBeUndefined();
  expect(profileScopeHint('identity', fullIdentity)).toBeUndefined();
  expect(profileScopeHint('namespace', fullIdentity)).toBe('namespace');
  expect(profileScopeHint('environment', fullIdentity)).toBe('environment');
  expect(profileScopeHint('service', namespaced)).toBe('service');
});

it('renders stack frames from Pyroscope Connect JSON and Parca table reports', () => {
  const pyro = normalizeFlameTree({
    names: ['total', 'checkout'],
    levels: [{ values: ['0', '10', '0', '0'] }, { values: ['0', '10', '10', '1'] }],
    total: '10',
  });
  const parca = normalizeFlameTree({
    root: { cumulative: '10', children: [{ cumulative: '10', meta: { locationIndex: 1 } }] },
    locations: [{ lines: [{ functionIndex: 1 }] }],
    function: [{ nameStringIndex: 1 }],
    stringTable: ['', 'checkout'],
  });
  for (const root of [pyro, parca]) {
    expect(root?.total).toBe(10);
    expect(root?.children[0]).toMatchObject({ name: 'checkout', total: 10, self: 10 });
  }
});
