import { askAboutTrends } from '../../../lib/assistantDock';
import { Sparkles as AskIcon } from 'lucide-react';
import type { TFunction } from 'i18next';
import {
  BarChart3,
  ChevronRight,
  Copy,
  ExternalLink,
  FileCode,
  FileText,
  Image,
  MoreHorizontal,
  Table as TableIcon,
} from 'lucide-react';
import { useId, useMemo, useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Badge,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  Expand,
  IconButton,
  Spinner,
  Tooltip,
  toast,
} from '../../../ui';
import { cx } from '../../../ui/cx';
import { RcaScope } from '../../investigate/RcaEvidence';
import { rcaVerdictNote, rcaVerdictText } from '../../investigate/rcaVerdict';
import { evidenceBreakdown, formatAbsDateTime, referenceTopologyLabel } from '../format';
import { useEvidenceToolLabel, usePageLabels } from '../labels';
import { frozenSourceNote } from '../reportSources';
import type { PanelExportFormat } from '../exportPanel';
import {
  ActionListBlock,
  blockCountLabel,
  CalloutBlock,
  ChecklistBlock,
  ComparisonBlock,
  EvidenceBlock,
  KvBlock,
  ScorecardBlock,
  StatsBlock,
  TableBlock,
  TextBlock,
} from './CoreBlocks';
import { safeExploreUrl } from '../../../ui/chart/buildOption';
import { ChartCoverageHint } from './chart/ChartCoverageHint';
import { isRcaRanking, widthCols } from './dashLayout';
import { FrozenFigureBlock } from './FrozenFigure';
import {
  FrozenCompareCardBlock,
  FrozenVisualCanvasBlock,
  FrozenWhatIfBlock,
  hasCompareCardContent,
  hasVisualCanvasContent,
  hasWhatIfContent,
} from './FrozenGenuiBlocks';
import { isExportedCanvasSummary, isTableOnlyFrozenFigure, readFrozenFigure, type FrozenFigure } from './frozenFigureData';
import { BlockEditChrome, hasForbiddenInlineChars, HiddenBlockStrip, type CanvasEditController } from '../CanvasEditBar';
import { InterpolatedText, RefChips, referenceAction, usePageRenderContext } from './RichText';
import {
  ChartBlock,
  isQueryBoundary,
  LogExcerptBlock,
  RankingBlock,
  SparklineBlock,
  TimelineBlock,
  WaterfallBlock,
} from './VisualBlocks';
import { TopologyBlock } from './TopologyBlock';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  CompareCardBlockData,
  ComparisonBlockData,
  EvidenceBlockData,
  KvBlockData,
  LogExcerptBlockData,
  RankingBlockData,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  VisualCanvasBlockData,
  WaterfallBlockData,
  WhatIfBlockData,
} from '../types';

const colSpanClass: Record<number, string> = {
  12: '@[720px]/dash:col-span-12',
  8: '@[720px]/dash:col-span-8',
  6: '@[720px]/dash:col-span-6',
  4: '@[720px]/dash:col-span-4',
};

