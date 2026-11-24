import { ChevronRight, ExternalLink, Info, LoaderCircle, Share2 } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, buttonClass, IconButton } from '../../ui';
import { cx } from '../../ui/cx';
import { usePageDetail } from '../reports/api';
import { CoverPreview } from '../reports/blocks/Thumbnails';
import { usePageLabels } from '../reports/labels';
import { ShareDialog } from '../reports/ShareDialog';
import type { PagePublishState } from './live';
import type { PageReceipt } from './types';

/** Live status indicator for SSE page publishing / validation auto-retry / plain-text fallback. */
export function PagePublishBanner({
  state,
  fallback = false,
}: {
  state?: PagePublishState;
  fallback?: boolean;
}) {
  const { t } = useTranslation('assistant');
  if (state === 'publishing' || state === 'retrying') {
    return (
      <div
        role="status"
        className="ui-reveal flex items-center gap-2 rounded-xl border border-line bg-panel px-3 py-2 text-xs text-muted"
      >
        <LoaderCircle size={13} className="shrink-0 animate-spin text-accent-fg" aria-hidden />
        <span>{t(state === 'retrying' ? 'pages.retrying' : 'pages.publishing')}</span>
      </div>
    );
  }
  if (fallback || state === 'fallback') {
    return (
      <div
        role="status"
        className="ui-reveal flex items-start gap-2 rounded-xl border border-line bg-panel-2/60 px-3 py-2 text-xs leading-5 text-muted"
      >
        <Info size={13} className="mt-0.5 shrink-0 text-dim" aria-hidden />
        <span>{t('pages.fallback')}</span>
      </div>
    );
  }
  return null;
}

/**
 * Tier-3 assistant artifact card rendering a pure-SVG 16:9 CoverPreview (never loading ECharts),
 * open/share actions, and collapsible dropped/warning details from publish receipts.
 */
export function PageArtifactCard({ receipt }: { receipt: PageReceipt }) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const detailQuery = usePageDetail(receipt.page_id, receipt.version);
  const [shareOpen, setShareOpen] = useState(false);
  const [notesOpen, setNotesOpen] = useState(false);

  const page = detailQuery.data;
  const snapshot = page?.snapshot;
  const title = page
    ? resolveLabel(page.title_key, page.title) || t('pages.untitled', { id: receipt.page_id })
    : t('pages.untitled', { id: receipt.page_id });
  const templateLabel = page
    ? resolveLabel(page.template_title_key, page.template_title) ||
      (page.template_key ? tReports(`templates.titles.${page.template_key}`, { defaultValue: '' }) : '')
    : '';

  const dropped = receipt.dropped ?? [];
  const warnings = receipt.warnings ?? [];
  const issueCount = dropped.length + warnings.length;

  return (
    <article className="ui-reveal overflow-hidden rounded-xl border border-line bg-panel shadow-sm shadow-black/25 transition-colors hover:border-line-strong">
      <Link
        to={receipt.path}
        className="block focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
      >
        {page ? (
          <CoverPreview
            snapshot={snapshot}
            cover={page.cover}
            title={title}
            titleKey={page.title_key}
            summary={snapshot?.header?.summary || page.summary}
            summaryKey={snapshot?.header?.summary_key || page.summary_key}
            object={page.object}
            path={receipt.path}
            templateLabel={templateLabel}
            partial={page.partial}
            status={page.status}
            kind={page.kind}
          />
        ) : (
          <div className="aspect-[16/9] w-full border-b border-line bg-code-bg p-3">
            <div className="flex h-full flex-col justify-between rounded-lg border border-panel-2 bg-panel/60 p-3">
              <div className="flex items-center justify-between gap-2">
                <div className="ui-skeleton h-3 w-28 rounded" />
                <span className="font-mono text-[10px] text-dim">v{receipt.version}</span>
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div className="ui-skeleton h-10 rounded" />
                <div className="ui-skeleton h-10 rounded" />
              </div>
            </div>
          </div>
        )}
      </Link>

      <div className="flex flex-col gap-2 px-3.5 py-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <Link
                to={receipt.path}
                className="truncate text-[13.5px] font-semibold leading-5 text-fg hover:text-accent-fg hover:underline"
              >
                {title}
              </Link>
              <Badge tone="neutral">v{receipt.version}</Badge>
            </div>
            {templateLabel && (
              <p className="m-0 mt-0.5 truncate text-[11px] text-dim">
                {templateLabel}
              </p>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-1">
            {page && (
              <IconButton
                label={t('pages.share')}
                onClick={() => setShareOpen(true)}
              >
                <Share2 size={13} />
              </IconButton>
            )}
            <Link
              to={receipt.path}
              className={buttonClass({ size: 'sm', variant: 'secondary' })}
            >
              <span>{t('pages.open')}</span>
              <ExternalLink size={12} aria-hidden />
            </Link>
          </div>
        </div>

        {issueCount > 0 && (
          <div className="border-t border-panel-2/70 pt-1.5">
            <button
              type="button"
              aria-expanded={notesOpen}
              onClick={() => setNotesOpen(v => !v)}
              className="motion-fast flex w-full cursor-pointer items-center gap-1.5 py-0.5 text-left text-[11px] text-dim transition-colors hover:text-muted"
            >
              <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-warn/75" />
              <span className="min-w-0 flex-1 truncate">
                {t('pages.notesSummary', { count: issueCount })}
              </span>
              <ChevronRight
                size={12}
                aria-hidden
                className={cx('motion-base shrink-0 transition-transform', notesOpen && 'rotate-90')}
              />
            </button>
            <div className="chat-fold" data-open={notesOpen} inert={!notesOpen}>
              <div>
                <div className="mt-1 flex flex-col gap-1 rounded-md border border-line bg-bg/50 px-2.5 py-2 text-[11.5px] leading-4 text-muted">
                  {dropped.length > 0 && (
                    <p className="m-0">
                      <span className="font-medium text-fg">{t('pages.droppedLabel')}</span>
                      <span className="font-mono text-[11px]">{dropped.join(', ')}</span>
                    </p>
                  )}
                  {warnings.map((w, idx) => (
                    <p key={`${w.code}-${w.at}-${idx}`} className="m-0">
                      <span className="font-mono text-[11px] text-warn">{w.code}</span>
                      {w.hint ? ` — ${w.hint}` : ''}
                    </p>
                  ))}
                </div>
              </div>
            </div>
          </div>
        )}
      </div>

      {page && (
        <ShareDialog
          page={page}
          version={receipt.version}
          open={shareOpen}
          onOpenChange={setShareOpen}
        />
      )}
    </article>
  );
}

/** Compact grid wrapper rendering one or multiple published page cards inside an assistant turn. */
export function PageArtifactList({ pages }: { pages: PageReceipt[] }) {
  if (pages.length === 0) return null;
  return (
    <div
      className={cx(
        'grid gap-3',
        pages.length > 1 ? 'grid-cols-1 sm:grid-cols-2' : 'grid-cols-1 max-w-[440px]',
      )}
    >
      {pages.map(receipt => (
        <PageArtifactCard key={`${receipt.page_id}-${receipt.version}`} receipt={receipt} />
      ))}
    </div>
  );
}
