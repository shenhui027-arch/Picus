import { expect, it } from 'vitest';
import { impactChange } from './Impact';

it('compares the same entries and withholds an overall change for incomplete coverage', () => {
  const added = { grade: 'steady', later: 'single' } as const;
  const cleared = { grade: 'multiple', later: 'steady' } as const;
  const ongoing = { grade: 'single', later: 'multiple' } as const;
  expect(impactChange([added, cleared, ongoing], 3, false)).toEqual({
    direction: 'shifted', comparable: 3, before: 2, after: 2, added: 1, cleared: 1,
  });
  expect(impactChange([added, ongoing], 2, false).direction).toBe('expanded');
  expect(impactChange([cleared, ongoing], 2, false).direction).toBe('narrowed');
  expect(impactChange([ongoing], 1, false).direction).toBe('unchanged');
  expect(impactChange([cleared], 1, true).direction).toBe('unknown');
  expect(impactChange([cleared], 2, false).direction).toBe('unknown');
  expect(impactChange([added, { grade: 'multiple', later: 'failed' }, { grade: 'insufficient' }], 3, false))
    .toMatchObject({ direction: 'unknown', comparable: 1, before: 0, after: 1 });
});
