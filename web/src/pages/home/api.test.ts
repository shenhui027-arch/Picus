import { describe, expect, it } from 'vitest';
import { idleSplit, todoBreakdown } from './api';

describe('idleSplit', () => {
  it('keeps the whole count idle when every idle service has samples', () => {
    expect(idleSplit({ idle: 4 })).toEqual({ idle: 4, trafficUnknown: 0 });
    expect(idleSplit({ idle: 4, traffic_unknown: 0 })).toEqual({ idle: 4, trafficUnknown: 0 });
  });

  it('takes the services without samples out of the idle count', () => {
    expect(idleSplit({ idle: 4, traffic_unknown: 3 })).toEqual({ idle: 1, trafficUnknown: 3 });
    expect(idleSplit({ idle: 2, traffic_unknown: 2 })).toEqual({ idle: 0, trafficUnknown: 2 });
  });

  it('never reports more unknown than idle', () => {
    expect(idleSplit({ idle: 1, traffic_unknown: 5 })).toEqual({ idle: 1 - 1, trafficUnknown: 1 });
    expect(idleSplit({ idle: 3, traffic_unknown: -2 })).toEqual({ idle: 3, trafficUnknown: 0 });
  });
});

it('includes every actionable category in panel order without request notifications', () => {
  const breakdown = todoBreakdown([
    { name: 'inspections', state: 'ok', total: 1 },
    { name: 'requests', state: 'ok', total: 9 },
    { name: 'terminal', state: 'ok', total: 2 },
    { name: 'incidents', state: 'ok', total: 17 },
    { name: 'approvals', state: 'ok', total: 0 },
  ]);
  expect(breakdown.map(({ name, total }) => [name, total])).toEqual([
    ['incidents', 17], ['terminal', 2], ['inspections', 1],
  ]);
});
