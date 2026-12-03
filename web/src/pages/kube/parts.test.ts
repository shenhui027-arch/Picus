import { expect, it } from 'vitest';
import { conditionTone } from './parts';

it.each([
  ['Ready', 'True', 'ok'],
  ['Ready', 'False', 'bad'],
  ['Ready', 'Unknown', 'warn'],
  ['DiskPressure', 'True', 'warn'],
  ['MemoryPressure', 'True', 'warn'],
  ['PIDPressure', 'True', 'warn'],
  ['NetworkUnavailable', 'True', 'bad'],
  ['DiskPressure', 'False', 'ok'],
  ['MemoryPressure', 'False', 'ok'],
  ['PIDPressure', 'False', 'ok'],
  ['NetworkUnavailable', 'False', 'ok'],
  ['CustomCondition', 'True', 'neutral'],
])('renders %s=%s with tone %s', (type, status, tone) => {
  expect(conditionTone({ type, status })).toBe(tone);
});
