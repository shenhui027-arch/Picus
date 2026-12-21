import type { ChartControls, ChartItem } from '../../packages/ui/src/chartSelection';

export const maxFollowups = 32;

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

type Entry = ChartControls['entries'][number];

/** User-supplied observations. Only the server can bind a verified conversation reference. */
export interface PageSelectionRef {
  kind: 'page';
  page: {
    scope: string;
    source: string;
    label: string;
    captured_ms: number;
    detail?: string;
    subject?: NonNullable<Entry['capture']>['subject'];
    point_keys?: readonly string[];
    from_ms?: number;
    to_ms?: number;
    unit?: string;
    timezone?: string;
    filters?: ChartItem['filters'];
    samples?: ChartItem['samples'];
  };
}

export interface ReportSelectionRef {
  kind: 'report';
  field?: 'series' | 'marks' | 'rows';
  rows?: number[];
  from_ms?: number;
  to_ms?: number;
  report: { id: number; version: number; key: string };
}

export type SelectionRef = PageSelectionRef | FollowupRef | ReportSelectionRef;

export function chartAttachment(scope: string, entry: Entry) {
  const { item } = entry;
  if (!item.origin) return pageAttachment(scope, entry);
  const ref: ReportSelectionRef = { kind: 'report', report: item.origin };
  if (item.slice) {
    ref.rows = item.slice.rows;
    ref.field = item.slice.field;
    if (item.range && ref.field === 'series') {
      ref.from_ms = Math.round(item.range[0]);
      ref.to_ms = Math.round(item.range[1]);
    }
  }
  return { ...ref, key: JSON.stringify(ref), label: item.label, detail: item.detail };
}

export function pageAttachment(scope: string, { source, item, capture }: Entry) {
  const time = item.axis === 'time' ? item.range : undefined;
  const page: PageSelectionRef['page'] = {
    scope, source, captured_ms: capture?.captured_ms ?? Date.now(), subject: capture?.subject,
    label: item.label, detail: item.detail, unit: item.unit, filters: item.filters,
    timezone: item.timezone || Intl.DateTimeFormat().resolvedOptions().timeZone,
    from_ms: time && Math.round(time[0]), to_ms: time && Math.round(time[1]),
    point_keys: item.pointKeys ?? (item.key ? [item.key] : undefined),
    samples: item.samples?.map(sample => sample.at == null ? sample : { ...sample, at: Math.round(sample.at) }),
  };
  return {
    key: JSON.stringify([scope, source, capture?.subject, item.key, item.filters]),
    label: item.label, detail: item.detail, page,
  };
}

/** Reject oversize selections as a unit; never send the first N points as the complete interval. */
export function exceedsSelectionBudget(items: readonly (Pick<PageSelectionRef, 'page'> | ReportSelectionRef)[]) {
  if (items.length > maxFollowups) return true;
  let count = 0;
  for (const item of items) {
    if (!('page' in item)) {
      if ((item.rows?.length ?? 0) > 256) return true;
      continue; // The server measures the authorized block.
    }
    const { page } = item;
    if ((page.point_keys?.length ?? 0) > 256 || (page.samples?.length ?? 0) > 256 ||
      (page.filters && Object.keys(page.filters).length > 16)) return true;
    const size = [...JSON.stringify(page).replace(/[<>&\u2028\u2029]/g, '000000')].length;
    count += size;
    if (size > 16_000 || count > 48_000) return true;
  }
  return false;
}
