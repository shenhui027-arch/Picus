import type { TFunction } from 'i18next';
import { useState } from 'react';
import { SkeletonRows } from '../../ui';

import type { ComponentStatus } from '../../lib/session';

/** What a probe said, in words: the home page's wording for the same codes (the caller loads the `home` namespace). */
export function probeText(t: TFunction<any>, status: Pick<ComponentStatus, 'code' | 'value' | 'detail'>): string {
  return status.code ? t(`home:components.detail.${status.code}`, { value: status.value ?? 0, defaultValue: status.detail }) : status.detail;
}

/** Placeholder rows in the shape of the table they stand for, while it loads. */
export function TableSkeleton({ rows, label }: { rows: number; label: string }) {
  return <SkeletonRows rows={rows} label={label} />;
}

/** A request's error under a form, for an error no field owns. */
export function FormError({ message }: { message?: string }) {
  return message ? <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad">{message}</p> : null;
}

/**
 * Counts openings of a dialog or drawer: key its form on this so each opening starts fresh, while
 * closing keeps the last form on screen as it animates out.
 */
export function useOpenCount(open: boolean): number {
  const [count, setCount] = useState(open ? 1 : 0);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) setCount(count + 1);
  }
  return count;
}

/** The name a person goes by here. */
export const nameOf = (user: { username: string; display_name: string }) => user.display_name || user.username;
