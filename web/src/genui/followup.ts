import { maxFollowups, type FollowupRef } from './selection';
export { maxFollowups, type FollowupRef, type FollowupField } from './selection';
import { hashKey } from '@tanstack/react-query';

/** The label and detail belong to the local draft only. */
export interface FollowupSelection {
  ref: FollowupRef;
  label: string;
  detail?: string;
}

export function followupKey(ref: FollowupRef) {
  return hashKey([ref]);
}

/** null signals overflow. Stale replace/clear gestures cannot affect unrelated references. */
export function editSelections(current: FollowupSelection[], selected: FollowupSelection | null, replace?: FollowupRef | FollowupRef[]): FollowupSelection[] | null {
  // Clearing Shift-added windows and replacing them with a whole figure is one undoable gesture.
  if (Array.isArray(replace)) {
    if (!replace.length) return selected ? editSelections(current, selected) : current;
    const discard = new Set(replace.map(followupKey));
    const kept = current.filter(item => !discard.has(followupKey(item.ref)));
    if (current.length - kept.length !== discard.size) return current;
    return selected ? editSelections(kept, selected) : kept;
  }
  const oldKey = replace && followupKey(replace);
  const index = oldKey ? current.findIndex(item => followupKey(item.ref) === oldKey) : -1;
  if (replace && index === -1) return current;
  if (!selected) return index === -1 ? current : current.filter((_, i) => i !== index);
  const key = followupKey(selected.ref);
  if (current.some((item, i) => i !== index && followupKey(item.ref) === key)) {
    return index === -1 ? current : current.filter((_, i) => i !== index);
  }
  if (index >= 0) return current.map((item, i) => i === index ? selected : item);
  return current.length >= maxFollowups ? null : [...current, selected];
}
