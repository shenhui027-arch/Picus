import { expect, it } from 'vitest';
import type { Postmortem } from './api';
import { createDraft, isDirty, isOutdated, keepChanges, saveBody, syncDraft } from './draft';

it('saves completion evidence only on completed follow-ups, including when status is toggled before saving', () => {
  const draft = createDraft({
    version: 7, action_items: [{ text: 'Add alert', owner: 'Pat', status: 'done', evidence: 'Ticket 73' }],
  } as Postmortem);
  const item = draft.form.action_items[0];
  expect(isDirty(draft)).toBe(false);
  item.evidence = '  Drill passed  ';
  expect(isDirty(draft)).toBe(true);
  expect(saveBody(draft).action_items[0].evidence).toBe('Drill passed');
  item.status = 'open';
  expect(saveBody(draft).action_items[0]).not.toHaveProperty('evidence');
  item.status = 'done';
  expect(saveBody(draft).action_items[0].evidence).toBe('Drill passed');
});

it('keeps a lessons-only edit on its original version until the newer root cause has been reviewed', () => {
  const initial: Postmortem = {
    id: 1, incident_id: 2, episode_id: null, status: 'draft', version: 1,
    summary: '', services: [], timeline: [], root_cause: 'Initial cause', lessons: '', action_items: [], ai_fields: [],
    created_by_name: 'Alice', created_at: '2026-12-03T00:00:00Z',
    updated_by_name: 'Alice', updated_at: '2026-12-03T00:00:00Z', confirmed_by_name: '', confirmed_at: null,
  };
  const start = createDraft(initial);
  const bob = { ...start, form: { ...start.form, lessons: 'Check configuration before deployment' } };
  const latest = { ...initial, version: 2, root_cause: 'Configuration was changed' };

  // If Bob tries to save before hearing back from the server, its optimistic lock rejects version 1.
  expect(saveBody(bob)).toMatchObject({ version: 1, root_cause: 'Initial cause' });
  const refreshed = syncDraft(bob, latest);
  expect(isOutdated(refreshed, latest)).toBe(true);
  expect(refreshed.form.lessons).toBe(bob.form.lessons);
  expect(saveBody(refreshed).version).toBe(1);

  const reviewed = syncDraft(start, latest);
  expect(isDirty(reviewed)).toBe(false);
  expect(reviewed.form.root_cause).toBe(latest.root_cause);
  expect(reviewed.base.version).toBe(2);

  const kept = keepChanges(refreshed, reviewed, false);
  expect(isDirty(kept)).toBe(true);
  expect(isOutdated(kept, latest)).toBe(false);
  expect(saveBody(kept)).toMatchObject({ version: 2, root_cause: latest.root_cause, lessons: bob.form.lessons });
});
