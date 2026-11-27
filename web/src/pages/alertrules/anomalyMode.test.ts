import { describe, expect, it } from 'vitest';
import { buildAnomalyModeValue } from './api';

describe('anomaly rule mode payload', () => {
  it('writes {name, mode} over the existing console overrides', () => {
    expect(buildAnomalyModeValue('service_entry_latency_p99', 'shadow', { name: 'service_entry_latency_p99', enabled: false }))
      .toEqual({ name: 'service_entry_latency_p99', enabled: false, mode: 'shadow' });
  });

  it('starts a console layer when there is none', () => {
    expect(buildAnomalyModeValue('host_load_per_core', 'active', null)).toEqual({ name: 'host_load_per_core', mode: 'active' });
  });
});
