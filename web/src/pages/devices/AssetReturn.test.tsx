import { expect, it } from 'vitest';
import { assetReturnState } from './AssetReturn';

it('keeps asset filters and time without copying snapshot tokens or arbitrary return addresses', () => {
  expect(assetReturnState('/services/8', '?range=21600&page=3&snapshot=private&redirect=other&tab=logs'))
    .toEqual({ assetFrom: '/services/8?range=21600&page=3&tab=logs' });
  expect(assetReturnState('/services', '?tab=ignored&q=demo')).toEqual({ assetFrom: '/services?q=demo' });
  for (const path of ['//external.invalid', '/services/../admin', '/devices/hosts/0', '/services/9007199254740992']) {
    expect(assetReturnState(path, '')).toBeUndefined();
  }
});
