import type { TFunction } from 'i18next';
import { AlertTriangle, BarChart3, CheckCircle2, ChevronRight, Copy, ExternalLink, FileCode, FileText, HelpCircle, Image, Lock, MoreHorizontal, Table as TableIcon, XCircle } from 'lucide-react';
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type RefObject } from 'react';
import { flushSync } from 'react-dom';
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
import { readChartTheme } from '../../../ui/chart/theme';
import { cx } from '../../../ui/cx';
import { CandidateLink, RcaScope } from '../../investigate/RcaEvidence';
import { NextCheck } from '../../investigate/NextCheck';
import { rcaVerdictNote, rcaVerdictText } from '../../investigate/rcaVerdict';
import { evidenceBreakdown, formatAbsDateTime, formatMetricValue, referenceTopologyLabel } from '../format';
import { cleanReportConclusion, extractEvidenceRefText, formatVerificationNotice, investigationVerdictKey, legacySignalLabel, useEvidenceFinding, useEvidenceToolLabel, usePageLabels } from '../labels';
import type { PanelExportFormat } from '../exportPanel';
import type { PrerenderedChart } from './chart/ssrChart';
import {
  actionKind,
  ActionListBlock,
  blockCountLabel,
  CalloutBlock,
  ChecklistBlock,
  ComparisonBlock,
  EvidenceBlock,
  isPlainStatsBand,
  isSeriesRollupItems,
  KvBlock,
  ScorecardBlock,
  SeriesMetricCard,
  StatsBlock,
  TableBlock,
  TextBlock,
} from './CoreBlocks';
import { reportSvgTheme } from './chart/reportChartTheme';
import { resolveLineSeriesVisuals, resolveQueryWindow, safeExploreUrl } from './chart/buildOption';
import { ReportOutline } from './ReportOutline';
import { hasPhaseTimeline } from './phaseModel';
import { ChartCoverageHint } from './chart/ChartCoverageHint';
import { dashTier, isChartBlockDegraded, packDashboardBlocks, widthCols, type DashMetrics, type PackedBlock } from './dashLayout';
import { InterpolatedText, PageRenderContext, RefChips, referenceAction, SafeMarkdown, usePageRenderContext, type RefSourceMeta, type TimelineLink } from './RichText';
import {
  ChartBlock,
  isQueryBoundary,
  LogExcerptBlock,
  RankingBlock,
  SparklineBlock,
  TimelineBlock,
  TopologyBlock,
  WaterfallBlock,
} from './VisualBlocks';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  EvidenceBlockData,
  EvidenceRowData,
  Interpolation,
  KvBlockData,
  LogExcerptBlockData,
  PageSnapshot,
  PanelExportMeta,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ResolvedField,
  ScorecardBlockData,
  SnapshotSource,
  SnapshotWarning,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TimelineEvent,
  TopologyBlockData,
  WaterfallBlockData,
} from '../types';

const colSpanClass: Record<number, string> = {
  12: '@[720px]/dash:col-span-12',
  8: '@[720px]/dash:col-span-8',
  6: '@[720px]/dash:col-span-6',
  4: '@[720px]/dash:col-span-4',
};

function getEmptyBlockNotice(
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
      const isRca = rank.verdict !== undefined || (rank.items ?? []).some(item => 'ranks' in item || 'object' in item);
      if (isRca) {
        const verdict = rcaVerdictText(rank, tInv);
        if (verdict) return verdict;
        if ((rank.items?.length ?? 0) === 0 && !(rank.ambiguous_scope?.length) && rank.verdict !== 'insufficient_baseline') {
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
    default:
      return null;
  }
}

function BlockBody({
  block,
  compact,
  preview,
  staticMode,
  chartMode,
  frozen,
  onChartModeChange,
}: {
  block: ResolvedBlock;
  compact?: boolean;
  preview?: boolean;
  staticMode?: boolean;
  chartMode?: 'chart' | 'table';
  frozen?: boolean;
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
      return <TableBlock data={data as TableBlockData} blockKey={block.key} truncated={block.truncated} />;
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
    default:
      return null;
  }
}

function PanelMoreMenu({
  block,
  getPanelEl,
  title,
  showChartToggle,
  chartMode,
  onChartModeChange,
}: {
  block: ResolvedBlock;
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

  const validRefs = [...new Set((block.refs ?? []).filter(ref => ref && !ref.startsWith('workflow_step:')))];

  const runExport = async (format: PanelExportFormat) => {
    if (exporting) return;
    setExporting(true);
    try {
      const { exportPanel } = await import('../exportPanel');
      const outcome = await exportPanel(
        block,
        getPanelEl(),
        format,
        {
          ...(exportMeta ?? {}),
          timezone: exportMeta?.timezone ?? timezone,
        },
        {
          title,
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

/** Height a card needs for its own content, with whatever its row stretched it by taken back out. */
function naturalCardHeight(card: HTMLElement): number {
  const natural = card.querySelector<HTMLElement>(':scope > [data-dash-body] > [data-dash-natural]');
  const body = natural?.parentElement;
  if (!natural || !body) return card.offsetHeight;
  const style = getComputedStyle(body);
  const inner = body.clientHeight - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom);
  return card.offsetHeight - Math.max(0, inner - natural.offsetHeight);
}

// Sub-pixel rounding and font swaps move a card by a few px; that must not shuffle rows.
const MEASURE_NOISE_PX = 6;
// Estimates for cards not drawn yet follow the container width in steps, not on every pixel of a drag.
const WIDTH_STEP_PX = 24;
// Height-driven re-layouts allowed per width step. A re-layout can change the page height, a scrollbar
// can come or go with it and move every height again; the budget ends such a loop on a stable layout.
const RELAYOUT_BUDGET = 6;
const RELAYOUT_QUIET_MS = 400;

/**
 * Measures the dashboard: its container width, and the natural height of every card at the span
 * it is drawn at. The packer works from these, so rows follow what is on screen rather than a
 * guess, and re-pack when the container is resized or a card grows (a chart loads, a row opens).
 */
function useDashMetrics(
  rootRef: RefObject<HTMLElement | null>,
  enabled: boolean,
  blocks: readonly ResolvedBlock[],
): { metrics: DashMetrics | undefined; explicit: boolean; observe: () => (() => void) | undefined } {
  const heights = useRef(new Map<string, number>());
  const budget = useRef(RELAYOUT_BUDGET);
  const widthRef = useRef<number | null>(null);
  const lastRelayout = useRef(0);
  const touched = useRef(false);
  const [state, setState] = useState<{ width: number; version: number } | null>(null);

  // Heights belong to the content they were measured on.
  useLayoutEffect(() => {
    heights.current = new Map();
    budget.current = RELAYOUT_BUDGET;
    touched.current = false;
  }, [blocks]);

  const measure = useCallback((beforePaint = false) => {
    const root = rootRef.current;
    if (!root) return;
    const width = root.clientWidth;
    if (width === 0) return;
    // An observer reports between layout and paint: committing there keeps a half-arranged frame off screen.
    const commit = (update: () => void) => (beforePaint ? flushSync(update) : update());
    const tier = dashTier(width);
    let changed = false;
    if (tier !== 'narrow') {
      root.querySelectorAll<HTMLElement>('[data-dash-span]').forEach(card => {
        const id = `${tier}:${card.dataset.blockKey}:${card.dataset.dashSpan}`;
        const height = naturalCardHeight(card);
        const known = heights.current.get(id);
        if (known === undefined || Math.abs(known - height) > MEASURE_NOISE_PX) {
          heights.current.set(id, height);
          changed = true;
        }
      });
    }
    const last = widthRef.current;
    const moved = last === null || dashTier(last) !== tier || Math.abs(last - width) >= WIDTH_STEP_PX;
    if (moved) {
      widthRef.current = width;
      budget.current = RELAYOUT_BUDGET;
      touched.current = false;
      commit(() => setState(prev => ({ width, version: (prev?.version ?? 0) + 1 })));
    } else if (changed && !touched.current) {
      // Cards that settle after load (a chart arriving) re-pack the rows; a loop would spend the
      // budget within a few frames and stop.
      const now = performance.now();
      if (now - lastRelayout.current > RELAYOUT_QUIET_MS) budget.current = RELAYOUT_BUDGET;
      if (budget.current <= 0) return;
      lastRelayout.current = now;
      budget.current -= 1;
      commit(() => setState(prev => (prev ? { width: prev.width, version: prev.version + 1 } : prev)));
    }
  }, [rootRef]);

  // Before paint, after every commit: the first layout a reader sees is already the measured one.
  useLayoutEffect(() => {
    if (enabled) measure();
  }, [enabled, measure, blocks]);

  const observe = useCallback(() => {
    const root = rootRef.current;
    if (!enabled || !root || typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(() => measure(true));
    observer.observe(root);
    root.querySelectorAll('[data-dash-natural]').forEach(el => observer.observe(el));
    // Once the reader works inside a card (opens a row, switches a chart to its table) the rows stay
    // where they are: the card grows in place and its neighbours stretch, nothing moves from under the
    // pointer. The next resize packs again from the heights as they then are.
    const grid = root.querySelector('.report-dash-grid');
    const touch = () => {
      touched.current = true;
    };
    grid?.addEventListener('pointerdown', touch, true);
    grid?.addEventListener('keydown', touch, true);
    return () => {
      observer.disconnect();
      grid?.removeEventListener('pointerdown', touch, true);
      grid?.removeEventListener('keydown', touch, true);
    };
  }, [enabled, measure, rootRef]);

  const metrics = useMemo<DashMetrics | undefined>(() => {
    if (!enabled || !state) return undefined;
    const tier = dashTier(state.width);
    if (tier === 'narrow') return undefined;
    return {
      width: state.width,
      measured: (key, span) => heights.current.get(`${tier}:${key}:${span}`),
    };
    // `version` stands for the contents of the height cache.
  }, [enabled, state]);

  return { metrics, explicit: metrics !== undefined, observe };
}

/**
 * Glides cards to their new cells when the rows are re-packed, so a resize across a breakpoint or a
 * card that grew reads as one movement instead of a jump. Only the position is animated; widths
 * follow the grid as usual.
 */
function useDashGlide(rootRef: RefObject<HTMLElement | null>, enabled: boolean, signature: string) {
  const cells = useRef(new Map<string, { left: number; top: number }>());
  const lastSignature = useRef(signature);
  const settled = useRef(false);

  // The first measured layout replaces the estimated one before anything is painted; nothing to glide from.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      settled.current = true;
    });
    return () => cancelAnimationFrame(frame);
  }, []);

  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!enabled || !root) return;
    const repacked = lastSignature.current !== signature;
    lastSignature.current = signature;
    const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    const next = new Map<string, { left: number; top: number }>();
    root.querySelectorAll<HTMLElement>('.report-dash-grid > [data-block-key]').forEach(card => {
      const key = card.dataset.blockKey ?? '';
      const cell = { left: card.offsetLeft, top: card.offsetTop };
      next.set(key, cell);
      const from = cells.current.get(key);
      if (!repacked || !settled.current || reduced || !from || typeof card.animate !== 'function') return;
      const dx = from.left - cell.left;
      const dy = from.top - cell.top;
      if (Math.abs(dx) + Math.abs(dy) < 2) return;
      card.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], {
        duration: 200,
        easing: 'cubic-bezier(0.2, 0, 0, 1)',
      });
    });
    cells.current = next;
  });
}

