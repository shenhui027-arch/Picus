import { ChevronRight, ExternalLink, LoaderCircle, RotateCcw, Share2, TriangleAlert } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, Button, buttonClass, IconButton } from '../../ui';
import { cx } from '../../ui/cx';
import { usePageDetail } from '../reports/api';
import { CoverPreview } from '../reports/blocks/Thumbnails';
import { formatVerificationNotice, usePageLabels } from '../reports/labels';
import { ShareDialog } from '../reports/ShareDialog';
import type { PagePublishState } from './live';
import type { PageReceipt } from './types';

/** Live status indicator for SSE page publishing / validation auto-retry / plain-text fallback. */
export function PagePublishBanner({
  state,
  fallback = false,
  reason,
  onReusePrompt,
}: {
  state?: PagePublishState;
  fallback?: boolean;
  reason?: string;
  onReusePrompt?: () => void;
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
  if (reason || fallback || state === 'fallback') {
    return (
      <div
        role="status"
        className="ui-reveal flex flex-wrap items-center gap-2 rounded-xl border border-warn/40 bg-warn-soft/30 px-3 py-2 text-xs leading-5 text-fg"
      >
        <TriangleAlert size={14} className="shrink-0 text-warn" aria-hidden />
        <span className="min-w-0 flex-1">{t('pages.fallback', { reason: reason || t('pages.fallbackReason') })}</span>
        {onReusePrompt && (
          <Button size="sm" variant="secondary" onClick={onReusePrompt} className="ml-auto h-7 shrink-0 px-2.5 text-xs">
            <RotateCcw size={12} aria-hidden />
            {t('message.reusePrompt')}
          </Button>
        )}
      </div>
    );
  }
  return null;
}

/**
 * Tier-3 assistant artifact card rendering a pure-SVG 16:9 CoverPreview (never loading ECharts),
 * open/share actions, and collapsible verification notices.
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
  const warnings = (snapshot ? snapshot.warnings : receipt.warnings) ?? [];
  const notices = [...new Set([
    ...warnings.map(w => formatVerificationNotice(tReports, w.code)),
    ...(dropped.length ? [formatVerificationNotice(tReports, 'template_data_missing')] : []),
  ])];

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
            <div className="flex min-w-0 items-center gap-1.5">
              <Link
                to={receipt.path}
                className="min-w-0 truncate text-[13.5px] font-semibold leading-5 text-fg hover:text-accent-fg hover:underline"
              >
                {title}
              </Link>
              <span className="shrink-0"><Badge tone="neutral">v{receipt.version}</Badge></span>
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

        {notices.length > 0 && (
          <div className="border-t border-panel-2/70 pt-1.5">
            <button
              type="button"
              aria-expanded={notesOpen}
              onClick={() => setNotesOpen(v => !v)}
              className="motion-fast flex w-full cursor-pointer items-center gap-1.5 py-0.5 text-left text-[11px] text-dim transition-colors hover:text-muted"
            >
              <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-warn/75" />
              <span className="min-w-0 flex-1 truncate">
                {tReports('detail.warningsChip', { count: notices.length })}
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
                  {notices.map(notice => <p key={notice} className="m-0">{notice}</p>)}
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
        pages.length > 1 ? 'grid-cols-1 sm:grid-cols-2' : 'grid-cols-1 max-w-[560px]',
      )}
    >
      {pages.map(receipt => (
        <PageArtifactCard key={`${receipt.page_id}-${receipt.version}`} receipt={receipt} />
      ))}
    </div>
  );
}
