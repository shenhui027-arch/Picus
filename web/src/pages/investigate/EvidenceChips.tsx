import { createContext, useContext, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../ui/cx';
import { CitationChip, CitationChipGroup } from '../evidence/CitationChip';
import { EvidenceDialog, type EvidenceItem } from '../evidence/EvidenceDrawer';
import { usePageRenderContext } from '../reports/blocks/RichText';
import { inlineReferenceParts } from '../reports/format';

export type ResolveEvidence = (code: string, citedText?: string) => EvidenceItem | null;

export const InvestigateEvidenceContext = createContext<ResolveEvidence>(() => null);

/** Only citations actually present in this report can jump to an evidence row. */
export function CitedText({ text }: { text: string }) {
  const { t } = useTranslation('investigate');
  const { sources, onInspectRef } = usePageRenderContext();
  return inlineReferenceParts(text).map(({ text, ref }, index) =>
    ref && onInspectRef && sources.get(ref)?.finding !== undefined ? (
      <button
        key={index}
        type="button"
        className="rounded-sm font-mono text-[0.92em] font-medium text-accent-fg underline underline-offset-2"
        aria-haspopup="dialog"
        aria-label={t('panel.locateEvidence', { ref })}
        onClick={() => onInspectRef(ref)}
      >{ref}</button>
    ) : text,
  );
}

/** Single citation chip wired to the current investigation report's evidence & steps. */
export function InvestigateCitationChip({ code, citedText }: { code: string; citedText?: string }): ReactNode {
  const resolve = useContext(InvestigateEvidenceContext);
  return <CitationChip viewer={EvidenceDialog} code={code} resolve={() => resolve(code, citedText)} />;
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
      viewer={EvidenceDialog}
      refs={refs}
      resolve={code => resolve(code, citedText)}
      maxVisible={maxVisible}
      className={cx('inline-flex flex-wrap items-center gap-0.5 align-middle', className)}
    />
  );
}