// The cell is handed over as a custom property and applied by a container query, so a card can never
// sit in a twelve-column cell while the grid itself has already dropped to one column.
const placedClass = '@[720px]/dash:[grid-area:var(--dash-area)]';

function gridPlacement({ row, col, rowSpan, span }: PackedBlock): CSSProperties {
  return { '--dash-area': `${row} / ${col} / span ${rowSpan} / span ${span}` } as CSSProperties;
}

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
}) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca', useSuspense: false });
  const { sources, timezone, reading, exportMeta } = usePageRenderContext();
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

  // Callout without fold renders directly as its own styled banner without double card chrome.
  if (block.type === 'callout' && (!block.fold || staticMode)) {
    return (
      <div className={cx('report-block-card flex flex-col', colClass, placement && placedClass)} style={placement} data-block-type={block.type} data-block-key={block.key} tabIndex={-1}>
        <BlockBody block={block} compact={compact} preview={preview} staticMode={staticMode} />
      </div>
    );
  }

  const reference = referenceTopologyLabel(block, ref => sources.get(ref)?.meta, (key, params) => t(key, params ?? {}), timezone);
  const heading = investigation && block.title_key === 'pages.stats.gaps' ? t('detail.evidenceGaps')
    : investigation && block.title_key === 'pages.stats.evidence' ? t('blocks.defaultTitle.evidence')
    : reference?.title ?? (block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type }));
  const titleInterpolations = reference || block.title_key ? undefined : block.interpolations;
  const referenceNote = reference && <p className="mt-0 mb-2 text-[13px] leading-5 text-muted">{reference.note}</p>;
  const emptyNotice = !block.fold ? getEmptyBlockNotice(block, t, tInv) : null;
  if (emptyNotice) {
    const rank = block.type === 'ranking' ? block.data as RankingBlockData | undefined : undefined;
    const verdictNote = rank ? rcaVerdictNote(rank) : null;
    const showScope = investigation && !staticMode && rank && (rank.blind_spots?.length || rank.affected?.length);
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
        {showScope ? <RcaScope data={rank} /> : null}
        <RefChips refs={block.refs} />
        {verdictNote && <span className="basis-full truncate text-[12px] text-dim" title={verdictNote}>{verdictNote}</span>}
      </section>
    );
  }
  const folded = Boolean(block.fold) && !staticMode;
  const frozen = block.type === 'chart' && block.refs?.map(ref => sources.get(ref)).find(src => src?.kind === 'show_ui');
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
      aria-label={heading}
      data-block-type={block.type}
      data-block-key={block.key}
      tabIndex={investigation || exportMeta ? -1 : undefined}
      data-dash-span={typeof spanCols === 'number' && !folded ? spanCols : undefined}
      style={placement}
      className={cx(
        'report-block-card flex min-w-0 flex-col rounded-lg border border-line bg-panel',
        stretch && 'h-full',
        colClass,
        placement && placedClass,
      )}
    >
      {folded ? (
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
                frozen={!!frozen} chartMode={chartMode} onChartModeChange={setChartMode} />
            </div>
          </Expand>
        </>
      ) : (
        <>
          <div className="flex items-center gap-2 border-b border-line px-4 py-2.5">
            <h2 className="m-0 min-w-0 flex-1 truncate text-[14px] font-semibold leading-5 text-fg">
              <InterpolatedText text={heading} interpolations={titleInterpolations} at="title" />
              {chartEvidence && !preview && <RefChips compact direct refs={[chartEvidence]} />}
            </h2>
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
              <BlockBody
                block={block}
                compact={compact}
                preview={preview}
                staticMode={staticMode}
                frozen={!!frozen}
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

const summaryStripeTone: Record<string, string> = {
  ok: 'border-l-ok',
  warn: 'border-l-warn',
  bad: 'border-l-bad',
  info: 'border-l-accent-fg',
};

const summaryPointDot: Record<string, string> = {
  ok: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
  info: 'bg-accent-fg',
};

function WarningsChip({ warnings, staticMode = false }: { warnings: SnapshotWarning[]; staticMode?: boolean }) {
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

const legacyPanelKeys: Record<string, string> = {
  'main:指标趋势': 'pages.panels.metricTrend',
  'signals:错误率与延迟': 'templates.titles.error-latency-dual-axis',
  'trend:趋势对比': 'templates.titles.trend-comparison',
  'ranking:TopN 排行': 'templates.titles.top-n-ranking',
  'heatmap:分布热力图': 'templates.titles.distribution-heatmap',
  'waterline:当前水位': 'pages.panels.waterline',
  'trend:容量趋势': 'pages.panels.capacityTrend',
  'comparison:变更前后': 'templates.titles.before-after',
  'evidence:前后依据': 'pages.panels.comparisonEvidence',
  'evidence:依据': 'blocks.defaultTitle.evidence',
  'chart-evidence:依据': 'blocks.defaultTitle.evidence',
  'conclusion:结论': 'blocks.defaultTitle.callout',
  'metrics:关键指标': 'blocks.defaultTitle.stats',
  'incidents:近 7 日事件': 'pages.panels.recentIncidents',
  'waterline:主机磁盘水位 Top 10': 'pages.panels.hostDiskTop',
  'services:服务健康': 'pages.panels.serviceHealth',
  'hosts:主机磁盘水位趋势': 'pages.panels.hostDiskTrend',
  'services:服务内存水位趋势': 'pages.panels.serviceMemoryTrend',
  'top:当前水位 Top 10': 'pages.panels.currentWaterlineTop',
  'forecast:14 日后预计水位 Top 10': 'pages.panels.forecastWaterlineTop',
  'progress:高危发现处置进度': 'pages.panels.remediationProgress',
  'findings:严重和高危发现': 'pages.panels.highRiskFindings',
};
const legacyMetricKeys: Record<string, string> = {
  最新值: 'latest', 峰值: 'peak', 平均值: 'average', 较首点变化: 'change',
  当前值: 'current', 显示项数: 'shownItems', 显示单元数: 'shownCells',
  显示点数: 'shownPoints', 最大值: 'maximum',
};
const legacySlotLabelKeys: Record<string, string> = {
  活跃告警: 'pages.briefSlots.alerts',
  未解决事件: 'pages.briefSlots.activeIncidents',
  待审批: 'pages.briefSlots.approvals',
  未处理严重发现: 'pages.slots.critical',
  未处理高危发现: 'pages.slots.high',
  本周已修复高危发现: 'pages.slots.fixed',
  本周已扫描主机: 'pages.slots.scanned',
};

/**
 * Localizes block titles, metric rollup labels, chart series labels, and legacy evidence rows.
 * Exported so Version Diff reuses the exact same block localization pipeline.
 */
export function localizeSnapshotBlocks(
  raw: ResolvedBlock[],
  warnings: SnapshotWarning[] | undefined,
  resolveLabel: ReturnType<typeof usePageLabels>['resolveLabel'],
  t: ReturnType<typeof useTranslation<'reports'>>['t'],
): ResolvedBlock[] {
  const rolls = new Map<string, { title?: string; value: ResolvedField }>();
  const localized = raw.map(block => {
    const legacyKey = legacyPanelKeys[`${block.key}:${block.title}`];
    const rollup = block.type === 'stats' && /-metrics-\d+$/.test(block.key);
    const title = block.title_key || legacyKey
      ? resolveLabel(block.title_key ?? legacyKey, block.title, block.title_params)
      : rollup && block.title
        ? block.title === '关键指标' ? t('blocks.defaultTitle.stats') : legacySignalLabel(block.title, resolveLabel)
        : block.title;
    let data = block.data;
    if (block.type === 'callout') {
      const callout = (data ?? {}) as CalloutBlockData;
      const points = callout.points?.map(point => cleanReportConclusion(point, warnings));
      if (points?.some((point, index) => point !== callout.points?.[index])) {
        return { ...block, title, data: { ...callout, points: points.filter(Boolean) }, interpolations: undefined };
      }
    }
    if (block.type === 'stats' && data && !rollup) {
      const stats = data as StatsBlockData;
      if (stats.items?.some(item => item.label && !item.label_key && legacySlotLabelKeys[item.label])) {
        data = {
          ...stats,
          items: stats.items.map(item => {
            const key = item.label && !item.label_key ? legacySlotLabelKeys[item.label] : undefined;
            return key ? { ...item, label_key: key } : item;
          }),
        };
      }
    }
    if (rollup && data) {
      const stats = data as StatsBlockData;
      const items = (stats.items ?? []).map(item => {
        const key = item.label && legacyMetricKeys[item.label];
        return key && !item.label_key ? { ...item, label_key: `pages.metrics.${key}` } : item;
      });
      data = { ...stats, items };
      const latest = items.find(item => item.pick === 'series.last' && item.state === 'ok');
      if (latest) rolls.set(latest.ref, { title, value: latest });
    }
    if ((block.type === 'chart' || block.type === 'sparkline') && data) {
      const chart = data as ChartBlockData;
      const legacyChart = Boolean(legacyKey || raw.some(card => card.type === 'stats' &&
        card.key.startsWith(`${block.key}-metrics-`) &&
        (card.data as StatsBlockData | undefined)?.items?.some(item => item.label && !!legacyMetricKeys[item.label] && !item.label_key)));
      if (chart.series?.some(series => series.label_key || legacyChart)) {
        data = {
          ...chart,
          series: chart.series.map(series => ({
            ...series,
            label: series.label_key
              ? resolveLabel(series.label_key, series.label, series.label_params)
              : legacyChart ? legacySignalLabel(series.label, resolveLabel) : series.label,
          })),
        };
      }
    }
    return { ...block, title, data };
  });
  return localized.map(block => {
    if (block.type !== 'evidence' || !block.data) return block;
    const data = block.data as EvidenceBlockData;
    const rows = data.rows?.map(row => {
      const roll = rolls.get(row.ref);
      if (row.finding || row.observation || row.tool !== 'query_promql' || !/^1 条序列，最新值 /.test(row.summary ?? '') || !roll) return row;
      return { ...row, observation: { ...roll.value, label: roll.title, label_key: undefined } };
    });
    return { ...block, data: { ...data, rows } };
  });
}

function splitPointPrefix(text: string): { prefix: string; sep: string; rest: string } | null {
  const m = /^([^:：\n]{2,18})([:：])\s*(.+)$/.exec(text.trim());
  if (!m) return null;
  if (/https?:\/\//i.test(m[1])) return null;
  return { prefix: m[1], sep: m[2], rest: m[3] };
}

function InvestigationReview({ blocks, gapCount, inconclusive, focusBlock }: {
  blocks: ResolvedBlock[];
  gapCount?: number;
  inconclusive: boolean;
  focusBlock: (key: string) => void;
}) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca', useSuspense: false });
  const formatFinding = useEvidenceFinding();
  const evidence = blocks.find(block => block.type === 'evidence');
  const data = evidence?.data as EvidenceBlockData | undefined;
  const states = evidenceBreakdown(data);
  const finding = data?.rows?.find(row => row.state === 'abnormal' && (row.finding || row.finding_key || row.observation));
  const ranking = blocks.find(block => block.key === 'candidates' && block.type === 'ranking')?.data as RankingBlockData | undefined;
  const candidates = ranking?.verdict === 'candidates' ? (ranking.items ?? []) as RcaCandidateItem[] : [];
  const verification = blocks.find(block => block.key === 'verification' && block.type === 'checklist')?.data as ChecklistBlockData | undefined;
  const checks = verification?.items ?? [];
  const refuted = checks.some(item => item.result === 'fail');
  const held = checks.filter(item => item.result === 'pass').length;
  const unknown = checks.filter(item => item.result === 'unknown').length;
  const gaps = blocks.find(block => block.key === 'gaps' && block.type === 'checklist');
  const actionBlock = blocks.find(block => block.key === 'actions' && block.type === 'action_list');
  const actions = (actionBlock?.data as ActionListBlockData | undefined)?.items ?? [];
  const first = actions.findIndex(item => item.kind === 'read_only' && item.title?.trim());
  const next = first >= 0 ? first : actions.findIndex(item => item.title?.trim());
  const kinds = new Map<string, number>();
  for (const item of actions) {
    const kind = actionKind(item.kind);
    kinds.set(kind, (kinds.get(kind) ?? 0) + 1);
  }
  const gapLabel = gapCount && gapCount > 0 ? t('detail.gapBadge', { count: gapCount }) : '';

  return (
    <div className="report-review">
      <div className="report-review-findings">
        <strong>{t('detail.observations')}</strong>
        <div className="report-review-value">
          {finding && (
            <span className="basis-full">
              {formatFinding(finding)}
              <RefChips refs={[finding.ref, ...(finding.refs ?? [])]} compact />
            </span>
          )}
          {evidence && data?.rows?.length ? (
            <button type="button" onClick={() => focusBlock(evidence.key)} className="text-accent-fg">
              {states.length ? states.map(({ state, count }) => (
                <span key={state} className={cx((state === 'error' || state === 'empty' || state === 'unknown' || state === 'partial') && 'text-warn')}>
                  {t(`evidence.state.${state}`)} {count}
                </span>
              )) : t('blocks.defaultTitle.evidence')}
              <ChevronRight size={13} aria-hidden />
            </button>
          ) : <span className="text-muted">{t('detail.noEvidenceRows')}</span>}
        </div>
        {candidates.length > 0 && (
          <>
            <strong>{t('detail.crossCheck')}</strong>
            <div className="report-review-value">
              <CandidateLink items={candidates} onClick={() => focusBlock('candidates')} />
            </div>
          </>
        )}
        {checks.length > 0 && (
          <>
            <strong>{t('detail.keyChecks')}</strong>
            <div className="report-review-value">
              <button type="button" onClick={() => focusBlock('verification')} className={refuted ? 'text-warn' : 'text-accent-fg'}>
                {refuted && tInv('refuted')}
                {held > 0 && <span>{t('refutation.pass')} {held}</span>}
                {unknown > 0 && <span>{t('refutation.unknown')} {unknown}</span>}
                <ChevronRight size={13} aria-hidden />
              </button>
            </div>
          </>
        )}
        {gapLabel && (
          <>
            <strong>{t('detail.evidenceGaps')}</strong>
            <div className="report-review-value">
              {gaps ? (
                <button type="button" onClick={() => focusBlock(gaps.key)} className="text-accent-fg">
                  {gapLabel}<ChevronRight size={13} aria-hidden />
                </button>
              ) : <span className="text-warn">{gapLabel}</span>}
            </div>
          </>
        )}
      </div>
      {(next >= 0 || inconclusive) && (
        <div className="report-review-next">
          {inconclusive && <div className="report-review-check"><NextCheck blocks={blocks} /></div>}
          {next >= 0 && (
            <>
              <div className="flex flex-wrap items-baseline gap-x-2">
                <strong>{t('blocks.defaultTitle.action_list')}</strong>
                <span className={cx('text-xs', actionKind(actions[next].kind) === 'approval' ? 'text-warn' : 'text-muted')}>
                  {t(`actions.kind.${actionKind(actions[next].kind)}`)}
                </span>
              </div>
              <div className="report-review-value">
                <button type="button" onClick={() => focusBlock('actions')} className="report-review-action text-accent-fg">
                  <span><InterpolatedText text={actions[next].title} interpolations={actionBlock?.interpolations} at={`items[${next}].title`} /></span>
                  <ChevronRight size={13} aria-hidden />
                </button>
                {actions.length > 1 && <span className="flex flex-wrap gap-x-3 text-xs text-muted">
                  {Array.from(kinds, ([kind, count]) => (
                    <span key={kind} className={cx(kind === 'approval' && 'font-medium text-warn')}>{t(`actions.kind.${kind}`)} {count}</span>
                  ))}
                </span>}
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * Full-page dashboard snapshot renderer:
 * container-query 12-column grid, top KPI strip, sparse-row packing, and optional synchronous preview/static mode.
 */
export function PageView({
  snapshot,
  investigation = false,
  reading = false,
  partial = false,
  showHeader = true,
  hideTitle = false,
  preview = false,
  staticMode = false,
  exportTheme,
  prerenderedCharts,
  exportMeta,
  eyebrow,
  meta,
  status,
  onInspectRef,
  onReadEvidence,
  reportSourceId,
  initialBlock,
  initialEvidence,
  className = '',
}: {
  snapshot: PageSnapshot;
  investigation?: boolean;
  reading?: boolean;
  partial?: boolean;
  showHeader?: boolean;
  hideTitle?: boolean;
  preview?: boolean;
  staticMode?: boolean;
  exportTheme?: 'light' | 'dark';
  prerenderedCharts?: Map<string, PrerenderedChart>;
  exportMeta?: PanelExportMeta;
  eyebrow?: string;
  meta?: string;
  status?: string;
  onInspectRef?: (ref: string) => void;
  onReadEvidence?: (source: SnapshotSource, row: EvidenceRowData) => void;
  reportSourceId?: number;
  initialBlock?: string | null;
  initialEvidence?: string | null;
  className?: string;
}) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca', useSuspense: false });
  const { resolveLabel } = usePageLabels();
  const toolLabel = useEvidenceToolLabel();
  const formatFinding = useEvidenceFinding();
  const topStripRef = useRef<HTMLDivElement | null>(null);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const highlightTimerRef = useRef<number | undefined>(undefined);
  const [highlightedEvidence, setHighlightedEvidence] = useState<{ row: EvidenceRowData }>();
  const [openRequests, setOpenRequests] = useState<ReadonlyMap<string, number>>(() => new Map());
  const { header, warnings } = snapshot;
  const blocks = useMemo(
    () => localizeSnapshotBlocks(snapshot.blocks ?? [], warnings, resolveLabel, t),
    [resolveLabel, snapshot.blocks, t, warnings],
  );
  useEffect(() => () => window.clearTimeout(highlightTimerRef.current), []);

  const openBlocks = useCallback((keys: readonly string[]) => {
    setOpenRequests(prev => {
      const next = new Map(prev);
      for (const key of keys) next.set(key, (prev.get(key) ?? 0) + 1);
      return next;
    });
  }, []);

  const reviewOrigin = useRef<HTMLElement | null>(null);
  const [selectedEvent, setSelectedEvent] = useState<TimelineEvent>();
  const eventOrigin = useRef<{ event: TimelineEvent; key: string } | null>(null);
  const focusBlock = useCallback((blockKey: string, eventID?: number) => {
    const trigger = document.activeElement;
    reviewOrigin.current = trigger instanceof HTMLElement && trigger.closest('.report-review') ? trigger : null;
    openBlocks([blockKey]);
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        const container = rootRef.current;
        if (!container) return;
        const target = Array.from(container.querySelectorAll<HTMLElement>('[data-block-key]')).find(
          el => el.dataset.blockKey === blockKey,
        );
        if (!target) {
          // A duplicate conclusion or impact may have been folded into the report heading.
          container.focus({ preventScroll: true });
          container.scrollIntoView({ block: 'start' });
          return;
        }
        const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        const button = eventID === undefined ? undefined :
          Array.from(target.querySelectorAll<HTMLButtonElement>(`[data-event-id="${eventID}"]`)).find(el => el.getClientRects().length);
        (button ?? target.querySelector<HTMLButtonElement>(':scope > button[aria-expanded]') ?? target).focus({ preventScroll: true });
        (button ?? target).scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: button ? 'center' : 'start' });
      });
    });
  }, [openBlocks]);

  const [citation, setCitation] = useState<{ row: EvidenceRowData; origin: HTMLElement }>();
  const defaultInspectRef = useCallback((row: EvidenceRowData, blockKey: string, origin?: HTMLElement) => {
    setCitation(origin ? { row, origin } : undefined);
    setHighlightedEvidence({ row });
    window.clearTimeout(highlightTimerRef.current);
    highlightTimerRef.current = window.setTimeout(() => setHighlightedEvidence(undefined), 2600);
    openBlocks([blockKey]);
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        const container = rootRef.current;
        if (!container) return;
        const target = container.querySelector<HTMLElement>('[data-evidence-active]');
        if (!target) return;
        const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
        target.focus({ preventScroll: true });
        target.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'center' });
      });
    });
  }, [openBlocks]);

  const chartLinks = useMemo(() => {
    if (!investigation || preview || staticMode) return;
    const charts = blocks.flatMap(block => {
      if (block.type !== 'chart' || block.state !== 'ok') return [];
      const data = block.data as ChartBlockData | undefined;
      if (!data || !['line', 'area'].includes(data.kind ?? 'line')) return [];
      let first = Infinity, last = -Infinity;
      for (const series of data.series ?? []) {
        for (const [at, value] of series.points) {
          if (!Number.isFinite(at) || !Number.isFinite(value)) continue;
          first = Math.min(first, at);
          last = Math.max(last, at);
        }
      }
      if (first > last) return [];
      const [start, end] = resolveQueryWindow(data, first, last);
      return [{ key: block.key, title: block.title, ref: block.refs?.[0]?.replace(/^prom:/, ''), start, end }];
    });
    const events = new Map<TimelineEvent, TimelineLink>();
    for (const block of blocks) {
      if (block.type !== 'timeline') continue;
      const rows = (block.data as TimelineBlockData | undefined)?.events ?? [];
      if (hasPhaseTimeline(rows)) continue;
      for (const event of rows) {
        if (isQueryBoundary(event)) continue;
        const matches = charts.filter(chart => chart.start <= event.at && chart.end >= event.at);
        const target = matches.find(chart => event.ref && chart.ref === event.ref) ?? matches[0];
        if (!target) continue;
        const id = events.size;
        events.set(event, {
          id, chartKeys: matches.map(chart => chart.key),
          showChart: () => {
            setSelectedEvent(event);
            focusBlock(eventOrigin.current?.event === event ? eventOrigin.current.key : target.key);
          },
          showEvent: key => {
            eventOrigin.current = { event, key };
            setSelectedEvent(event);
            focusBlock(block.key, id);
          },
        });
      }
    }
    return { charts, events };
  }, [blocks, focusBlock, investigation, preview, staticMode]);

  const contextValue = useMemo(() => {
    const sources = new Map<string, RefSourceMeta>();
    const refIndexMap = new Map<string, number>();
    let nextRefIndex = 1;
    const registerRefIndex = (ref?: string) => {
      if (!ref || ref.startsWith('workflow_step:') || refIndexMap.has(ref)) return;
      refIndexMap.set(ref, nextRefIndex);
      nextRefIndex += 1;
    };

    const archives = new Map<string, SnapshotSource>();
    for (const src of snapshot.sources ?? []) {
      if (onReadEvidence && !preview && !staticMode && src.source_type === 'report' &&
          (reportSourceId === undefined || src.source_id === reportSourceId)) archives.set(src.ref, src);
      sources.set(src.ref, { kind: src.kind, meta: src.meta });
    }
    for (const block of blocks) {
      if (block.type === 'evidence' && block.state === 'ok') {
        const ev = (block.data ?? {}) as EvidenceBlockData;
        for (const row of ev.rows ?? []) {
          for (const ref of new Set([row.ref, ...(row.refs ?? [])])) {
            const existing = sources.get(ref);
            if (existing?.evidence && ref !== row.ref) continue;
            const archive = archives.get(ref);
            const openRecord = archive && Number.isSafeInteger(archive.source_id) && (archive.source_id ?? 0) > 0 &&
              Number.isSafeInteger(archive.step_id) && (archive.step_id ?? 0) > 0 && onReadEvidence
              ? () => onReadEvidence(archive, row) : undefined;
            sources.set(ref, {
              kind: ref === row.ref ? row.tool : existing?.kind || row.tool,
              evidence: row,
              meta: existing?.meta,
              openRecord,
              summaryOnly: Boolean(onReadEvidence && !preview && !staticMode && !openRecord),
              inspect: preview || staticMode ? undefined : origin => defaultInspectRef(row, block.key, investigation ? origin : undefined),
            });
            registerRefIndex(ref);
          }
        }
      }
    }
    for (const chart of chartLinks?.charts ?? []) {
      const source = chart.ref && sources.get(chart.ref);
      if (source && source.evidence && !source.chart) {
        source.chart = { key: chart.key, title: chart.title || t('blocks.defaultTitle.chart'), open: () => {
          setSelectedEvent(undefined);
          focusBlock(chart.key);
        } };
      }
    }
    for (const src of snapshot.sources ?? []) registerRefIndex(src.ref);
    for (const ref of header.refs ?? []) {
      registerRefIndex(ref);
    }
    for (const block of blocks) {
      for (const ref of block.refs ?? []) {
        registerRefIndex(ref);
      }
      if (block.type === 'timeline') {
        for (const event of (block.data as TimelineBlockData | undefined)?.events ?? []) registerRefIndex(event.ref);
      }
    }

    return {
      sources,
      refIndexMap,
      investigation,
      reading,
      period: header.period,
      timezone: snapshot.timezone,
      onInspectRef,
      highlightedEvidence,
      citation,
      eventLinks: chartLinks?.events,
      selectedEvent,
      staticMode,
      exportTheme,
      prerenderedCharts,
      exportMeta,
    };
  }, [blocks, investigation, reading, snapshot.sources, snapshot.timezone, header.period, header.refs, defaultInspectRef, onInspectRef, onReadEvidence, reportSourceId, preview, highlightedEvidence, citation, staticMode, exportTheme, prerenderedCharts, exportMeta, chartLinks, selectedEvent, focusBlock, t]);

  // Resolve a fixed-version citation against this snapshot only, never a live investigation.
  const initialSource = initialEvidence ? contextValue.sources.get(initialEvidence) : undefined;
  const missingTarget = initialEvidence ? !initialSource?.inspect :
    initialBlock && !blocks.some(block => block.key === initialBlock);
  const located = useRef<string | null>(null);
  useEffect(() => {
    if (missingTarget || (!initialEvidence && !initialBlock)) {
      located.current = null;
      return;
    }
    const target = JSON.stringify([initialBlock, initialEvidence]);
    if (located.current === target) return;
    located.current = target;
    if (initialEvidence) initialSource?.inspect?.();
    else if (initialBlock) focusBlock(initialBlock);
  }, [initialBlock, initialEvidence, initialSource, missingTarget, focusBlock]);

  // Review on the document belongs to postmortems. Investigations have their own review status.
  const confirmed = status === 'confirmed' || (!investigation && !status && header.review === 'confirmed');
  const headerTitle = hideTitle ? '' : resolveLabel(header.title_key, header.title);
  const rawSummary = resolveLabel(header.summary_key, header.summary);
  const headerSummary = cleanReportConclusion(rawSummary, warnings);
  const rawPoints = header.points ?? [];
  const headerPoints = useMemo(() => {
    const seen = new Set([headerSummary.trim(), header.impact?.trim(), headerTitle.trim(), exportMeta?.reportTitle?.trim()]);
    return rawPoints
      .map((pt, rawIdx) => ({ raw: pt, rawIdx, clean: cleanReportConclusion(pt, warnings) }))
      .filter(item => {
        if (!item.clean) return false;
        if (!investigation || staticMode || preview || header.interpolations?.some(value => value.at === `header.points[${item.rawIdx}]`)) return true;
        const text = item.clean.trim();
        if (seen.has(text) && !extractEvidenceRefText(text).refs?.length) return false;
        seen.add(text);
        return true;
      });
  }, [rawPoints, warnings, headerSummary, header.impact, headerTitle, exportMeta?.reportTitle, investigation, staticMode, preview, header.interpolations]);

  // Deduplicate a single-point/title-only callout that repeats header.summary verbatim,
  // fold its refs up, and promote incremental narrative/evidence details into the header.
  const {
    conclusionTone,
    conclusionRefs,
    promotedDetail,
    affectedObject,
    headerGapCount,
    keyEvidenceRows,
    keyCheckItems,
    previewGaps,
    insufficientEvidence,
    conclusionScope,
    headerImpactPairs,
    bodyBlocks,
    presentBlockKeys,
  } = useMemo(() => {
    const summaryTrimmed = headerSummary.trim();
    const verdictTone =
      header.verdict === 'root_cause'
        ? (confirmed ? 'ok' : 'info')
        : header.verdict === 'no_fault'
          ? 'info'
          : header.verdict === 'inconclusive'
            ? 'warn'
            : undefined;
    let tone =
      header.tone && summaryStripeTone[header.tone]
        ? header.tone
        : verdictTone ?? 'info';
    let extraRefs: string[] = [];
    let merged = false;
    let insufficientEvidence = false;
    let conclusionScope: RankingBlockData | undefined;
    let detail: { body: string; interpolations?: Interpolation[] } | null = null;
    const afterCalloutMerge: ResolvedBlock[] = [];

    for (const block of blocks ?? []) {
      // The generated empty conclusion conveys the same verdict. Keep its citations on the header.
      if (showHeader && !preview && header.verdict === 'inconclusive' &&
          block.type === 'callout' && block.key === 'conclusion' && !block.fold &&
          block.state === 'ok' && block.title_key === 'pages.conclusion.insufficient_evidence' &&
          !(block.data as CalloutBlockData | undefined)?.points?.length) {
        insufficientEvidence = true;
        extraRefs.push(...(block.refs ?? []));
        continue;
      }
      if (!merged && summaryTrimmed && block.type === 'callout' && !block.fold) {
        const data = (block.data ?? {}) as CalloutBlockData;
        const pts = data.points ?? [];
        const isGenericCalloutTitle =
          !block.title ||
          block.title.trim() === summaryTrimmed ||
          block.title_key === 'pages.conclusion.title' ||
          block.title_key === 'pages.conclusion.insufficient_evidence';
        const repeatsSummary =
          (pts.length === 0 && (block.title ?? '').trim() === summaryTrimmed) ||
          (pts.length === 1 && (pts[0] ?? '').trim() === summaryTrimmed && isGenericCalloutTitle);
        if (repeatsSummary) {
          if (!header.tone && !verdictTone && data.tone && summaryStripeTone[data.tone]) {
            tone = data.tone;
          }
          extraRefs = [...extraRefs, ...(block.refs ?? [])];
          merged = true;
          continue;
        }
      }
      afterCalloutMerge.push(block);
    }

    // Keep conclusion callout -> KPI -> context reading order when an unmerged callout remains in the body.
    const hasBodyCallout = afterCalloutMerge.some(b => b.type === 'callout' && !b.fold && b.state !== 'missing');
    const filtered: ResolvedBlock[] = [];
    for (const block of afterCalloutMerge) {
      // Keep the algorithm’s scope and references beside the verdict when it has no ranking to show.
      if (investigation && insufficientEvidence && block.key === 'candidates' && block.type === 'ranking' && !block.fold && !block.title) {
        const rank = block.data as RankingBlockData | undefined;
        if (rank?.verdict === 'insufficient_evidence' && !rank.items?.length && !rank.missing_metrics?.length &&
            !rank.alert_metric && !rank.observed_metrics?.length && !rank.note && !rank.ambiguous_scope?.length &&
            (!staticMode || (!rank.blind_spots?.length && !rank.affected?.length))) {
          conclusionScope = rank;
          extraRefs.push(...(block.refs ?? []));
          continue;
        }
      }
      if (!preview && !hasBodyCallout && !detail && block.key === 'context' && block.type === 'text') {
        const textData = (block.data ?? {}) as TextBlockData;
        const textBody = textData.body ?? '';
        if (textBody.trim() && textBody.trim() !== summaryTrimmed) {
          detail = { body: textBody, interpolations: block.interpolations };
          extraRefs = [...extraRefs, ...(block.refs ?? [])];
          continue;
        }
      }
      filtered.push(block);
    }

    const impactBlock = filtered.find(b => b.key === 'impact' && b.type === 'kv');
    const impactPairs = ((impactBlock?.data as KvBlockData | undefined)?.pairs ?? []);
    const objectPair = impactPairs.find(pair => pair.field?.pick === 'object');
    const objFromImpact = typeof objectPair?.field?.value === 'string' ? objectPair.field.value.trim() : '';
    const objectName = objFromImpact || exportMeta?.object || '';

    let gapCount: number | undefined = typeof header.gap_count === 'number' ? header.gap_count : undefined;
    if (gapCount === undefined) {
      const metricsBlock = filtered.find(b => b.type === 'stats' && !b.fold);
      const gapItem = ((metricsBlock?.data as StatsBlockData | undefined)?.items ?? []).find(
        item => item.pick === 'gap_count' || item.pick === 'gaps',
      );
      if (gapItem && gapItem.state !== 'missing' && typeof gapItem.value === 'number') {
        gapCount = gapItem.value;
      }
    }

    const evBlock = filtered.find(b => b.type === 'evidence');
    const evRows = ((evBlock?.data as EvidenceBlockData | undefined)?.rows ?? [])
      .filter(row => row.state === 'abnormal')
      .slice(0, 2);

    const checkBlock = filtered.find(b => b.key === 'verification' && b.type === 'checklist');
    const checks = ((checkBlock?.data as ChecklistBlockData | undefined)?.items ?? []).slice(0, 2);
    const gaps = filtered.find(b => b.key === 'gaps' && b.type === 'checklist' && b.state === 'ok');
    // A report can contain more verification items than the run's recorded gap count.
    // Preserve the full text in the checklist, preview only translated, structured findings.
    const openGaps = ((gaps?.data as ChecklistBlockData | undefined)?.items ?? []).filter(item => item.result !== 'pass');
    const gapPreview = openGaps.filter(item => item.label_key).slice(0, 2);
    const previewGaps = header.verdict === 'inconclusive' && gapPreview.length > 0;

    // The header already names the affected object; a card that only repeats it is dropped.
    // On non-investigation reports, fold 1–2 impact KV pairs straight into the header summary.
    const foldNonInvImpact = !investigation && showHeader && !preview && impactBlock && impactPairs.length > 0 && impactPairs.length <= 2;
    const headerImpactPairs = foldNonInvImpact
      ? impactPairs.filter(pair => !(header.verdict && objFromImpact && pair === objectPair))
      : [];
    const body = header.verdict && showHeader && !preview && impactBlock && objFromImpact
      ? filtered.flatMap(block => {
          if (block !== impactBlock) return [block];
          if (impactPairs.length === 1 || foldNonInvImpact) return [];
          return investigation ? [{ ...block, data: { pairs: impactPairs.filter(pair => pair !== objectPair) } }] : [block];
        })
      : foldNonInvImpact
        ? filtered.filter(block => block !== impactBlock)
        : filtered;

    const keys = new Set(body.map(b => b.key));
    const mergedRefs = [...new Set([...(header.refs ?? []), ...extraRefs])];
    return {
      conclusionTone: tone,
      conclusionRefs: mergedRefs,
      promotedDetail: detail,
      affectedObject: objectName,
      headerGapCount: gaps ? Math.max(openGaps.length, gapCount ?? 0) : gapCount,
      insufficientEvidence,
      conclusionScope,
      headerImpactPairs,
      keyEvidenceRows: !detail && headerPoints.length === 0 && header.verdict ? evRows : [],
      previewGaps,
      keyCheckItems: !investigation && !detail && headerPoints.length === 0 && header.verdict && evRows.length === 0
        ? (previewGaps ? gapPreview : checks) : [],
      // Generated gap rows often repeat the entire conclusion bibliography. Keep distinct citations inline.
      bodyBlocks: investigation && !preview && showHeader && header.verdict && gaps && mergedRefs.length > 0
        ? body.map(block => {
            if (block !== gaps) return block;
            const data = block.data as ChecklistBlockData;
            const items = data?.items?.map(item => {
              const refs = new Set(item.refs);
              return refs.size === mergedRefs.length && mergedRefs.every(ref => refs.has(ref))
                ? { ...item, refs: undefined } : item;
            });
            return { ...block, data: { ...data, items } };
          }) : body,
      presentBlockKeys: keys,
    };
  }, [blocks, exportMeta?.object, header.gap_count, header.refs, header.tone, header.verdict, headerPoints.length, headerSummary, investigation, preview, showHeader, staticMode, confirmed]);

  // Extract leading stats blocks into a unified top KPI strip when they stand as the KPI row.
  const { prefaceBlocks, topStats, restBlocks, seriesColorMap, seriesPointsMap } = useMemo(() => {
    // Banners that open the page stay above the figures, so a conclusion never shares a row with a KPI card.
    let prefaceEnd = 0;
    while (prefaceEnd < bodyBlocks.length && bodyBlocks[prefaceEnd].type === 'callout' && !bodyBlocks[prefaceEnd].fold) {
      prefaceEnd += 1;
    }
    const leading: ResolvedBlock[] = [];
    for (const block of bodyBlocks.slice(prefaceEnd)) {
      if (block.type === 'stats' && !block.fold && block.state !== 'missing') {
        leading.push(block);
      } else {
        break;
      }
    }

    const leadingSingleItems =
      leading.length === 1 ? ((leading[0].data as StatsBlockData | undefined)?.items?.length ?? 0) : 0;
    // A handful of numbers reads as a band under the conclusion, never as a narrow card of its own.
    const useTopStrip = leading.length >= 2 || (leading.length === 1 && leadingSingleItems >= 1);

    const extracted = useTopStrip ? leading : [];
    const preface = useTopStrip ? bodyBlocks.slice(0, prefaceEnd) : [];
    const remainder = useTopStrip ? bodyBlocks.slice(prefaceEnd + leading.length) : bodyBlocks;

    const colorMap = new Map<string, string>();
    const pointsMap = new Map<string, [number, number | null][]>();
    const firstChart = remainder.find(b => b.type === 'chart' || b.type === 'sparkline');
    if (firstChart?.data) {
      const chartData = firstChart.data as ChartBlockData;
      const visuals = resolveLineSeriesVisuals(chartData, staticMode ? readChartTheme(null) : reportSvgTheme());
      visuals.forEach((v, idx) => {
        colorMap.set(v.name, v.color);
        colorMap.set(`#${idx}`, v.color);
        const rawSeries = chartData.series?.[idx];
        if (rawSeries?.points) {
          pointsMap.set(v.name, rawSeries.points);
          pointsMap.set(`#${idx}`, rawSeries.points);
        }
      });
    }

    return { prefaceBlocks: preface, topStats: extracted, restBlocks: remainder, seriesColorMap: colorMap, seriesPointsMap: pointsMap };
  }, [bodyBlocks, staticMode]);

  const { emptyBlockKeys, groupedEmptyItems } = useMemo(() => {
    const keys = new Set<string>();
    const items: { key: string; title: string; notice: string }[] = [];
    for (const block of restBlocks) {
      if (block.fold) continue;
      const notice = getEmptyBlockNotice(block, t, tInv);
      if (!notice) continue;
      keys.add(block.key);
      const rank = block.type === 'ranking' ? block.data as RankingBlockData | undefined : undefined;
      const verdictNote = rank ? rcaVerdictNote(rank) : null;
      const showScope = investigation && !staticMode && rank && (rank.blind_spots?.length || rank.affected?.length);
      if (!preview && !showScope && !verdictNote && !(block.refs?.length)) {
        items.push({
          key: block.key,
          title: block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type }),
          notice,
        });
      }
    }
    return { emptyBlockKeys: keys, groupedEmptyItems: items.length >= 2 ? items : [] };
  }, [restBlocks, t, tInv, investigation, staticMode, preview]);
  const groupedEmptyKeySet = useMemo(() => new Set(groupedEmptyItems.map(item => item.key)), [groupedEmptyItems]);
  const visibleRestBlocks = useMemo(
    () => (groupedEmptyKeySet.size > 0 ? restBlocks.filter(b => !groupedEmptyKeySet.has(b.key)) : restBlocks),
    [restBlocks, groupedEmptyKeySet],
  );

  // Investigation snapshots keep the same reading order when a chart loads or evidence expands.
  const dash = useDashMetrics(rootRef, !investigation && !preview && !staticMode, visibleRestBlocks);
  const packedBlocks = useMemo(() => {
    if (!investigation) return packDashboardBlocks(visibleRestBlocks, emptyBlockKeys, dash.metrics);
    const metrics = visibleRestBlocks.filter(b => b.type === 'chart' && !b.fold && !emptyBlockKeys.has(b.key));
    // A compact summary between two full plots must not split a pair into two half-empty rows.
    // Annotated charts need the full time axis for event labels and linked evidence.
    const pairedChartKeys = new Set<string>();
    let right: string | undefined;
    for (let i = metrics.length - 1; i >= 0; i--) {
      const chart = metrics[i];
      const data = chart.data as ChartBlockData | undefined;
      if (data?.annotations?.length || data?.highlight || isChartBlockDegraded(chart)) {
        right = undefined;
      } else if (right) {
        pairedChartKeys.add(chart.key);
        pairedChartKeys.add(right);
        right = undefined;
      } else {
        right = chart.key;
      }
    }
    const order = new Map([...metrics.map(b => b.key), 'timeline', 'impact', 'evidence', 'candidates', 'verification', 'gaps', 'actions']
      .map((key, index) => [key, index]));
    // Keep the lead full chart (and any degraded compact chart) full width, then pair the remaining full charts.
    return [...visibleRestBlocks]
      .sort((a, b) => (order.get(a.key) ?? order.size) - (order.get(b.key) ?? order.size))
      .map((block, index) => ({
        block, span: pairedChartKeys.has(block.key) ? 6 : 12,
        stretch: false, row: index + 1, col: 1, rowSpan: 1,
      }));
  }, [investigation, visibleRestBlocks, emptyBlockKeys, dash.metrics]);
  const packedSignature = packedBlocks.map(p => `${p.block.key}:${p.span}`).join(' ');
  const observeDash = dash.observe;
  useEffect(() => observeDash(), [observeDash, packedSignature]);
  useDashGlide(rootRef, dash.explicit, packedSignature);
  const pageTitleTrimmed = (exportMeta?.reportTitle ?? '').trim();
  const summaryDuplicatesPageTitle = Boolean(
    pageTitleTrimmed &&
      headerSummary.trim() === pageTitleTrimmed &&
      (!headerTitle || headerTitle.trim() === pageTitleTrimmed),
  );
  const showSummary = headerSummary && !(investigation && header.verdict && hideTitle && summaryDuplicatesPageTitle &&
    !staticMode && !header.interpolations?.some(item => item.at === 'header.summary'));
  const impact = investigation && header.impact?.trim() !== headerSummary.trim() &&
    header.impact?.trim() !== promotedDetail?.body.trim() ? header.impact : undefined;
  const skipDuplicateHeader =
    summaryDuplicatesPageTitle && !impact &&
    headerPoints.length === 0 &&
    !header.verdict &&
    !promotedDetail &&
    keyEvidenceRows.length === 0 &&
    keyCheckItems.length === 0 &&
    (header.badges?.length ?? 0) === 0;
  const hasHeaderContent =
    !skipDuplicateHeader &&
    Boolean(
      headerTitle ||
        headerSummary ||
        impact ||
        headerPoints.length > 0 ||
        promotedDetail ||
        keyEvidenceRows.length > 0 ||
        keyCheckItems.length > 0 ||
        header.verdict ||
        (header.badges?.length ?? 0) > 0 ||
        headerImpactPairs.length > 0 ||
        (!hideTitle && conclusionRefs.length > 0),
    );

  const confirmedAt = confirmed && investigation ? formatAbsDateTime(header.confirmed_at, exportMeta?.timezone || snapshot.timezone) : '';
  const confirmedBy = confirmed && investigation ? header.confirmed_by?.trim() : '';
  const showReviewLinks = investigation && showHeader && !staticMode && !preview && header.verdict;
  const showGapLink = !investigation && !staticMode && (headerGapCount ?? 0) > 0 && presentBlockKeys.has('gaps');
  const verdictKey = !investigation && confirmed
    ? `verdict.${header.verdict}`
    : investigationVerdictKey(header.verdict, !investigation && status === 'awaiting_review' ? undefined : status);

  const targetKeysByPick: Record<string, string> = {
    evidence_count: 'evidence',
    gap_count: 'gaps',
    gaps: 'gaps',
    check_count: 'verification',
  };

  const statusDot =
    status === 'confirmed' || (!investigation && status === 'done')
      ? 'bg-ok'
      : status === 'awaiting_review' || status === 'inconclusive'
        ? 'bg-warn'
        : status === 'rejected'
          ? 'bg-dim'
          : 'bg-accent-fg';

  const isSingleCardMatchesHeader =
    topStats.length === 0 &&
    prefaceBlocks.length === 0 &&
    packedBlocks.length === 1 &&
    Boolean(headerTitle) &&
    packedBlocks[0].block.title === headerTitle;
  const showOutline = !preview && !staticMode && showHeader && (investigation
    ? (hasHeaderContent || reading) && packedBlocks.length >= 3
    : Boolean(exportMeta) && packedBlocks.filter(({ block }) => block.type !== 'callout' || block.fold).length >= 5);
  const previewTitle = isSingleCardMatchesHeader ? '' : headerTitle;
  const showPreviewHeader = Boolean(eyebrow || meta || previewTitle || headerSummary);

  return (
    <PageRenderContext.Provider value={contextValue}>
      <div ref={rootRef} tabIndex={initialBlock || (showOutline && !hasHeaderContent) ? -1 : undefined}
        className={cx('@container/dash flex min-w-0 flex-col gap-4 overflow-x-clip', investigation && 'report-investigation-sheet',
          showOutline && 'report-with-outline', reading && 'report-reader', className)}>
        {showOutline && (
          <ReportOutline blocks={packedBlocks} investigation={investigation} focusBlock={focusBlock} reviewOrigin={reviewOrigin} />
        )}
        {missingTarget && <p role="status" className="m-0 text-[13px] text-muted">{t('detail.targetUnavailable')}</p>}
        {!preview && partial && (
          <div role="status" className="flex items-center gap-2 rounded-lg border border-warn/35 bg-warn-soft/45 px-3.5 py-2 text-[12px] text-warn">
            <Lock size={14} aria-hidden className="shrink-0" />
            <span>{t('detail.partialNotice')}</span>
          </div>
        )}

        {preview ? (
          showPreviewHeader ? (
            <header className="flex flex-col gap-1.5 border-b border-line/80 pb-3">
              {(eyebrow || meta) && (
                <div className="flex items-center justify-between gap-2 text-[12px]">
                  <span className="flex min-w-0 items-center gap-1.5 font-medium text-accent-fg">
                    <span aria-hidden className={cx('size-1.5 shrink-0 rounded-full', statusDot)} />
                    <span className="truncate">{eyebrow}</span>
                  </span>
                  {meta && <span className="shrink-0 font-mono text-[11px] text-dim">{meta}</span>}
                </div>
              )}
              {previewTitle && (
                <h2 className="m-0 line-clamp-1 text-[16px] font-semibold leading-6 tracking-tight text-fg">
                  {previewTitle}
                </h2>
              )}
              {headerSummary && (
                <p className="m-0 line-clamp-2 text-[13px] leading-5 text-muted">
                  {headerSummary}
                </p>
              )}
            </header>
          ) : null
        ) : (
          showHeader &&
          hasHeaderContent && (
            <header
              tabIndex={(investigation && !staticMode) || showOutline ? -1 : undefined}
              className={cx(
                'flex flex-col gap-2',
                !investigation && 'rounded-lg border border-line bg-panel px-4 py-3.5',
                !investigation && (headerSummary || headerPoints.length > 0 || header.tone || header.verdict) &&
                  cx('border-l-[3px]', summaryStripeTone[conclusionTone] ?? summaryStripeTone.info),
              )}
            >
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="min-w-0 flex-1">
                  {header.verdict && (
                    <div className={cx('flex flex-wrap items-center gap-2 text-[12px]', (!investigation || headerTitle || showSummary) && 'mb-1.5')}>
                      {header.verdict === 'inconclusive' ? (
                        <span className={cx('inline-flex items-center gap-2 font-semibold text-fg', investigation && !showSummary
                          ? 'text-[17px] leading-6 @[720px]/dash:text-[19px]' : 'text-[15px] leading-6')}>
                          <AlertTriangle size={investigation ? 18 : 15} aria-hidden className="shrink-0 text-warn" />
                          {t(insufficientEvidence ? 'detail.inconclusive' : 'table.values.inconclusive')}
                        </span>
                      ) : (
                        <Badge tone={confirmed ? 'ok' : investigation && status === 'rejected' ? 'bad' : investigation && status === 'awaiting_review' ? 'warn' : 'neutral'}>{verdictKey && t(verdictKey)}</Badge>
                      )}
                      {investigation && header.verdict !== 'inconclusive' && !['confirmed', 'rejected', 'awaiting_review', 'inconclusive'].includes(status ?? '') && (
                        <span className="text-muted">{t('doc.cover.unreviewed')}</span>
                      )}
                      {header.verdict !== 'inconclusive' && (confirmedBy || confirmedAt) && (
                        <span className="text-muted tabular-nums">{[confirmedBy, confirmedAt].filter(Boolean).join(' · ')}</span>
                      )}
                      {affectedObject && (
                        <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[12px] font-medium text-fg">
                          {affectedObject}
                        </span>
                      )}
                      {conclusionScope && <RcaScope data={conclusionScope} />}
                      {showGapLink && (
                        <button
                          type="button"
                          onClick={() => focusBlock('gaps')}
                          className="motion-fast inline-flex cursor-pointer items-center gap-1 rounded py-0.5 font-medium text-accent-fg transition-colors hover:text-accent-text"
                        >
                          <span>{t('detail.gapBadge', { count: headerGapCount })}</span>
                          <ChevronRight size={13} aria-hidden />
                        </button>
                      )}
                      {!headerTitle && !showSummary && <RefChips refs={conclusionRefs} className="ms-auto!" />}
                    </div>
                  )}
                  {headerTitle && (
                    <h2 className="m-0 break-words text-[16px] font-semibold leading-6 text-fg">
                      <InterpolatedText
                        text={headerTitle}
                        interpolations={header.title_key ? undefined : header.interpolations}
                        at="header.title"
                      />
                      {!headerSummary && headerPoints.length === 0 && (!hideTitle || header.verdict) && (
                        <RefChips refs={conclusionRefs} />
                      )}
                    </h2>
                  )}
                  {showSummary && (
                    <p
                      className={cx(
                        'm-0 break-words',
                        investigation ? 'max-w-[72ch] text-[17px] font-semibold leading-[1.55] text-fg @[720px]/dash:text-[19px]'
                          : header.verdict ? 'text-[14px] font-semibold leading-5 text-fg' : 'text-[13px] leading-5 text-fg/90',
                        headerTitle && 'mt-1',
                      )}
                    >
                      <InterpolatedText
                        text={headerSummary}
                        interpolations={header.summary_key || rawSummary !== headerSummary ? undefined : header.interpolations}
                        at="header.summary"
                      />
                      {(!hideTitle || headerTitle || headerPoints.length > 0 || promotedDetail || header.verdict) && (
                        <RefChips refs={conclusionRefs} />
                      )}
                    </p>
                  )}
                  {impact && (
                    <p className="m-0 mt-1 max-w-[76ch] text-[13px] leading-5 text-fg">
                      <span className="me-2 font-medium text-muted">{t('doc.summary.impact')}</span>
                      <InterpolatedText text={impact} interpolations={header.interpolations} at="header.impact" />
                    </p>
                  )}
                  {showReviewLinks && (
                    <InvestigationReview
                      blocks={blocks}
                      gapCount={headerGapCount}
                      inconclusive={header.verdict === 'inconclusive'}
                      focusBlock={focusBlock}
                    />
                  )}
                  {headerPoints.length > 0 && (
                    <ul className="m-0 mt-2 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5 text-muted">
                      {headerPoints.map(item => {
                        const at = `header.points[${item.rawIdx}]`;
                        const hasInterp =
                          item.clean === item.raw &&
                          Boolean(header.interpolations?.some(interp => interp.at === at));
                        const point = investigation && !hasInterp && !staticMode
                          ? extractEvidenceRefText(item.clean) : { text: item.clean };
                        const split = !hasInterp ? splitPointPrefix(point.text) : null;
                        return (
                          <li key={item.rawIdx} className="flex items-start gap-2 break-words">
                            <span
                              aria-hidden
                              className={cx('mt-2 size-1.5 shrink-0 rounded-full', summaryPointDot[conclusionTone] ?? summaryPointDot.info)}
                            />
                            <span className="min-w-0 flex-1">
                              {split ? (
                                <>
                                  <strong className="font-medium text-fg">{split.prefix}{split.sep}</strong>{' '}
                                  <span>{split.rest}</span>
                                </>
                              ) : (
                                <InterpolatedText
                                  text={point.text}
                                  interpolations={item.clean === item.raw ? header.interpolations : undefined}
                                  at={at}
                                />
                              )}
                              <RefChips refs={point.refs} compact />
                            </span>
                          </li>
                        );
                      })}
                    </ul>
                  )}
                  {promotedDetail && (
                    <div className="mt-2 border-t border-line pt-2">
                      <SafeMarkdown
                        body={promotedDetail.body}
                        interpolations={promotedDetail.interpolations}
                        at="body"
                        collapsible
                      />
                    </div>
                  )}
                  {!showReviewLinks && keyEvidenceRows.length > 0 && (
                    <div className="mt-2 flex flex-col gap-1.5 border-t border-line pt-2">
                      <span className="text-[11px] font-medium text-dim">{t('detail.keyEvidence')}</span>
                      <ul className="m-0 flex list-none flex-col gap-1 p-0 text-[13px] leading-5 text-muted">
                        {keyEvidenceRows.map((row, idx) => (
                          <li key={`${row.ref}-${idx}`} className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                            <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-bad" />
                            <span className="shrink-0 rounded bg-panel-2 px-1.5 py-px text-[11px] font-medium text-muted">
                              {toolLabel(row.tool)}
                            </span>
                            <span className={cx('min-w-0 flex-1 break-words text-fg/90', !staticMode && 'line-clamp-2 print:line-clamp-none')}>
                              {formatFinding(row)}
                            </span>
                            <RefChips refs={[row.ref, ...(row.refs ?? [])]} />
                          </li>
                        ))}
                      </ul>
                    </div>
                  )}
                  {keyCheckItems.length > 0 && (
                    <div className="mt-2 flex flex-col gap-1.5 border-t border-line pt-2">
                      <span className="text-[11px] font-medium text-dim">{t(previewGaps ? 'detail.openGaps' : 'detail.keyChecks')}</span>
                      <ul className="m-0 flex list-none flex-col gap-1 p-0 text-[13px] leading-5 text-muted">
                        {keyCheckItems.map((item, idx) => {
                          const Icon = item.result === 'pass' ? CheckCircle2 : item.result === 'fail' ? XCircle : HelpCircle;
                          const iconColor = item.result === 'pass' ? 'text-ok' : item.result === 'fail' ? 'text-bad' : 'text-warn';
                          return (
                            <li key={idx} className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                              <Icon size={13} aria-hidden className={cx('shrink-0', iconColor)} />
                              <span className="min-w-0 flex-1 break-words text-fg/90">
                                {item.label_key ? resolveLabel(item.label_key, item.text, item.label_params) : item.text}
                                <RefChips refs={item.refs} />
                              </span>
                            </li>
                          );
                        })}
                      </ul>
                    </div>
                  )}
                </div>
                {!headerTitle && !headerSummary && !header.verdict && (headerPoints.length > 0 || promotedDetail) && (
                  <RefChips refs={conclusionRefs} />
                )}
              </div>

              {((header.badges && header.badges.length > 0) || headerImpactPairs.length > 0) && (
                <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line pt-2 text-[12px]">
                  {(header.badges ?? []).slice(0, 4).map((badge, idx) => (
                    <span
                      key={`${badge.ref}-${badge.pick}-${idx}`}
                      className="inline-flex items-baseline gap-1.5"
                    >
                      <span className="text-dim">{resolveLabel(badge.label_key, badge.label) || badge.pick}</span>
                      <span className="font-semibold tabular-nums lining-nums text-fg">
                        {badge.state === 'missing' ? '—' : formatMetricValue(badge.value, badge.unit)}
                      </span>
                    </span>
                  ))}
                  {headerImpactPairs.map((pair, idx) => {
                    const pairLabel = pair.label_key ? resolveLabel(pair.label_key) : pair.key;
                    const pairValue = pair.text ?? (pair.field
                      ? (pair.field.state === 'missing' || pair.field.value == null ? '—' : formatMetricValue(pair.field.value, pair.field.unit))
                      : '—');
                    return (
                      <span key={`${pairLabel ?? 'impact'}-${idx}`} className="inline-flex items-baseline gap-1.5">
                        {pairLabel && <span className="text-dim">{pairLabel}</span>}
                        <span className="font-semibold tabular-nums lining-nums text-fg">{pairValue}</span>
                      </span>
                    );
                  })}
                </div>
              )}
            </header>
          )
        )}

        {prefaceBlocks.map(block => (
          <PageBlockCard key={block.key} block={block} compact={preview} preview={preview} staticMode={staticMode} spanCols={null} />
        ))}

        {topStats.length === 1 && (
          <div className="flex flex-col gap-1.5" data-block-key={initialBlock === topStats[0].key ? initialBlock : undefined} tabIndex={initialBlock === topStats[0].key ? -1 : undefined}>
            {(() => {
              const b = topStats[0];
              const rawTitle = b.title;
              const genericTitle = t('blocks.defaultTitle.stats');
              const showEyebrow = Boolean(rawTitle && rawTitle !== genericTitle);
              const data = (b.data ?? {}) as StatsBlockData;
              const exportTitle = rawTitle || genericTitle;
              const interactive = !reading && !preview && !staticMode;
              // A plain band carries its own actions at the end, so no empty toolbar row sits above it.
              const inlineActions = !showEyebrow && isPlainStatsBand(data);
              const refs = showReviewLinks && b.refs?.length === conclusionRefs.length && b.refs.every(ref => conclusionRefs.includes(ref))
                ? undefined : b.refs;
              const hasValidRefs = (refs ?? []).some(ref => ref && !ref.startsWith('workflow_step:'));
              const showTopBar = !inlineActions && (showEyebrow || hasValidRefs);
              const floatingMenu = !inlineActions && !showTopBar && interactive;
              return (
                <>
                  {showTopBar && (
                    <div className="flex items-center justify-between gap-2 px-0.5">
                      <span className="truncate text-[13px] font-medium text-muted">
                        {showEyebrow ? rawTitle : ''}
                        <RefChips refs={refs} />
                      </span>
                      <div className="flex items-center gap-1.5">
                        {interactive && (
                          <PanelMoreMenu
                            block={b}
                            getPanelEl={() => topStripRef.current}
                            title={exportTitle}
                          />
                        )}
                      </div>
                    </div>
                  )}
                  <div className="group/kpi relative">
                    {floatingMenu && (
                      <div
                        data-export-hide=""
                        className="absolute right-1.5 top-1.5 z-10 rounded-md bg-panel/90 opacity-0 backdrop-blur-xs transition-opacity motion-fast group-hover/kpi:opacity-100 group-focus-within/kpi:opacity-100 has-[[data-state=open]]:opacity-100 [@media(hover:none)]:opacity-100 print:hidden"
                      >
                        <PanelMoreMenu
                          block={b}
                          getPanelEl={() => topStripRef.current}
                          title={exportTitle}
                        />
                      </div>
                    )}
                    <div ref={topStripRef}>
                      <StatsBlock
                        data={data}
                        subject={b.subject}
                        variant="strip"
                        compact={preview}
                        trailing={
                          inlineActions && (interactive || hasValidRefs) ? (
                            <span className="flex shrink-0 items-center gap-1.5">
                              <RefChips refs={refs} />
                              {interactive && (
                                <PanelMoreMenu block={b} getPanelEl={() => topStripRef.current} title={exportTitle} />
                              )}
                            </span>
                          ) : undefined
                        }
                        canClickItem={
                          !preview && !staticMode
                            ? item => {
                                const key = targetKeysByPick[item.pick];
                                return Boolean(key && presentBlockKeys.has(key));
                              }
                            : undefined
                        }
                        onItemClick={
                          !preview && !staticMode
                            ? item => {
                                const key = targetKeysByPick[item.pick];
                                if (key) focusBlock(key);
                              }
                            : undefined
                        }
                      />
                    </div>
                  </div>
                </>
              );
            })()}
          </div>
        )}

        {topStats.length >= 2 && (() => {
          const defaultStatsTitle = t('blocks.defaultTitle.stats');
          let usedDefaultStatsTitle = false;
          const resolvedTopTitles = topStats.map(block => {
            if (block.title) {
              if (block.title === defaultStatsTitle) usedDefaultStatsTitle = true;
              return block.title;
            }
            if (block.key === 'quantiles') return t('pages.panels.latencyQuantiles');
            const byKey =
              t(`pages.panels.${block.key}`, { defaultValue: '' }) ||
              t(`pages.slots.${block.key}`, { defaultValue: '' }) ||
              t(`pages.postmortemSlots.${block.key}`, { defaultValue: '' });
            if (byKey) return byKey;
            if (!usedDefaultStatsTitle) {
              usedDefaultStatsTitle = true;
              return defaultStatsTitle;
            }
            const first = ((block.data ?? {}) as StatsBlockData).items?.[0];
            const firstLabel = first ? resolveLabel(first.label_key, first.label, first.label_params) : '';
            return firstLabel || block.key;
          });
          const hasOwnCardMenu = topStats.some(b => !isSeriesRollupItems(((b.data ?? {}) as StatsBlockData).items ?? []));
          return (
            <div className="group/kpi relative">
              {!hasOwnCardMenu && !reading && !preview && !staticMode && (
                <div
                  data-export-hide=""
                  className="absolute right-1.5 top-1.5 z-10 rounded-md bg-panel/90 opacity-0 backdrop-blur-xs transition-opacity motion-fast group-hover/kpi:opacity-100 group-focus-within/kpi:opacity-100 has-[[data-state=open]]:opacity-100 [@media(hover:none)]:opacity-100 print:hidden"
                >
                  <PanelMoreMenu
                    block={topStats[0]}
                    getPanelEl={() => topStripRef.current}
                    title={defaultStatsTitle}
                  />
                </div>
              )}
              <div
                ref={topStripRef}
                className={cx(
                  'report-kpi-grid grid items-stretch gap-3',
                  topStats.length === 2
                    ? 'grid-cols-1 @[560px]/dash:grid-cols-2'
                    : topStats.length === 3
                      ? 'grid-cols-2 @[640px]/dash:grid-cols-3 [&>*:last-child:nth-child(odd)]:col-span-2 @[640px]/dash:[&>*:last-child:nth-child(odd)]:col-span-1'
                      : 'grid-cols-2 @[760px]/dash:grid-cols-4',
                )}
              >
                {topStats.map((block, idx) => {
                  const data = (block.data ?? {}) as StatsBlockData;
                  const items = data.items ?? [];
                  const title = resolvedTopTitles[idx];
                  const accent = seriesColorMap.get(title) ?? seriesColorMap.get(`#${idx}`);
                  const sparkPoints = seriesPointsMap.get(title) ?? seriesPointsMap.get(`#${idx}`);
                  if (isSeriesRollupItems(items)) {
                    return (
                      <SeriesMetricCard
                        key={block.key}
                        blockKey={initialBlock === block.key ? block.key : undefined}
                        title={title}
                        items={items}
                        refs={block.refs}
                        accentColor={accent}
                        sparklinePoints={sparkPoints}
                        subject={block.subject}
                        compact={preview}
                      />
                    );
                  }
                  const titledBlock = block.title ? block : { ...block, title };
                  return <PageBlockCard key={block.key} block={titledBlock} compact={preview} preview={preview} staticMode={staticMode} spanCols={null} stretch />;
                })}
              </div>
            </div>
          );
        })()}

        {packedBlocks.length > 0 && (
          <div className="report-dash-grid grid grid-cols-1 items-start gap-4 @[720px]/dash:grid-cols-12">
            {packedBlocks.map(packed => (
              <PageBlockCard
                key={packed.block.key}
                block={packed.block}
                compact={preview}
                preview={preview}
                staticMode={staticMode}
                spanCols={packed.span}
                placement={dash.explicit ? gridPlacement(packed) : undefined}
                stretch={packed.stretch}
                openRequest={openRequests.get(packed.block.key)}
                investigation={investigation}
              />
            ))}
          </div>
        )}

        {groupedEmptyItems.length > 0 && (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line pt-2.5 text-xs text-muted">
            {groupedEmptyItems.map(item => (
              <span key={item.key} data-block-key={item.key} className="inline-flex items-baseline gap-1.5">
                <span className="font-medium text-fg/80">{item.title}</span>
                <span className="text-dim">{item.notice}</span>
              </span>
            ))}
          </div>
        )}
        {!preview && warnings && warnings.length > 0 && <WarningsChip warnings={warnings} staticMode={staticMode} />}
      </div>
    </PageRenderContext.Provider>
  );
}
