import { createContext, useContext, type ReactNode } from 'react';
import { cx } from '../../ui/cx';
import { CitationChip, CitationChipGroup } from '../evidence/CitationChip';
import type { EvidenceItem } from '../evidence/EvidenceDrawer';

export type ResolveEvidence = (code: string, citedText?: string) => EvidenceItem | null;

export const InvestigateEvidenceContext = createContext<ResolveEvidence>(() => null);

/** Single citation chip wired to the current investigation report's evidence & steps. */
export function InvestigateCitationChip({ code, citedText }: { code: string; citedText?: string }): ReactNode {
  const resolve = useContext(InvestigateEvidenceContext);
  return <CitationChip code={code} resolve={() => resolve(code, citedText)} />;
}

/** Citation chip group (with +N overflow popover) wired to the current investigation report. */
export function InvestigateRefChips({
  refs,
  citedText,
  maxVisible = 2,
  className = '',
}: {
  refs?: string[] | null;
  citedText?: string;
  maxVisible?: number;
  className?: string;
}): ReactNode {
  const resolve = useContext(InvestigateEvidenceContext);
  if (!refs || refs.length === 0) return null;
  return (
    <CitationChipGroup
      refs={refs}
      resolve={code => resolve(code, citedText)}
      maxVisible={maxVisible}
      className={cx('inline-flex flex-wrap items-center gap-0.5 align-middle', className)}
    />
  );
}
