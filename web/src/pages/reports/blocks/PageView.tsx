import { AlertTriangle, CheckCircle2, ChevronRight, HelpCircle, Lock, XCircle } from 'lucide-react';
import { useCallback, useEffect, useId, useMemo, useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Expand } from '../../../ui';
import { readChartTheme } from '../../../ui/chart/theme';
import { cx } from '../../../ui/cx';
import { CandidateLink, RcaScope } from '../../investigate/RcaEvidence';
import { NextCheck } from '../../investigate/NextCheck';
import { rcaVerdictNote } from '../../investigate/rcaVerdict';
import { evidenceBreakdown, formatAbsDateTime, formatMetricValue } from '../format';
import {
  cleanReportConclusion,
  extractEvidenceRefText,
  formatVerificationNotice,
  investigationVerdictKey,
  useEvidenceFinding,
  useEvidenceToolLabel,
  usePageLabels,
} from '../labels';
import type { PrerenderedChart } from './chart/ssrChart';
import { actionKind, isPlainStatsBand, isSeriesRollupItems, SeriesMetricCard, StatsBlock } from './CoreBlocks';
import { reportSvgTheme } from '../../../ui/chart/reportChartTheme';
import { resolveLineSeriesVisuals, resolveQueryWindow } from '../../../ui/chart/buildOption';
import { ReportOutline } from './ReportOutline';
import { LinkedReport } from './LinkedReport';
import { hasPhaseTimeline } from './phaseModel';
import { isChartBlockDegraded, packDashboardBlocks, type PackedBlock } from './dashLayout';
import {
  InterpolatedText,
  RefChips,
  SafeMarkdown,
  type RefSourceMeta,
  type TimelineLink,
} from './RichText';
import { isQueryBoundary } from './VisualBlocks';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  EvidenceBlockData,
  EvidenceRowData,
  Interpolation,
  KvBlockData,
  PageSnapshot,
  PanelExportMeta,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  SnapshotSource,
  SnapshotWarning,
  StatsBlockData,
  TextBlockData,
  TimelineBlockData,
  TimelineEvent,
} from '../types';
import { localizeSnapshotBlocks } from './localizeSnapshotBlocks';
import { getEmptyBlockNotice, PanelMoreMenu, PageBlockCard } from './PageBlockCard';
import { useDashMetrics, useDashGlide } from './useDashMetrics';

export { PageBlockCard } from './PageBlockCard';
export { localizeSnapshotBlocks } from './localizeSnapshotBlocks';

function gridPlacement({ row, col, rowSpan, span }: PackedBlock): CSSProperties {
  return { '--dash-area': `${row} / ${col} / span ${rowSpan} / span ${span}` } as CSSProperties;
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
    <LinkedReport snapshot={snapshot} value={contextValue} preview={preview}>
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
                    groupKeys={topStats.map(block => block.key)}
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
    </LinkedReport>
  );
}
