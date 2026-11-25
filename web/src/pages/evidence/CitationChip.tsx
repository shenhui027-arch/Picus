import type { ReactNode } from 'react';
import type { EvidenceItem } from './EvidenceDrawer';

/**
 * The one citation chip of the console (assistant answers and investigation reports use it).
 * Hover: a card with the tool, the main argument (query/command, one line), the time and the first
 * supporting line of the result. Click: opens EvidenceDrawer. Keyboard focusable; Enter opens.
 * resolve returns null when the citation points at nothing known; the chip then shows the code only.
 */
export function CitationChip({ code, resolve }: { code: string; resolve: () => EvidenceItem | null }): ReactNode {
  void code;
  void resolve;
  return null; // TODO(agy)
}
