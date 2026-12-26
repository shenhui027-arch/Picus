import type {
  CalloutBlockData,
  ChartBlockData,
  ChartKind,
  ChecklistBlockData,
  ComparisonBlockData,
  CoverBlock,
  KvBlockData,
  PageSnapshot,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ResolvedField,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  ValueRankingItem,
  VisualCanvasBlockData,
} from '../types';
import { reportSvgTheme } from '../../../ui/chart/reportChartTheme';

export type AnyBlock = ResolvedBlock | CoverBlock;

export function cleanCoverSummary(raw: string): string {
  return raw
    .replace(/\{\{[^}]+\}\}/g, '')
    .replace(/\{[a-zA-Z0-9_.-]+\}/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

export const svgTheme = reportSvgTheme();
export const { categorical: CAT_COLORS, sequential: SEQ_COLORS } = svgTheme.colors;

/** Slices that are states (inspection/remediation results) keep their state colour; the rest take chart colours. */
export const SLICE_STATE_COLOR: Record<string, string | undefined> = {
  pass: 'var(--color-ok)',
  passed: 'var(--color-ok)',
  fixed: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  fail: 'var(--color-bad)',
  failed: 'var(--color-bad)',
  open: 'var(--color-bad)',
  nodata: 'var(--color-dim)',
  ignored: 'var(--color-dim)',
  accepted: 'var(--color-info)',
  high: 'var(--color-bad)',
  medium: 'var(--color-warn)',
  low: 'var(--color-info)',
};

/** Which block gets the cover, best first. A block only qualifies when it has something to draw. */
const VISUAL_PRIORITY: ReadonlyArray<string> = [
  'chart',
  'sparkline',
  'topology',
  'comparison',
  'scorecard',
  'ranking',
  'stats',
  'timeline',
  'visual_canvas',
  'table',
  'checklist',
  'kv',
];

export function isValueRankingItem(item: RcaCandidateItem | ValueRankingItem): item is ValueRankingItem {
  return 'value' in item && typeof item.value === 'number';
}

export function hasNumber(field: ResolvedField): boolean {
  return field.value !== null && field.value !== undefined && field.value !== '' && field.state !== 'missing';
}

export function resolveChartKind(block: AnyBlock, raw: ChartBlockData): ChartKind {
  const candidate = raw.kind ?? ('kind' in block ? block.kind : undefined);
  switch (candidate) {
    case 'line':
    case 'area':
    case 'bar':
    case 'stacked_bar':
    case 'pie':
    case 'donut':
    case 'heatmap':
    case 'gauge':
    case 'progress':
    case 'scatter':
    case 'sankey':
      return candidate;
  }
  if ((raw.categories?.length ?? 0) > 0) return 'bar';
  if ((raw.slices?.length ?? 0) > 0) return 'donut';
  if (raw.field) return 'gauge';
  if ((raw.links?.length ?? 0) > 0) return 'sankey';
  if ((raw.points?.length ?? 0) > 0) return 'heatmap';
  return 'line';
}

function seriesHasPoints(data: ChartBlockData): boolean {
  return (data.series ?? []).some(s => s.points.some(([, v]) => typeof v === 'number' && Number.isFinite(v)));
}

/**
 * How much a block can show on a cover: 0 nothing (never picked), 1 thin (one number, picked only
 * when nothing better exists), 2 a full visual.
 */
function coverWeight(block: AnyBlock): 0 | 1 | 2 {
  if (block.state === 'missing' || block.state === 'empty' || !block.data) return 0;
  const data = block.data;
  switch (block.type) {
    case 'chart': {
      const chart = data as ChartBlockData;
      const kind = resolveChartKind(block, chart);
      if (kind === 'line' || kind === 'area') return seriesHasPoints(chart) ? 2 : 0;
      if (kind === 'bar' || kind === 'stacked_bar') return (chart.categories?.length ?? 0) > 0 ? 2 : 0;
      if (kind === 'pie' || kind === 'donut') return (chart.slices ?? []).some(s => s.value > 0) ? 2 : 0;
      if (kind === 'gauge' || kind === 'progress') return chart.field && hasNumber(chart.field) ? 2 : 0;
      if (kind === 'sankey') return (chart.links?.length ?? 0) > 0 ? 2 : 0;
      return (chart.points?.length ?? 0) > 0 ? 2 : 0;
    }
    case 'sparkline':
      return seriesHasPoints(data as ChartBlockData) ? 2 : 0;
    case 'topology':
      return ((data as TopologyBlockData).nodes?.length ?? 0) > 0 ? 2 : 0;
    case 'comparison':
      return ((data as ComparisonBlockData).items?.length ?? 0) > 0 ? 2 : 0;
    case 'scorecard':
      return 2;
    case 'ranking':
      return ((data as RankingBlockData).items?.length ?? 0) > 0 ? 2 : 0;
    case 'stats': {
      const shown = ((data as StatsBlockData).items ?? []).filter(hasNumber).length;
      return shown >= 2 ? 2 : shown === 1 ? 1 : 0;
    }
    case 'timeline':
      return ((data as TimelineBlockData).events?.length ?? 0) > 0 ? 2 : 0;
    case 'visual_canvas': {
      const vc = data as VisualCanvasBlockData;
      return (vc.summary_notes?.length ?? 0) > 0 ||
        (vc.rows?.length ?? 0) > 0 ||
        Boolean(vc.subtitle?.trim() || vc.caption?.trim() || vc.title?.trim())
        ? 2
        : 0;
    }
    case 'table': {
      const tb = data as TableBlockData;
      return (tb.columns?.length ?? 0) > 0 && (tb.rows?.length ?? 0) > 0 ? 2 : 0;
    }
    case 'checklist':
      return ((data as ChecklistBlockData).items?.length ?? 0) > 0 ? 2 : 0;
    case 'kv':
      return ((data as KvBlockData).pairs?.length ?? 0) > 0 ? 2 : 0;
    default:
      return 0;
  }
}

export function pickCoverBlocks(snapshot?: PageSnapshot, cover?: CoverBlock[] | null) {
  const blocks: ReadonlyArray<AnyBlock> =
    snapshot?.blocks && snapshot.blocks.length > 0 ? snapshot.blocks : (cover ?? []);

  let conclusion = '';
  for (const blk of blocks) {
    if (blk.state === 'missing' || blk.state === 'empty' || !blk.data) continue;
    if (blk.type === 'callout') {
      const data = blk.data as CalloutBlockData | undefined;
      const cleaned = cleanCoverSummary(data?.points?.[0] ?? blk.title ?? '');
      if (cleaned) {
        conclusion = cleaned;
        break;
      }
    }
    if (blk.type === 'text') {
      const data = blk.data as TextBlockData | undefined;
      const cleaned = cleanCoverSummary(data?.body ?? blk.title ?? '');
      if (cleaned) {
        conclusion = cleaned;
        break;
      }
    }
  }

  let primaryVisual: AnyBlock | undefined;
  let thinVisual: AnyBlock | undefined;
  for (const targetType of VISUAL_PRIORITY) {
    for (const blk of blocks) {
      if (blk.type !== targetType) continue;
      const weight = coverWeight(blk);
      if (weight === 2) {
        primaryVisual = blk;
        break;
      }
      if (weight === 1 && !thinVisual) thinVisual = blk;
    }
    if (primaryVisual) break;
  }

  return { conclusion, primaryVisual: primaryVisual ?? thinVisual };
}

export function timelineTone(kind: string): string {
  if (kind === 'alert' || kind === 'first_alert' || kind === 'alert_fired' || kind === 'alert_fired_created') {
    return 'var(--color-bad)';
  }
  if (kind === 'onset' || kind === 'root_cause' || kind.startsWith('restart')) return 'var(--color-warn)';
  if (kind === 'recovery' || kind === 'resolved' || kind === 'alert_recovered') {
    return 'var(--color-ok)';
  }
  return 'var(--color-dim)';
}
