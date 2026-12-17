/** Only server-resolvable coordinates are sent. Row indices refer to the original, unsorted table. */
export interface FollowupRef {
  message_id: number;
  step_id: number;
  component_id: string;
  kind: 'table' | 'chart';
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
