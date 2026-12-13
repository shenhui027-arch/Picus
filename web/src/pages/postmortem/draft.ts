import type { ActionItem, Editable, Postmortem } from './api';
import type { Keyed } from './parts';

let lastKey = 0;
export const newKey = () => ++lastKey;

/** Row keys belong to the editor; the server only receives the editable fields. */
export interface Form extends Omit<Editable, 'timeline' | 'action_items'> {
  timeline: Keyed<Editable['timeline'][number]>[];
  action_items: Keyed<Editable['action_items'][number]>[];
}

export interface Draft {
  base: Editable & { version: number };
  form: Form;
}

export function createDraft(postmortem: Postmortem): Draft {
  const form: Form = {
    summary: postmortem.summary,
    services: postmortem.services ?? [],
    timeline: (postmortem.timeline ?? []).map(item => ({ ...item, key: newKey() })),
    root_cause: postmortem.root_cause,
    lessons: postmortem.lessons,
    action_items: (postmortem.action_items ?? []).map(item => ({ ...item, key: newKey() })),
    ai_fields: postmortem.ai_fields ?? [],
  };
  return { base: { ...toEditable(form), version: postmortem.version }, form };
}

export function hasActionDetails(item: ActionItem) {
  return Boolean(item.owner.trim() || item.type || item.due?.trim() || (item.status === 'done' && item.evidence?.trim()));
}

/** What a save sends: rows without their keys, the timeline in order, follow-ups with no text left out. */
function toEditable(form: Form): Editable {
  return {
    summary: form.summary,
    services: form.services,
    timeline: [...form.timeline]
      .sort((a, b) => new Date(a.at).getTime() - new Date(b.at).getTime())
      .map(({ at, text, actor, phase, source, truncated, omitted }) => ({
        at,
        text,
        actor,
        ...(phase ? { phase } : {}),
        ...(source ? { source } : {}),
        truncated,
        omitted,
      })),
    root_cause: form.root_cause,
    lessons: form.lessons,
    action_items: form.action_items
      .filter(item => item.text.trim() || hasActionDetails(item))
      .map(({ text, type, owner, due, status, evidence }) => ({
        text: text.trim(),
        ...(type ? { type } : {}),
        owner: owner.trim(),
        ...(due?.trim() ? { due: due.trim() } : {}),
        status,
        ...(status === 'done' && evidence?.trim() ? { evidence: evidence.trim() } : {}),
      })),
    ai_fields: [...form.ai_fields].sort(),
  };
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

export const saveBody = (draft: Draft) => ({ ...toEditable(draft.form), version: draft.base.version });
export const isDirty = (draft: Draft) => !same(saveBody(draft), draft.base);
export const isOutdated = (draft: Draft, latest: Postmortem) => draft.base.version < latest.version;

/** Background reads refresh a clean form. An edited form keeps its original base until reviewed. */
export function syncDraft(draft: Draft, latest: Postmortem): Draft {
  return isOutdated(draft, latest) && !isDirty(draft) ? createDraft(latest) : draft;
}

/** Use the just-reviewed revision and keep only fields edited against the draft's original base. */
export function keepChanges(draft: Draft, reviewed: Draft, confirmed: boolean): Draft {
  const local = toEditable(draft.form);
  const keepField = <K extends Exclude<keyof Form, 'ai_fields'>>(field: K): Form[K] =>
    same(local[field], draft.base[field]) ? reviewed.form[field] : draft.form[field];
  const aiFields = [...new Set([...local.ai_fields, ...reviewed.form.ai_fields])].filter(field => {
    if (local[field] !== draft.base[field] || local.ai_fields.includes(field) !== draft.base.ai_fields.includes(field)) {
      return local.ai_fields.includes(field);
    }
    return reviewed.form.ai_fields.includes(field);
  });
  return {
    base: reviewed.base,
    form: {
      summary: keepField('summary'),
      services: keepField('services'),
      timeline: keepField('timeline'),
      root_cause: keepField('root_cause'),
      lessons: keepField('lessons'),
      action_items: keepField('action_items'),
      ai_fields: confirmed ? [] : aiFields,
    },
  };
}
