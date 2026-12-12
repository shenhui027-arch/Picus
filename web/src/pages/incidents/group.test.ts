import { expect, it } from 'vitest';
import { memberProgress } from './group';

it('keeps unresolved incidents visible after the primary recovers and never totals a partial list', () => {
  const members = [
    { id: 807, status: 'resolved' },
    { id: 806, status: 'closed' },
    { id: 808, status: 'acknowledged' },
    { id: 809, status: 'firing' },
  ] as const;
  expect(memberProgress(members, 4)).toEqual({
    firstActive: members[2],
    counts: { active: 2, resolved: 1, closed: 1 },
  });
  expect(memberProgress(members.slice(0, 2), 4)).toEqual({ firstActive: undefined, counts: null });
});
