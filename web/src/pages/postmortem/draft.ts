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
  savedActions: ActionItem[];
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
  return { base: { ...toEditable(form), version: postmortem.version }, form, savedActions: postmortem.action_items ?? [] };
}

export function hasActionDetails(item: ActionItem) {
  return Boolean(item.owner_kind || item.owner.trim() || item.type || item.due?.trim() || item.effect ||
    item.review_history?.length || (item.status === 'done' && item.evidence?.trim()));
}

export function reviewInputsChanged(item: ActionItem, saved?: ActionItem) {
  return !!saved && (
    (item.observation_days ?? 7) !== (saved.observation_days ?? 7) ||
    item.text.trim() !== saved.text.trim() ||
    (item.evidence ?? '').trim() !== (saved.evidence ?? '').trim()
  );
}

/** What a save sends: rows without their keys, the timeline in order, follow-ups with no text left out. */
function toEditable(form: Form, saved?: ActionItem[]): Editable {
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
      .map(item => item.effect && reviewInputsChanged(item, saved?.find(old => old.id === item.id))
        ? { ...item, effect: '' as const, effect_note: '' } : item)
      .map(({ id, text, type, owner, owner_kind, owner_user_id, due, status, evidence, observation_days, effect, effect_note }) => ({
        ...(id ? { id } : {}),
        ...(owner_kind ? { owner_kind } : {}),
        ...(owner_kind === 'user' ? { owner_user_id } : {}),
        ...(observation_days ? { observation_days } : {}),
        ...(status === 'done' && effect ? { effect, effect_note: effect_note?.trim() } : {}),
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

export const saveBody = (draft: Draft) => ({ ...toEditable(draft.form, draft.savedActions), version: draft.base.version });
export const isDirty = (draft: Draft) => !same(saveBody(draft), draft.base);
export const isOutdated = (draft: Draft, latest: Postmortem) => draft.base.version < latest.version;

/** Background reads refresh a clean form. An edited form keeps its original base until reviewed. */
export function syncDraft(draft: Draft, latest: Postmortem): Draft {
  return isOutdated(draft, latest) && !isDirty(draft) ? createDraft(latest) : draft;
}

// A new completion can look identical to the old one. Compare the server timestamps too.
export function actionConflict(draft: Draft, reviewed: Draft) {
  return !same(draft.savedActions, reviewed.savedActions) && !same(toEditable(draft.form, draft.savedActions).action_items, draft.base.action_items);
}

/** Use the just-reviewed revision and keep only fields edited against the draft's original base. */
export function keepChanges(draft: Draft, reviewed: Draft, confirmed: boolean): Draft {
  const local = toEditable(draft.form, draft.savedActions);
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
    savedActions: reviewed.savedActions,
    form: {
      summary: keepField('summary'),
      services: keepField('services'),
      timeline: keepField('timeline'),
      root_cause: keepField('root_cause'),
      lessons: keepField('lessons'),
      action_items: actionConflict(draft, reviewed) ? reviewed.form.action_items : keepField('action_items'),
      ai_fields: confirmed ? [] : aiFields,
    },
  };
}
