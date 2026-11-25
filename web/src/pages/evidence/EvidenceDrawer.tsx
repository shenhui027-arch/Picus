import type { ReactNode } from 'react';

/** What the drawer shows for one citation; the caller resolves the step (assistant or investigation). */
export interface EvidenceItem {
  ref: string; // the citation code shown on the chip, e.g. "E4"
  tool: string; // tool name; the drawer shows its display name
  args: unknown;
  at: string; // RFC 3339
  durationMs: number;
  status: string; // ok, error, denied ...
  summary: string;
  /** The full result when known; otherwise the drawer calls loadFull once on open. */
  result?: string;
  loadFull?: () => Promise<string>;
  /** Execution details when the result carries them (device, component version, exit code). */
  facts?: { label: string; value: string }[];
  /** The sentence the citation sits in, used to highlight supporting lines. */
  citedText?: string;
}

/**
 * A right-side drawer: header (ref, tool display name, status, time, duration); "how it was
 * queried" (arguments, with the query or command in a code block and a copy button); facts;
 * the full result in a monospace viewer with supportingLines highlighted and a find box;
 * "open in console" from sourceLinkFor. Uses the existing ui Sheet/Drawer primitive and tokens.
 */
export function EvidenceDrawer({ item, onClose }: { item: EvidenceItem | null; onClose: () => void }): ReactNode {
  void item;
  void onClose;
  return null; // TODO(agy)
}
