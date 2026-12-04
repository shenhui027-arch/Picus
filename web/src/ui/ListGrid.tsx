import type { ReactNode } from 'react';

/**
 * Lists whose rows line up in columns. The list sets the columns (`grid-cols-[…]`); each row spans
 * them as a subgrid, so a column is as wide as its widest cell in any language and every title
 * starts at the same place.
 */
export const gridRow = 'col-span-full grid grid-cols-subgrid items-center';

/** A tag at the head of a row: it fills its column and centers its words, so tags of a column match in width. */
export function TagCell({ children }: { children: ReactNode }) {
  return <span className="grid text-center">{children}</span>;
}
