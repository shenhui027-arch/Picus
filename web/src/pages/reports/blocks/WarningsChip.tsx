import { ChevronRight } from 'lucide-react';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Expand } from '../../../ui';
import { cx } from '../../../ui/cx';
import { formatVerificationNotice } from '../labels';
import type { SnapshotWarning } from '../types';

export function WarningsChip({ warnings, staticMode = false }: { warnings: SnapshotWarning[]; staticMode?: boolean }) {
  const { t } = useTranslation('reports');
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const messages = [...new Set(warnings.map(w => formatVerificationNotice(t, w.code)))];

  if (staticMode) {
    return null;
  }

  return (
    <div data-export-hide="" className="flex flex-col items-end gap-2 pt-0.5 print:hidden">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={() => setOpen(v => !v)}
        className="motion-fast inline-flex cursor-pointer items-center gap-1.5 rounded-full border border-line bg-panel/75 px-2.5 py-1 text-[11px] text-dim transition-colors hover:border-line-strong hover:text-muted"
      >
        <span aria-hidden className="size-1.5 rounded-full bg-warn/80" />
        <span>{t('detail.warningsChip', { count: messages.length })}</span>
        <ChevronRight
          size={11}
          aria-hidden
          className={cx('motion-base transition-transform', open && 'rotate-90')}
        />
      </button>
      <div className="w-full">
        <Expand open={open} id={panelId}>
          <ul className="m-0 flex list-disc flex-col gap-1 rounded-lg border border-line bg-panel/75 py-2.5 pl-7 pr-3.5 text-xs text-muted">
            {messages.map(message => <li key={message}>{message}</li>)}
          </ul>
        </Expand>
      </div>
    </div>
  );
}
