import { expect, it } from 'vitest';
import { statusLabelKey } from './labels';

it('reads an idle node without recent samples as traffic unknown', () => {
  expect(statusLabelKey({ status: 'idle', reason: { code: 'traffic_unknown' } })).toBe('reason.traffic_unknown');
  expect(statusLabelKey({ status: 'idle', reason: { code: 'no_traffic' } })).toBe('status.idle');
  expect(statusLabelKey({ status: 'idle', reason: null })).toBe('status.idle');
  expect(statusLabelKey({ status: 'bad', reason: { code: 'traffic_unknown' } })).toBe('status.bad');
});