export function getEmptyBlockNotice(
  block: ResolvedBlock,
  t: (key: string) => string,
  tInv: TFunction<'investigate', 'rca'>,
): string | null {
  if (block.type === 'callout') {
    if (block.state === 'missing' && !block.data && !block.title) return t('blocks.missingData');
    return null;
  }
  if (block.state === 'missing' && !block.data) {
    return t('blocks.missingData');
  }
  const data = block.data ?? {};
  switch (block.type) {
    case 'stats': {
      // A card of dashes says nothing; a stats block with no value at all folds to the one-line notice.
      const items = (data as StatsBlockData).items ?? [];
      return items.every(item => item.state === 'missing' || item.value === null || item.value === undefined)
        ? t('blocks.missingData')
        : null;
    }
    case 'ranking': {
      const rank = data as RankingBlockData;
      if (isRcaRanking(rank)) {
        // A scoped finding needs its scope alongside it, even when there are no candidates.
        if (rank.scope_unverified || rank.scoped || rank.ambiguous_scope?.length) return null;
        const verdict = rcaVerdictText(rank, tInv);
        if (verdict) return verdict;
        if ((rank.items?.length ?? 0) === 0 && rank.verdict !== 'insufficient_baseline') {
          return rank.verdict === undefined ? t('blocks.missingData') : tInv('noCandidates');
        }
        return null;
      }
      return (rank.items?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    }
    case 'table': {
      const tbl = data as TableBlockData;
      return !tbl.columns?.length || !tbl.rows?.length ? t('blocks.emptyTable') : null;
    }
    case 'timeline':
      return ((data as TimelineBlockData).events?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'topology':
      return ((data as TopologyBlockData).nodes?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'waterfall':
      return ((data as WaterfallBlockData).rows?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'log_excerpt':
      return ((data as LogExcerptBlockData).lines?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'checklist':
      return ((data as ChecklistBlockData).items?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'action_list':
      return ((data as ActionListBlockData).items?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'evidence':
      return ((data as EvidenceBlockData).rows?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'kv':
      return ((data as KvBlockData).pairs?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'comparison':
      return ((data as ComparisonBlockData).items?.length ?? 0) === 0 ? t('blocks.missingData') : null;
    case 'text':
      return !(data as TextBlockData).body?.trim() ? t('blocks.missingData') : null;
    case 'chart':
    case 'sparkline': {
      if (block.state === 'missing') return t('blocks.missingData');
      const chart = data as ChartBlockData;
      const hasSeries = (chart.series ?? []).some(s => s.points.some(([, v]) => v !== null && !Number.isNaN(v)));
      const hasOther =
        (chart.categories?.length ?? 0) > 0 ||
        (chart.slices?.length ?? 0) > 0 ||
        (chart.points?.length ?? 0) > 0 ||
        (chart.links?.length ?? 0) > 0 ||
        Boolean(chart.field);
      return hasSeries || hasOther ? null : t('blocks.missingData');
    }
    case 'visual_canvas':
      return hasVisualCanvasContent(data as VisualCanvasBlockData) ? null : t('blocks.missingData');
    case 'compare_card':
      return hasCompareCardContent(data as CompareCardBlockData) ? null : t('blocks.missingData');
    case 'what_if':
      return hasWhatIfContent(data as WhatIfBlockData) ? null : t('blocks.missingData');
    default:
      return null;
  }
}

export function BlockBody({
  block,
  compact,
  preview,
  staticMode,
  chartMode,
  frozen,
  figure,
  onChartModeChange,
}: {
  block: ResolvedBlock;
  compact?: boolean;
  preview?: boolean;
  staticMode?: boolean;
  chartMode?: 'chart' | 'table';
  frozen?: boolean;
  figure?: FrozenFigure;
  onChartModeChange?: (mode: 'chart' | 'table') => void;
}) {
  const { t } = useTranslation('reports');
  if (block.state === 'missing' && !block.data) {
    return <p className="m-0 text-[13px] text-dim">{t('blocks.missingData')}</p>;
  }
  const data = block.data ?? {};
  switch (block.type) {
    case 'stats':
      return <StatsBlock data={data as StatsBlockData} subject={block.subject} compact={compact} />;
    case 'callout':
      return (
        <CalloutBlock
          title={block.title}
          data={data as CalloutBlockData}
          refs={block.refs}
          interpolations={block.title_key ? undefined : block.interpolations}
        />
      );
    case 'kv':
      return <KvBlock data={data as KvBlockData} interpolations={block.interpolations} />;
    case 'checklist':
      return <ChecklistBlock refutation={block.key === 'verification'} data={data as ChecklistBlockData} interpolations={block.interpolations} />;
    case 'text':
      return <TextBlock data={data as TextBlockData} refs={block.refs} interpolations={block.interpolations} />;
    case 'comparison':
      return <ComparisonBlock data={data as ComparisonBlockData} />;
    case 'action_list':
      return <ActionListBlock data={data as ActionListBlockData} interpolations={block.interpolations} />;
    case 'scorecard':
      return <ScorecardBlock data={data as ScorecardBlockData} />;
    case 'evidence':
      return <EvidenceBlock data={data as EvidenceBlockData} />;
    case 'table':
      if (figure && chartMode !== 'table') {
        return <FrozenFigureBlock block={block} figure={figure} staticMode={staticMode || preview} />;
      }
      return <>
        {!figure && (data as { figure?: unknown }).figure != null &&
          !isTableOnlyFrozenFigure((data as { figure?: unknown }).figure) &&
          !isExportedCanvasSummary((data as { figure?: unknown }).figure) &&
          <p role="status" className="mb-2 mt-0 text-xs text-muted">{t('assistant:a2ui.ops.unavailable')}</p>}
        <TableBlock data={data as TableBlockData} blockKey={block.key} truncated={block.truncated} />
      </>;
    case 'ranking':
      return <RankingBlock data={data as RankingBlockData} />;
    case 'timeline':
      return <TimelineBlock data={data as TimelineBlockData} />;
    case 'topology':
      return <TopologyBlock data={data as TopologyBlockData} />;
    case 'waterfall':
      return <WaterfallBlock data={data as WaterfallBlockData} truncated={block.truncated} />;
    case 'log_excerpt':
      return <LogExcerptBlock data={data as LogExcerptBlockData} truncated={block.truncated} />;
    case 'sparkline':
      return <SparklineBlock data={data as ChartBlockData} compact={compact} />;
    case 'chart':
      return (
        <ChartBlock
          data={data as ChartBlockData}
          blockKey={block.key}
          compact={compact}
          viewMode={chartMode}
          frozen={frozen}
          onViewModeChange={onChartModeChange}
          hideToolbar
          preview={preview}
          staticMode={staticMode}
        />
      );
    case 'visual_canvas':
      return <FrozenVisualCanvasBlock block={block} staticMode={Boolean(staticMode || preview)} />;
    case 'compare_card':
      return <FrozenCompareCardBlock block={block} />;
    case 'what_if':
      return <FrozenWhatIfBlock block={block} />;
    default:
      return null;
  }
}

export function PanelMoreMenu({
  block,
  groupKeys,
  getPanelEl,
  title,
  showChartToggle,
  chartMode,
  onChartModeChange,
}: {
  block: ResolvedBlock;
  groupKeys?: string[];
  getPanelEl: () => HTMLElement | null;
  title: string;
  showChartToggle?: boolean;
  chartMode?: 'chart' | 'table';
  onChartModeChange?: (mode: 'chart' | 'table') => void;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const toolLabel = useEvidenceToolLabel();
  const { exportMeta, timezone, sources, refIndexMap, onInspectRef } = usePageRenderContext();
  const [exporting, setExporting] = useState(false);

  const locator = exportMeta?.reportId && exportMeta.version && block.key
    ? { id: exportMeta.reportId, version: exportMeta.version, key: block.key } : null;
  const validRefs = [...new Set((block.refs ?? []).filter(ref => ref && !ref.startsWith('workflow_step:')))];

  const runExport = async (format: PanelExportFormat) => {
    if (exporting) return;
    setExporting(true);
    try {
      const { exportPanel } = await import('../exportPanel');
      const outcome = await exportPanel(
        block,
        exportMeta?.reportId ? null : getPanelEl(),
        format,
        {
          ...(exportMeta ?? {}),
          timezone: exportMeta?.timezone ?? timezone,
        },
        {
          title,
          chartMode,
          groupKeys,
          unavailable: t('export.exportFailed'),
          resolveSliceLabel,
          legendLabels: {
            series: t('chart.legend.series'),
            last: t('chart.legend.last'),
            peak: t('chart.legend.peak'),
            avg: t('chart.legend.avg'),
          },
        },
      );
      toast({
        title: outcome === 'copied' ? t('export.panelCopied') : t('export.panelDownloaded'),
        tone: 'ok',
      });
    } catch (err) {
      toast({
        title: err instanceof Error ? err.message : t('export.exportFailed'),
        tone: 'bad',
      });
    } finally {
      setExporting(false);
    }
  };

  return (
    <span className="print:hidden" data-export-hide="">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <IconButton label={t('blocks.moreMenu')} disabled={exporting}>
            {exporting ? <Spinner size={12} /> : <MoreHorizontal size={14} aria-hidden />}
          </IconButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-64">
          {locator && (
            <DropdownMenuItem className="gap-2.5 py-2" onSelect={() => askAboutTrends([{
              kind: 'report', report: locator, key: JSON.stringify(['report', locator]),
              label: title || block.key, detail: '#' + locator.id + ' · v' + locator.version,
            }])}>
              <AskIcon size={14} aria-hidden className="shrink-0 text-accent-fg" />
              {t('ui:assistant.ask')}
            </DropdownMenuItem>
          )}
          {showChartToggle && onChartModeChange && (
            <>
              <DropdownMenuItem
                className="gap-2.5 py-2"
                onSelect={() => onChartModeChange(chartMode === 'table' ? 'chart' : 'table')}
              >
                {chartMode === 'table' ? (
                  <BarChart3 size={14} aria-hidden className="shrink-0 text-muted" />
                ) : (
                  <TableIcon size={14} aria-hidden className="shrink-0 text-muted" />
                )}
                <span>{chartMode === 'table' ? t('chart.showChart') : t('chart.showTable')}</span>
              </DropdownMenuItem>
              <DropdownMenuSeparator />
            </>
          )}
          <DropdownMenuItem className="items-start gap-2.5 py-2" onSelect={() => void runExport('clipboard-png2x')}>
            <Copy size={14} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
            <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
              <span className="font-medium">{t('export.panelCopy')}</span>
              <span className="text-[11px] text-dim">{t('export.panelCopyHint')}</span>
            </div>
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem className="items-start gap-2.5 py-2" onSelect={() => void runExport('png-2x')}>
            <Image size={14} aria-hidden className="mt-0.5 shrink-0 text-muted" />
            <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
              <span>{t('export.panelPng2x')}</span>
              <span className="text-[11px] text-dim">{t('export.panelPng2xHint')}</span>
            </div>
          </DropdownMenuItem>
          <DropdownMenuItem className="items-start gap-2.5 py-2" onSelect={() => void runExport('png-3x')}>
            <Image size={14} aria-hidden className="mt-0.5 shrink-0 text-muted" />
            <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
              <span>{t('export.panelPng3x')}</span>
              <span className="text-[11px] text-dim">{t('export.panelPng3xHint')}</span>
            </div>
          </DropdownMenuItem>
          <DropdownMenuItem className="items-start gap-2.5 py-2" onSelect={() => void runExport('svg')}>
            <FileCode size={14} aria-hidden className="mt-0.5 shrink-0 text-muted" />
            <div className="flex min-w-0 flex-col gap-0.5 leading-tight">
              <span>{t('export.panelSvg')}</span>
              <span className="text-[11px] text-dim">{t('export.panelSvgHint')}</span>
            </div>
          </DropdownMenuItem>
          {validRefs.length > 0 && (
            <>
              <DropdownMenuSeparator />
              <div className="px-2 py-1 text-[11px] font-medium text-dim">
                {t('blocks.sourcesMenuTitle', { count: validRefs.length })}
              </div>
              {validRefs.slice(0, 8).map((ref, idx) => {
                const meta = sources.get(ref);
                const indexNum = refIndexMap?.get(ref) ?? idx + 1;
                const inspect = referenceAction(ref, meta, onInspectRef);
                return (
                  <DropdownMenuItem
                    key={ref}
                    disabled={!inspect}
                    onSelect={inspect}
                    className="gap-2 py-1.5 text-[12px]"
                  >
                    <span className="shrink-0 font-semibold tabular-nums text-accent-fg">{`[${indexNum}]`}</span>
                    <span className="shrink-0 font-mono text-[11px] text-fg">{ref}</span>
                    {meta?.kind && <span className="min-w-0 truncate text-[11px] text-dim">{toolLabel(meta.kind)}</span>}
                  </DropdownMenuItem>
                );
              })}
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </span>
  );
}

function GrafanaExploreLink({ url }: { url: string }) {
  const { t } = useTranslation('reports');
  const label = t('chart.openInGrafana');
  return (
    <span className="print:hidden" data-export-hide="">
      <Tooltip content={label}>
        <a
          href={url}
          target="_blank"
          rel="noopener noreferrer"
          aria-label={label}
          className="motion-fast inline-flex size-7 items-center justify-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
        >
          <ExternalLink size={14} aria-hidden />
        </a>
      </Tooltip>
    </span>
  );
}

// The cell is handed over as a custom property and applied by a container query, so a card can never
// sit in a twelve-column cell while the grid itself has already dropped to one column.
const placedClass = '@[720px]/dash:[grid-area:var(--dash-area)]';

export function PageBlockCard({
  block,
  compact = false,
  preview = false,
  staticMode = false,
  spanCols,
  placement,
  stretch = false,
  openRequest = 0,
  investigation = false,
  editContext,
}: {
  block: ResolvedBlock;
  compact?: boolean;
  preview?: boolean;
  staticMode?: boolean;
  spanCols?: number | null;
  /** Explicit grid cell, set once the dashboard has been measured; before that the card flows by its span class. */
  placement?: CSSProperties;
  stretch?: boolean;
  openRequest?: number;
  investigation?: boolean;
  editContext?: { controller: CanvasEditController; index: number; total: number };
}) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca', useSuspense: false });
  const { sources, timezone, reading, exportMeta } = usePageRenderContext();
  const figure = useMemo(() => block.type === 'table' && block.data
    ? readFrozenFigure(block.data as TableBlockData) : undefined, [block.type, block.data]);
  const gapItems = investigation && block.type === 'checklist' && block.key === 'gaps'
    ? (block.data as ChecklistBlockData | undefined)?.items : undefined;
  const [foldState, setFoldState] = useState(() => ({
    request: 0,
    open: !block.fold || Boolean(gapItems && gapItems.length <= 3 && gapItems.some(item => item.result !== 'pass')),
  }));
  const open = openRequest !== foldState.request || foldState.open;
  const [tableRequest, setTableRequest] = useState<number>();
  const chartMode = tableRequest === openRequest ? 'table' : 'chart';
  const setChartMode = (mode: 'chart' | 'table') => setTableRequest(mode === 'table' ? openRequest : undefined);
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const bodyId = useId();

  const evidence = investigation && block.fold && block.type === 'evidence' ? block.data as EvidenceBlockData | undefined : undefined;
  const evidenceSummary = evidenceBreakdown(evidence)
    .filter(({ state }) => state !== 'normal' && state !== 'ok')
    .map(({ state, count }) => [t(`evidence.state.${state}`), count].join(' '));
  const timeline = investigation && !staticMode && block.type === 'timeline' ? (block.data as TimelineBlockData | undefined)?.events : undefined;
  const countLabel = timeline ? String(timeline.filter(event => !isQueryBoundary(event)).length)
    : evidenceSummary.length && evidence?.total ? t('deck.tableRowsCount', { count: evidence.total }) : blockCountLabel(block);
  const checklistSummary = (() => {
    if (block.type !== 'checklist' || block.key === 'verification') return null;
    const items = ((block.data ?? {}) as ChecklistBlockData).items ?? [];
    if (items.length === 0) return null;
    const passed = items.filter(i => i.result === 'pass').length;
    if (gapItems && passed < items.length) {
      return { label: t('detail.unresolved', { count: items.length - passed }), toneClass: 'text-warn' };
    }
    const failed = items.filter(i => i.result === 'fail').length;
    return {
      label: t('checklist.passedSummary', { passed, total: items.length }),
      toneClass: failed > 0 ? 'text-bad' : passed === items.length ? 'text-ok' : 'text-dim',
    };
  })();
  const colClass =
    spanCols === null
      ? ''
      : (spanCols && colSpanClass[spanCols]) || colSpanClass[widthCols[block.width] ?? 12];

  const editDraft = editContext?.controller.draft.byKey[block.key];
  const isEditing = Boolean(editContext && editDraft);
  const blockValidation = editContext?.controller.validation?.invalidBlocks[block.key];
  const titleInvalid = Boolean(
    isEditing &&
      editDraft &&
      (editContext?.controller.validation ? blockValidation?.title : hasForbiddenInlineChars(editDraft.title)),
  );
  const takeawayInvalid = Boolean(
    isEditing &&
      editDraft &&
      (editContext?.controller.validation ? blockValidation?.takeaway : hasForbiddenInlineChars(editDraft.takeaway)),
  );
  const dragProps = editContext ? {
    draggable: true,
    onDragStart: () => editContext.controller.setDraggingKey(block.key),
    onDragEnd: () => editContext.controller.setDraggingKey(null),
    onDragOver: (e: React.DragEvent) => e.preventDefault(),
    onDrop: (e: React.DragEvent) => {
      e.preventDefault();
      if (editContext.controller.draggingKey) {
        editContext.controller.reorderBlocks(editContext.controller.draggingKey, block.key);
        editContext.controller.setDraggingKey(null);
      }
    },
  } : undefined;

  if (isEditing && editContext && editDraft?.hidden) {
    const label = editDraft.title || block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type });
    return <HiddenBlockStrip block={block} label={label} colClass={colClass} dragProps={dragProps} onShow={() => editContext.controller.updateBlock(block.key, { hidden: false })} />;
  }

  // Callout without fold renders directly as its own styled banner without double card chrome.
  if (block.type === 'callout' && !isEditing && (!block.fold || staticMode)) {
    return (
      <div className={cx('report-block-card flex flex-col', colClass, placement && placedClass)} style={placement} data-block-type={block.type} data-block-key={block.key} tabIndex={-1}>
        <BlockBody block={block} compact={compact} preview={preview} staticMode={staticMode} />
      </div>
    );
  }

  const reference = referenceTopologyLabel(block, ref => sources.get(ref)?.meta, (key, params) => t(key, params ?? {}), timezone);
  const displayType = figure ? {
    Topology: 'topology', Diagram: 'topology', Stat: 'stats', Steps: 'action_list',
    Timeline: 'timeline', KeyValue: 'kv', OpsView: 'evidence', VisualCanvas: 'table',
  }[figure.component] : block.type;
  const heading = investigation && block.title_key === 'pages.stats.gaps' ? t('detail.evidenceGaps')
    : investigation && block.title_key === 'pages.stats.evidence' ? t('blocks.defaultTitle.evidence')
    : reference?.title ?? (block.title || t(`blocks.defaultTitle.${displayType}`, { defaultValue: block.type }));
  const titleInterpolations = reference || block.title_key ? undefined : block.interpolations;
  const referenceNote = reference && <p className="mt-0 mb-2 text-[13px] leading-5 text-muted">{reference.note}</p>;
  const emptyNotice = !block.fold ? getEmptyBlockNotice(block, t, tInv) : null;
  if (emptyNotice) {
    const rank = block.type === 'ranking' ? block.data as RankingBlockData | undefined : undefined;
    const verdictNote = rank ? rcaVerdictNote(rank) : null;
    const showScope = rank && (rank.blind_spots?.length || rank.affected?.length);
    const noticeTitle = showScope && !block.title ? tInv('analysisTitle') : heading;
    return (
      <section
        tabIndex={investigation || exportMeta ? -1 : undefined}
        aria-label={noticeTitle}
        data-block-type={block.type}
        data-block-key={block.key}
        className={cx('flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1 px-0.5 text-[13px] leading-5 text-muted', colClass, placement && placedClass)}
        style={placement}
      >
        <span className="font-medium text-fg/85">
          <InterpolatedText text={noticeTitle} interpolations={titleInterpolations} at="title" />
        </span>
        <span>{emptyNotice}</span>
        {showScope ? <RcaScope data={rank} staticMode={staticMode} /> : null}
        <RefChips refs={block.refs} />
        {verdictNote && <span className={cx('basis-full text-[12px] text-dim', staticMode ? 'break-words' : 'truncate')} title={verdictNote}>{verdictNote}</span>}
      </section>
    );
  }
  const folded = Boolean(block.fold) && !staticMode;
  const display = block.refs?.map(ref => sources.get(ref)).find(src => src?.kind === 'show_ui');
  const frozen = (block.type === 'chart' || figure) && display;
  const provenance = display && (
    <p className="m-0 mb-2 text-xs leading-5 text-muted tabular-nums [overflow-wrap:anywhere]">
      {frozenSourceNote(display.meta, (key, params) => t(key, params ?? {}))}
    </p>
  );
  const showChartToggle = block.type === 'chart' && !frozen && !folded && !preview && !staticMode;
  const replay = frozen && block.data != null && !preview && !staticMode && (
    <span data-export-hide="" className="inline-flex shrink-0 items-center gap-1 text-xs text-muted print:hidden">
      <span title={formatAbsDateTime(frozen.meta?.captured_at, timezone)}>{t('chart.snapshot')}</span>
      <IconButton label={t(chartMode === 'table' ? 'chart.showChart' : 'chart.showTable')} aria-pressed={chartMode === 'table'}
        onClick={() => setChartMode(chartMode === 'table' ? 'chart' : 'table')}>
        {chartMode === 'table' ? <BarChart3 size={14} aria-hidden /> : <TableIcon size={14} aria-hidden />}
      </IconButton>
    </span>
  );
  const chart = block.type === 'chart' || block.type === 'sparkline' ? block.data as ChartBlockData | undefined : undefined;
  // Only the primary series identifies the cited query. Other refs may supply thresholds or events.
  const queryRef = investigation && chart && block.refs?.[0]?.replace(/^prom:/, '');
  const chartEvidence = queryRef && sources.get(queryRef)?.evidence ? queryRef : undefined;
  const openRecord = chartEvidence && sources.get(chartEvidence)?.openRecord;
  const recordLink = openRecord && (
    <span data-export-hide="" className="print:hidden">
      <IconButton label={`${t('blocks.openRecord')} · ${chartEvidence}`} onClick={openRecord}>
        <FileText size={14} aria-hidden />
      </IconButton>
    </span>
  );
  const coverageHint = chart?.coverage && <ChartCoverageHint data={chart} staticMode={staticMode || preview} />;
  const exploreUrl = block.type === 'chart' && !frozen && !reading && !preview && !staticMode ? safeExploreUrl(chart?.explore_url) : null;

  return (
    <section
      {...dragProps}
      aria-label={heading}
      data-block-type={block.type}
      data-block-key={block.key}
      tabIndex={investigation || exportMeta ? -1 : undefined}
      data-dash-span={typeof spanCols === 'number' && !folded ? spanCols : undefined}
      style={placement}
      className={cx(
        'report-block-card flex min-w-0 flex-col rounded-lg border border-line bg-panel',
        isEditing && 'ring-1 ring-accent/25 transition-[box-shadow,border-color] motion-fast',
        editContext?.controller.draggingKey === block.key && 'opacity-55 ring-2 ring-accent',
        stretch && 'h-full',
        colClass,
        placement && placedClass,
      )}
    >
      {isEditing && editContext && editDraft && (
        <BlockEditChrome block={block} draft={editDraft} index={editContext.index} total={editContext.total} controller={editContext.controller} />
      )}
      {folded && !isEditing ? (
        <>
          <button
            type="button"
            aria-expanded={open}
            aria-controls={bodyId}
            onClick={() => setFoldState({ request: openRequest, open: !open })}
            className="motion-fast flex w-full items-center gap-2 px-4 py-2.5 text-left transition-colors hover:bg-panel-2/40"
          >
            <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
            <span className="min-w-0 flex-1 truncate text-[14px] font-semibold leading-5 text-fg">
              <InterpolatedText text={heading} interpolations={titleInterpolations} at="title" />
            </span>
            {checklistSummary ? (
              <span className={cx('text-[12px] font-medium tabular-nums lining-nums', checklistSummary.toneClass)}>
                {checklistSummary.label}
              </span>
            ) : (
              countLabel && (
                <span className={evidenceSummary.length ? 'flex max-w-[65%] flex-wrap justify-end gap-x-3 text-xs tabular-nums text-muted' : 'text-[12px] tabular-nums lining-nums text-dim'}>
                  {evidenceSummary.length > 0 && <span>{evidenceSummary.join(' · ')}</span>}
                  <span>{countLabel}</span>
                </span>
              )
            )}
            {block.truncated && <Badge tone="neutral">{t('blocks.truncated')}</Badge>}
          </button>
          <Expand open={open} id={bodyId}>
            <div className={investigation ? 'pb-3' : 'border-t border-line px-4 py-3'}>
              {referenceNote}
              {provenance}
              {exportMeta?.reportId && block.takeaway && block.takeaway !== heading &&
                <p className="mb-2 text-[13px] leading-5 text-muted [overflow-wrap:anywhere]">{block.takeaway}</p>}
              {(replay || coverageHint || exploreUrl || chartEvidence) && (
                <div className="mb-1 flex items-center justify-end gap-1.5">
                  {chartEvidence && !preview && <RefChips compact direct refs={[chartEvidence]} />}
                  {recordLink}
                  {replay}
                  {coverageHint}
                  {exploreUrl && <GrafanaExploreLink url={exploreUrl} />}
                </div>
              )}
              <BlockBody block={block} compact={compact} preview={preview} staticMode={staticMode}
                frozen={!!frozen} figure={figure} chartMode={chartMode} onChartModeChange={setChartMode} />
            </div>
          </Expand>
        </>
      ) : (
        <>
          <div className="flex flex-col border-b border-line px-4 py-2.5">
            <div className="flex items-center gap-2">
              {isEditing && editContext && editDraft ? (
                <input
                  type="text"
                  value={editDraft.title}
                  onChange={e => editContext.controller.updateBlock(block.key, { title: e.target.value })}
                  aria-label={t('canvasEdit.titleInputLabel')}
                  aria-invalid={titleInvalid || undefined}
                  placeholder={heading}
                  className={cx(
                    'min-w-0 flex-1 rounded border px-1.5 py-0.5 text-[14px] font-semibold leading-5 text-fg transition-colors motion-fast focus:bg-field focus:outline-none',
                    titleInvalid
                      ? 'border-bad bg-bad-soft/20 focus:border-bad'
                      : 'border-transparent bg-transparent hover:border-line focus:border-accent',
                  )}
                />
              ) : (
                <h2 className="m-0 min-w-0 flex-1 truncate text-[14px] font-semibold leading-5 text-fg">
                  <InterpolatedText text={heading} interpolations={titleInterpolations} at="title" />
                  {chartEvidence && !preview && <RefChips compact direct refs={[chartEvidence]} />}
                </h2>
              )}
              {coverageHint}
              {checklistSummary ? (
                <span className={cx('text-[12px] font-medium tabular-nums lining-nums', checklistSummary.toneClass)}>
                  {checklistSummary.label}
                </span>
              ) : (
                countLabel && <span className="text-[12px] tabular-nums lining-nums text-dim">{countLabel}</span>
              )}
              {block.truncated && (
                staticMode ? (
                  <Badge tone="neutral">{t('blocks.truncated')}</Badge>
                ) : (
                  <Tooltip content={t('blocks.truncatedHint')}>
                    <span tabIndex={0} className="inline-flex"><Badge tone="neutral">{t('blocks.truncated')}</Badge></span>
                  </Tooltip>
                )
              )}
              {recordLink}
              {replay}
              {exploreUrl && <GrafanaExploreLink url={exploreUrl} />}
              {!reading && !preview && !staticMode && (
                <PanelMoreMenu
                  block={block}
                  getPanelEl={() => bodyRef.current}
                  title={heading}
                  showChartToggle={showChartToggle}
                  chartMode={chartMode}
                  onChartModeChange={setChartMode}
                />
              )}
            </div>
            {titleInvalid && (
              <p role="alert" data-canvas-field-error="title" className="m-0 mt-1 px-1.5 text-[11px] font-medium leading-4 text-bad-text">
                {t('canvasEdit.forbiddenCharsHint')}
              </p>
            )}
          </div>
          <div
            ref={bodyRef}
            data-dash-body=""
            className={cx(
              stretch && 'flex-1',
              compact ? 'p-3' : 'p-4',
              // A small graph sits centred in a card stretched to its row instead of clinging to the top.
              stretch && block.type === 'topology' && 'flex flex-col justify-center',
            )}
          >
            {/* Never stretched, so its height is the card's natural content height whatever row it sits in. */}
            <div data-dash-natural="" className="min-w-0">
              {referenceNote}
              {provenance}
              {isEditing && editContext && editDraft ? (
                <div className="mb-2.5 flex flex-col gap-1">
                  <input
                    type="text"
                    value={editDraft.takeaway}
                    onChange={e => editContext.controller.updateBlock(block.key, { takeaway: e.target.value })}
                    aria-label={t('canvasEdit.takeawayInputLabel')}
                    aria-invalid={takeawayInvalid || undefined}
                    placeholder={t('canvasEdit.takeawayPlaceholder')}
                    className={cx(
                      'w-full rounded border px-2.5 py-1 text-xs leading-5 transition-colors motion-fast placeholder:text-dim focus:outline-none',
                      takeawayInvalid
                        ? 'border-bad bg-bad-soft/20 text-fg focus:border-bad'
                        : 'border-line/70 bg-field/60 text-muted focus:border-accent focus:text-fg',
                    )}
                  />
                  {takeawayInvalid && (
                    <p role="alert" data-canvas-field-error="takeaway" className="m-0 px-0.5 text-[11px] font-medium leading-4 text-bad-text">
                      {t('canvasEdit.forbiddenCharsHint')}
                    </p>
                  )}
                </div>
              ) : (
                exportMeta?.reportId && block.takeaway && block.takeaway !== heading &&
                  <p className="mb-2 text-[13px] leading-5 text-muted [overflow-wrap:anywhere]">{block.takeaway}</p>
              )}
              <BlockBody
                block={block}
                compact={compact}
                preview={preview}
                staticMode={staticMode}
                frozen={!!frozen}
                figure={figure}
                chartMode={chartMode}
                onChartModeChange={setChartMode}
              />
            </div>
          </div>
        </>
      )}
    </section>
  );
}
