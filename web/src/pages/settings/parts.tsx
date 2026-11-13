import type { TFunction } from 'i18next';
import { useState } from 'react';
import type { ComponentStatus } from '../../lib/session';

/** What a probe said, in words: the home page's wording for the same codes (the caller loads the `home` namespace). */
export function probeText(t: TFunction<any>, status: ComponentStatus): string {
  return status.code ? t(`home:components.detail.${status.code}`, { value: status.value ?? 0, defaultValue: status.detail }) : status.detail;
}

/** Placeholder rows in the shape of the table they stand for, while it loads. */
export function TableSkeleton({ rows, label }: { rows: number; label: string }) {
  return (
    <div role="status" aria-label={label} className="flex flex-col">
      {Array.from({ length: rows }, (_, row) => (
        <div key={row} className="flex h-[53px] items-center gap-6 border-t border-panel-2 px-4 first:border-t-0">
          <span className="ui-skeleton h-3.5 rounded" style={{ width: `${18 + ((row * 7) % 9)}%` }} />
          <span className="ui-skeleton h-3 flex-1 rounded" />
          <span className="ui-skeleton h-5 w-14 rounded" />
        </div>
      ))}
    </div>
  );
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
