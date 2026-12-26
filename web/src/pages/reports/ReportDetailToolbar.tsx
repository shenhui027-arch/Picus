import type { RefObject } from 'react';
import {
  ArrowLeft,
  BookmarkPlus,
  BookOpen,
  ChevronDown,
  Download,
  ExternalLink,
  FileCode,
  FileText,
  GitCompare,
  LayoutGrid,
  LineChart,
  MoreHorizontal,
  Presentation,
  Printer,
  Share2,
  SlidersHorizontal,
  Trash2,
} from 'lucide-react';
import { Link, useNavigate, type To } from 'react-router';
import { useTranslation } from 'react-i18next';
import {
  Button,
  buttonClass,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  IconButton,
  Segmented,
  Spinner,
  Tooltip,
} from '../../ui';
import { cx } from '../../ui/cx';
import { ReportVersionSelect } from './ReportVersionSelect';
import { SubscriptionControl } from './SubscriptionControl';
import type { PageDetail } from './types';

export type ReportViewMode = 'canvas' | 'document' | 'deck';

export function ReportDetailToolbar({
  toolbarRef,
  moreActionsRef,
  scrolled,
  reading,
  back,
  backLabel,
  state,
  page,
  pageTitle,
  versionNum,
  viewMode,
  onViewModeChange,
  canEditCanvas,
  editingCanvas,
  onToggleEditCanvas,
  showOrigin,
  hasOrigin,
  originLabel,
  exportingHtml,
  exportingWord,
  onDownloadWord,
  onDownloadHtml,
  onOpenShare,
  canCompare,
  compareFrom,
  compareTo,
  comparisonState,
  canSaveTemplate,
  saveTemplateDisabledTip,
  onOpenSaveTemplate,
  isAdmin,
  fillChartsPending,
  onFillCharts,
  onOpenDelete,
}: {
  toolbarRef: RefObject<HTMLDivElement | null>;
  moreActionsRef: RefObject<HTMLButtonElement | null>;
  scrolled: boolean;
  reading: boolean;
  back: To;
  backLabel: string;
  state: unknown;
  page: PageDetail | undefined;
  pageTitle: string;
  versionNum: number | null;
  viewMode: ReportViewMode;
  onViewModeChange: (next: ReportViewMode) => void;
  canEditCanvas: boolean;
  editingCanvas: boolean;
  onToggleEditCanvas: () => void;
  showOrigin: boolean;
  hasOrigin: boolean;
  originLabel: string;
  exportingHtml: boolean;
  exportingWord: boolean;
  onDownloadWord: () => void;
  onDownloadHtml: () => void;
  onOpenShare: () => void;
  canCompare: boolean;
  compareFrom: number;
  compareTo: number;
  comparisonState: unknown;
  canSaveTemplate: boolean;
  saveTemplateDisabledTip: string;
  onOpenSaveTemplate: () => void;
  isAdmin: boolean;
  fillChartsPending: boolean;
  onFillCharts: () => void;
  onOpenDelete: () => void;
}) {
  const { t } = useTranslation('reports');
  const navigate = useNavigate();

  return (
    <div
      ref={toolbarRef}
      className={cx(
        '@container/toolbar sticky top-0 z-20 -mx-(--page-gutter) -mt-(--page-inset) flex flex-wrap items-center justify-between gap-2 px-(--page-gutter) transition-colors motion-fast print:hidden',
        scrolled ? 'border-b border-line bg-bg py-2' : 'border-b border-transparent bg-bg pt-3',
      )}
    >
      <div className={cx('flex min-w-0 flex-1 items-center gap-2', reading ? 'basis-28' : '@max-[560px]/toolbar:basis-full')}>
        <Link
          to={back}
          state={{ ...(typeof state === 'object' && state ? state : {}), returnDiff: undefined }}
          aria-label={backLabel}
          className="motion-fast inline-flex shrink-0 items-center gap-1.5 text-xs font-medium text-muted transition-colors hover:text-fg"
        >
          <ArrowLeft size={13} aria-hidden />
          <span>{backLabel}</span>
        </Link>
        {scrolled && page && (
          <>
            <span aria-hidden className="h-3.5 w-px shrink-0 bg-line" />
            <span className="min-w-0 truncate text-[13px] font-semibold text-fg" title={pageTitle}>
              {pageTitle}
            </span>
          </>
        )}
      </div>

      {reading && page && (
        <div className="flex flex-wrap items-center gap-3 text-xs text-muted">
          <span className="tabular-nums">{t('share.reading', { version: page.version })}</span>
          <Link to={versionNum ? page.version_path : page.path} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            {t('share.openReport')}
          </Link>
        </div>
      )}

      {!reading && (
        <div className="flex max-w-full flex-wrap items-center gap-1.5 @max-[560px]/toolbar:w-full">
          {page && (
            <Segmented
              label={t('viewModes.label')}
              value={viewMode}
              onChange={onViewModeChange}
              options={[
                {
                  value: 'canvas',
                  label: (
                    <span className="inline-flex items-center gap-1">
                      <LayoutGrid size={12} aria-hidden />
                      <span className="sr-only @[640px]/toolbar:not-sr-only">{t('viewModes.canvas')}</span>
                    </span>
                  ),
                },
                {
                  value: 'document',
                  label: (
                    <span className="inline-flex items-center gap-1">
                      <FileText size={12} aria-hidden />
                      <span className="sr-only @[640px]/toolbar:not-sr-only">{t('viewModes.document')}</span>
                    </span>
                  ),
                },
                {
                  value: 'deck',
                  label: (
                    <span className="inline-flex items-center gap-1">
                      <Presentation size={12} aria-hidden />
                      <span className="sr-only @[640px]/toolbar:not-sr-only">{t('viewModes.deck')}</span>
                    </span>
                  ),
                },
              ]}
            />
          )}

          {page && canEditCanvas && viewMode === 'canvas' && (
            <Button
              size={scrolled ? 'sm' : 'md'}
              variant={editingCanvas ? 'primary' : 'secondary'}
              onClick={onToggleEditCanvas}
              aria-pressed={editingCanvas}
              aria-label={editingCanvas ? t('canvasEdit.exitButton') : t('canvasEdit.editButton')}
            >
              <SlidersHorizontal size={13} aria-hidden />
              <span className="hidden @[720px]/toolbar:inline">
                {editingCanvas ? t('canvasEdit.exitButton') : t('canvasEdit.editButton')}
              </span>
            </Button>
          )}

          {page && page.current_version > 0 && (
            <div className="min-w-0 @max-[560px]/toolbar:flex-1">
              <ReportVersionSelect
                latest={page.current_version}
                value={page.version}
                label={t('detail.versionLabel')}
                onChange={v => navigate(v === page.current_version ? page.path : `/reports/${page.id}/v/${v}`, { state })}
                className={cx(
                  'w-auto whitespace-nowrap text-xs tabular-nums @max-[560px]/toolbar:max-w-full @max-[560px]/toolbar:px-2 @[560px]/toolbar:min-w-[7.5rem]',
                  scrolled ? 'h-7' : 'h-8',
                )}
              />
            </div>
          )}

          {page && showOrigin && (
            <Link
              to={page.open_path}
              aria-label={originLabel}
              title={originLabel}
              className={cx(buttonClass({ variant: 'primary', size: scrolled ? 'sm' : 'md' }), '@max-[560px]/toolbar:px-2!')}
            >
              <ExternalLink size={13} aria-hidden />
              <span className="hidden @[720px]/toolbar:inline">{originLabel}</span>
            </Link>
          )}

          {page && <SubscriptionControl pageId={page.id} briefSeries={page.brief_series} />}

          {page && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  size={scrolled ? 'sm' : 'md'}
                  variant="secondary"
                  disabled={exportingHtml || exportingWord}
                  aria-label={t('export.button')}
                  className="@max-[560px]/toolbar:px-2!"
                >
                  {exportingHtml || exportingWord ? <Spinner size={12} /> : <Download size={13} aria-hidden />}
                  <span className="hidden @[720px]/toolbar:inline">{t('export.button')}</span>
                  <ChevronDown size={12} aria-hidden className="hidden @[720px]/toolbar:block" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-72">
                <DropdownMenuItem asChild className="items-start gap-2.5 py-2">
                  <Link state={state} to={`/reports/${page.id}/v/${page.version}?print=1&layout=document`}>
                    <Printer size={15} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
                    <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                      <span className="font-medium">{t('export.pdfDoc')}</span>
                      <span className="text-[11px] text-dim">{t('export.pdfDocHint')}</span>
                    </div>
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuItem
                  className="items-start gap-2.5 py-2"
                  disabled={exportingWord}
                  onSelect={onDownloadWord}
                >
                  <FileText size={15} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
                  <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                    <span className="font-medium">{t('export.word')}</span>
                    <span className="text-[11px] text-dim">{t('export.wordHint')}</span>
                  </div>
                </DropdownMenuItem>
                <DropdownMenuItem asChild className="items-start gap-2.5 py-2">
                  <Link state={state} to={`/reports/${page.id}/v/${page.version}?print=1&layout=slides`}>
                    <Presentation size={15} aria-hidden className="mt-0.5 shrink-0 text-muted" />
                    <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                      <span>{t('export.pdfSlides')}</span>
                      <span className="text-[11px] text-dim">{t('export.pdfSlidesHint')}</span>
                    </div>
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  className="items-start gap-2.5 py-2"
                  disabled={exportingHtml}
                  onSelect={onDownloadHtml}
                >
                  <FileCode size={15} aria-hidden className="mt-0.5 shrink-0 text-muted" />
                  <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
                    <span>{t('export.html')}</span>
                    <span className="text-[11px] text-dim">{t('export.htmlLightHint')}</span>
                  </div>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <p className="m-0 px-2.5 py-1.5 text-[11px] leading-4 text-dim">
                  {t('export.panelTip')}
                </p>
              </DropdownMenuContent>
            </DropdownMenu>
          )}

          {page && (
            <Button
              size={scrolled ? 'sm' : 'md'}
              variant={showOrigin ? 'secondary' : 'primary'}
              className="@max-[560px]/toolbar:px-2!"
              aria-label={t('gallery.share')}
              onClick={onOpenShare}
            >
              <Share2 size={13} aria-hidden />
              <span className="hidden @[360px]/toolbar:inline">{t('gallery.share')}</span>
            </Button>
          )}

          {page && (
            <DropdownMenu>
              <Tooltip content={t('detail.moreActions')}>
                <DropdownMenuTrigger asChild>
                  <IconButton ref={moreActionsRef} label={t('detail.moreActions')} tooltip={false}>
                    <MoreHorizontal size={14} aria-hidden />
                  </IconButton>
                </DropdownMenuTrigger>
              </Tooltip>
              <DropdownMenuContent align="end" className="w-56">
                <DropdownMenuItem asChild>
                  <Link to={`${page.version_path}?read=1`} state={state}>
                    <BookOpen size={14} aria-hidden className="text-muted" />
                    {t('detail.readVersion', { version: page.version })}
                  </Link>
                </DropdownMenuItem>
                <DropdownMenuItem
                  disabled={!canCompare}
                  onSelect={() => {
                    if (canCompare) navigate(`/reports/${page.id}/diff?from=${compareFrom}&to=${compareTo}`, { state: comparisonState });
                  }}
                >
                  <GitCompare size={14} aria-hidden className="text-muted" />
                  <span>{t('diff.compareButton')}</span>
                </DropdownMenuItem>
                {page.brief_series && (
                  <DropdownMenuItem onSelect={() => navigate(`/reports/${page.id}/diff?previous=1`, { state: comparisonState })}>
                    <GitCompare size={14} aria-hidden className="text-muted" />
                    <span>{t('diff.comparePreviousIssue')}</span>
                  </DropdownMenuItem>
                )}
                {hasOrigin && (
                  <DropdownMenuItem onSelect={() => navigate(page.open_path)}>
                    <ExternalLink size={14} aria-hidden className="text-muted" />
                    <span>{page.kind === 'investigation' ? originLabel : t('share.openSource')}</span>
                  </DropdownMenuItem>
                )}
                <Tooltip content={saveTemplateDisabledTip} disabled={canSaveTemplate || !saveTemplateDisabledTip}>
                  <DropdownMenuItem
                    disabled={!canSaveTemplate}
                    onSelect={() => {
                      if (canSaveTemplate) onOpenSaveTemplate();
                    }}
                  >
                    <BookmarkPlus size={14} aria-hidden className="text-muted" />
                    <span>{t('personalTemplates.saveButton')}</span>
                  </DropdownMenuItem>
                </Tooltip>
                {isAdmin && page.kind === 'investigation' && page.source_type === 'report' && (
                  <DropdownMenuItem disabled={fillChartsPending} onSelect={onFillCharts}>
                    {fillChartsPending ? <Spinner size={12} /> : <LineChart size={14} aria-hidden className="text-muted" />}
                    <span>{t('fillCharts.button')}</span>
                  </DropdownMenuItem>
                )}
                {page.can_delete && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      className="text-bad-text focus:text-bad-text"
                      onSelect={onOpenDelete}
                    >
                      <Trash2 size={14} aria-hidden />
                      <span>{t('gallery.delete')}</span>
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      )}
    </div>
  );
}
