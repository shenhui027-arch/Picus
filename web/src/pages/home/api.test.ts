import { describe, expect, it } from 'vitest';
import { idleSplit } from './api';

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
