import { hashKey } from '@tanstack/react-query';

export type FollowupField = 'items' | 'points' | 'links' | 'nodes' | 'edges' | 'values' | 'series' | 'events';

/** Only server-resolvable coordinates are sent. Row indices refer to the original, unsorted table. */
export interface FollowupRef {
  message_id: number;
  step_id?: number;
  component_id?: string;
  kind: 'table' | 'chart' | 'component' | 'message';
  quote?: string;
  field?: FollowupField;
  rows?: number[];
  from_ms?: number;
  to_ms?: number;
}

/** The label and detail belong to the local draft only. */
export interface FollowupSelection {
  ref: FollowupRef;
  label: string;
  detail?: string;
}

export const maxFollowups = 32;

export function followupKey(ref: FollowupRef) {
  return hashKey([ref]);
}

/** null signals overflow. Stale replace/clear gestures cannot affect unrelated references. */
export function editSelections(current: FollowupSelection[], selected: FollowupSelection | null, replace?: FollowupRef): FollowupSelection[] | null {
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
