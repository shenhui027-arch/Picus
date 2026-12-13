import i18next from 'i18next';
import { expect, it } from 'vitest';
import en from '../../locales/en/incidents.json';
import { membershipEvidence, memberProgress, moveTarget } from './group';

it('keeps unresolved incidents visible after the primary recovers and never totals a partial list', () => {
  const members = [
    { id: 807, status: 'resolved', firing_count: 0 },
    { id: 806, status: 'closed', firing_count: 0 },
    { id: 808, status: 'acknowledged', firing_count: 0 },
    { id: 809, status: 'firing', firing_count: 1 },
  ] as const;
  expect(memberProgress(members, 4)).toEqual({
    firstActive: members[3],
    counts: { active: 2, resolved: 1, closed: 1 },
  });
  expect(memberProgress(members.slice(0, 2), 4)).toEqual({ firstActive: undefined, counts: null });
});

it('keeps firing alerts visible even after manual resolution and falls back to open work', () => {
  const open = { status: 'acknowledged', firing_count: 0 } as const;
  const resolved = { status: 'resolved', firing_count: 1 } as const;
  expect(memberProgress([open, resolved], 2)).toEqual({
    firstActive: resolved,
    counts: { active: 1, resolved: 1, closed: 0 },
  });
  expect(memberProgress([open], 2).firstActive).toBe(open);
});

it('distinguishes direct, manual, bridged and investigation links without filling in missing evidence', async () => {
  const i18n = i18next.createInstance();
  await i18n.init({ lng: 'en', resources: { en: { translation: en } } });
  const t = i18n.getFixedT('en');
  const member = { id: 808, source: 'auto', related_to: 822 } as const;
  expect(membershipEvidence({ ...member, source: 'manual', reasons: [{ code: 'manual' }] }, t))
    .toEqual({ text: en.group.reason.manual });
  expect(membershipEvidence({ ...member, reasons: [{ code: 'bridged', params: { via: 822 } }] }, t))
    .toEqual({ related: 822, text: t('group.reason.bridged', { id: 822 }) });
  expect(membershipEvidence({ ...member, related_to: null, reasons: [] }, t))
    .toEqual({ text: en.group.incomplete });
  const matched = membershipEvidence({ ...member, reasons: [{ code: 'calls', params: { path: ['a', 'b'] } }] }, t);
  expect(matched.related).toBe(822);
  expect(matched.evidence).toContain('a — b');
  expect(membershipEvidence({ ...member, reasons: [{ code: 'calls', params: { path: ['a', '', 'b'] } }] }, t).evidence)
    .toContain(en.group.pathMissing);
  const observed = membershipEvidence({ ...member, source: 'investigation', related_to: null, reasons: [
    { code: 'observed', params: { ref: 'E1' } }, { code: 'investigation', params: { report: 441 } },
  ] }, t);
  expect(observed.related).toBeUndefined();
  expect(observed.text).toContain('#441');
  expect(observed.text).toContain('E1');
});

it('only accepts a different, exact group number for a move', () => {
  expect(moveTarget(' #52 ', 49)).toBe(52);
  for (const value of ['#49', '049', '0', '1e3', '9007199254740993']) expect(moveTarget(value, 49)).toBe(0);
});
