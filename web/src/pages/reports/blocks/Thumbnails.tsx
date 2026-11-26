import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatMetricValue, splitMetricValue } from '../format';
import { usePageLabels } from '../labels';
import type {
  CalloutBlockData,
  ChartBlockData,
  ChartKind,
  ChecklistBlockData,
  ComparisonBlockData,
  CoverBlock,
  KvBlockData,
  PageKind,
  PageSnapshot,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  ValueRankingItem,
} from '../types';
import { PreviewChartSvg } from './chart/PreviewChartSvg';

function cleanCoverSummary(raw: string): string {
  return raw
    .replace(/\{\{[^}]+\}\}/g, '')
    .replace(/\{[a-zA-Z0-9_.-]+\}/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

const VISUAL_PRIORITY: ReadonlyArray<string> = [
  'chart',
  'sparkline',
  'topology',
  'comparison',
  'scorecard',
  'ranking',
  'stats',
  'timeline',
  'table',
  'checklist',
  'kv',
];

function isUsableBlock(blk: ResolvedBlock | CoverBlock): boolean {
  return blk.state !== 'missing' && blk.state !== 'empty' && Boolean(blk.data);
}

function pickCoverBlocks(snapshot?: PageSnapshot, cover?: CoverBlock[] | null) {
  const blocks: ReadonlyArray<ResolvedBlock | CoverBlock> =
    snapshot?.blocks && snapshot.blocks.length > 0 ? snapshot.blocks : (cover ?? []);

  let conclusion = '';
  for (const blk of blocks) {
    if (!isUsableBlock(blk)) continue;
    if (blk.type === 'callout') {
      const data = blk.data as CalloutBlockData | undefined;
      const point = data?.points?.[0] ?? blk.title ?? '';
      const cleaned = cleanCoverSummary(point);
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

  let primaryVisual: ResolvedBlock | CoverBlock | undefined;
  for (const targetType of VISUAL_PRIORITY) {
    const found = blocks.find(blk => blk.type === targetType && isUsableBlock(blk));
    if (found) {
      primaryVisual = found;
      break;
    }
  }

  return { conclusion, primaryVisual };
}

function CoverMiniTopology({ data }: { data: TopologyBlockData }) {
  const nodes = (data.nodes ?? []).slice(0, 4);
  const edges = data.edges ?? [];
  if (nodes.length === 0) return null;

  const w = 280;
  const h = 74;
  const stepX = nodes.length === 1 ? w / 2 : (w - 64) / (nodes.length - 1);
  const coords = nodes.map((node, i) => ({
    id: String(node.id),
    label: node.name || String(node.id),
    status: node.status,
    x: nodes.length === 1 ? w / 2 : 32 + i * stepX,
    y: i % 2 === 0 ? 28 : 44,
  }));
  const posMap = new Map(coords.map(c => [c.id, c]));

  const toneColor = (status?: string) => {
    const s = (status ?? '').toLowerCase();
    if (s === 'bad' || s === 'error' || s === 'critical' || s === 'failed') return 'var(--color-bad)';
    if (s === 'warn' || s === 'warning' || s === 'degraded') return 'var(--color-warn)';
    if (s === 'ok' || s === 'healthy' || s === 'normal') return 'var(--color-ok)';
    return 'var(--color-info)';
  };

  return (
    <svg viewBox={`0 0 ${w} ${h}`} className="block h-[74px] w-full" aria-hidden="true">
      {edges.slice(0, 6).map((edge, idx) => {
        const from = posMap.get(edge.from);
        const to = posMap.get(edge.to);
        if (!from || !to) return null;
        return (
          <line
            key={`${edge.from}-${edge.to}-${idx}`}
            x1={from.x}
            y1={from.y}
            x2={to.x}
            y2={to.y}
            stroke="var(--color-line-strong)"
            strokeWidth="1.5"
          />
        );
      })}
      {coords.map(node => (
        <g key={node.id}>
          <circle cx={node.x} cy={node.y} r="7" fill="var(--color-panel)" stroke={toneColor(node.status)} strokeWidth="2" />
          <text
            x={node.x}
            y={node.y + 18}
            textAnchor="middle"
            fill="var(--color-muted)"
            fontSize="10"
          >
            {node.label.slice(0, 12)}
          </text>
        </g>
      ))}
    </svg>
  );
}

function isValueRankingItem(item: RcaCandidateItem | ValueRankingItem): item is ValueRankingItem {
  return 'value' in item && typeof item.value === 'number';
}

function resolveChartKind(block: ResolvedBlock | CoverBlock, raw: ChartBlockData): ChartKind {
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

function CoverMiniVisual({ block }: { block: ResolvedBlock | CoverBlock }) {
  const { t } = useTranslation('reports');
  const { resolveLabel, resolveTimelineEvent } = usePageLabels();
  const data = block.data;
  if (!data) return null;

  if (block.type === 'chart') {
    const rawChart = data as ChartBlockData;
    const chartData: ChartBlockData = {
      ...rawChart,
      kind: resolveChartKind(block, rawChart),
    };
    return (
      <div className="max-h-[104px] overflow-hidden">
        <PreviewChartSvg data={chartData} compact />
      </div>
    );
  }

  if (block.type === 'sparkline') {
    const sp = data as ChartBlockData;
    const chartData: ChartBlockData = {
      ...sp,
      kind: 'line',
      series: sp.series ?? [],
    };
    return (
      <div className="max-h-[104px] overflow-hidden">
        <PreviewChartSvg data={chartData} compact />
      </div>
    );
  }

  if (block.type === 'topology') {
    return <CoverMiniTopology data={data as TopologyBlockData} />;
  }

  if (block.type === 'ranking') {
    const items = ((data as RankingBlockData).items ?? []).slice(0, 3);
    if (items.length === 0) return null;
    const numericItems = items.map(it => {
      if (isValueRankingItem(it)) {
        return {
          label: it.label,
          value: it.value,
          display: formatMetricValue(it.value, it.unit),
        };
      }
      const score = typeof it.bar === 'number' ? it.bar : 0;
      return {
        label: it.object || it.id || '—',
        value: score,
        display: typeof it.bar === 'number' ? formatMetricValue(it.bar, 'ratio') : '—',
      };
    });
    const maxVal = Math.max(1e-6, ...numericItems.map(it => Math.abs(it.value)));
    return (
      <div className="flex flex-col gap-1.5">
        {numericItems.map((item, idx) => {
          const pct = Math.max(8, Math.round((Math.abs(item.value) / maxVal) * 100));
          return (
            <div key={idx} className="flex flex-col gap-0.5">
              <div className="flex items-center justify-between gap-2 text-[11px] leading-[15px]">
                <span className="truncate text-fg">{item.label}</span>
                <span className="shrink-0 font-medium tabular-nums lining-nums text-muted">{item.display}</span>
              </div>
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-panel-2">
                <div
                  className="h-full rounded-full"
                  style={{ width: `${pct}%`, background: `var(--chart-cat-${(idx % 5) + 1})` }}
                />
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  if (block.type === 'scorecard') {
    const sc = data as ScorecardBlockData;
    const dims = (sc.dimensions ?? []).slice(0, 3);
    return (
      <div className="flex items-center justify-between gap-3">
        <div className="flex shrink-0 items-baseline gap-1">
          <span className="text-[22px] font-semibold leading-[26px] tracking-tight tabular-nums lining-nums text-fg">
            {sc.score === null || sc.score === undefined ? '—' : Math.round(sc.score)}
          </span>
          <span className="text-[11px] text-dim">{t('scorecard.outOf100')}</span>
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          {dims.map(dim => (
            <div key={dim.key} className="flex items-center gap-2 text-[11px] leading-[15px]">
              <span className="w-16 shrink-0 truncate text-muted">
                {t(`scorecard.dimensions.${dim.key}`, { defaultValue: dim.key })}
              </span>
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-panel-2">
                <div
                  className="h-full rounded-full"
                  style={{
                    width: `${Math.max(6, Math.min(100, Math.round(dim.score ?? 0)))}%`,
                    background: 'var(--chart-cat-1)',
                  }}
                />
              </div>
            </div>
          ))}
        </div>
      </div>
    );
  }

  if (block.type === 'comparison') {
    const pairs = ((data as ComparisonBlockData).items ?? []).slice(0, 2);
    if (pairs.length === 0) return null;
    return (
      <div className="flex flex-col divide-y divide-line">
        {pairs.map((pair, idx) => {
          const pairLabel = pair.label_key ? t(pair.label_key, { defaultValue: pair.label ?? '' }) : (pair.label ?? '');
          const beforeVal =
            typeof pair.before?.value === 'number'
              ? formatMetricValue(pair.before.value, pair.before.unit)
              : String(pair.before?.value ?? '—');
          const afterVal =
            typeof pair.after?.value === 'number'
              ? formatMetricValue(pair.after.value, pair.after.unit)
              : String(pair.after?.value ?? '—');
          return (
            <div key={idx} className="flex items-center justify-between gap-2 py-1 text-[11px] leading-[15px] first:pt-0 last:pb-0">
              <span className="truncate text-muted">{pairLabel}</span>
              <div className="flex shrink-0 items-center gap-1.5 tabular-nums lining-nums">
                <span className="text-dim">{beforeVal}</span>
                <span className="text-dim">→</span>
                <span className="font-semibold text-fg">{afterVal}</span>
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  if (block.type === 'stats') {
    const items = ((data as StatsBlockData).items ?? []).slice(0, 3);
    if (items.length === 0) return null;
    const cols = items.length === 2 ? 'grid-cols-2' : 'grid-cols-3';
    return (
      <div className={`grid ${cols} gap-2`}>
        {items.map((item, idx) => {
          const split = splitMetricValue(item.value, item.unit);
          const toneClass =
            item.compare?.tone === 'bad'
              ? 'text-bad'
              : item.compare?.tone === 'ok'
                ? 'text-ok'
                : 'text-fg';
          return (
            <div key={idx} className="min-w-0">
              <div className="truncate text-[11px] leading-[15px] text-dim">
                {resolveLabel(item.label_key, item.label, item.label_params) || item.pick}
              </div>
              <div className={`mt-0.5 flex items-baseline gap-0.5 truncate tabular-nums lining-nums ${toneClass}`}>
                <span className="text-[16px] font-semibold leading-[20px]">{split.num}</span>
                {split.unit ? <span className="text-[11px] font-normal text-muted">{split.unit}</span> : null}
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  if (block.type === 'timeline') {
    const events = ((data as TimelineBlockData).events ?? []).slice(0, 2);
    if (events.length === 0) return null;
    return (
      <div className="flex flex-col gap-1.5">
        {events.map((ev, idx) => (
          <div key={idx} className="flex items-start gap-2 text-[11px] leading-[16px]">
            <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-info" />
            <span className="truncate text-fg">{resolveTimelineEvent(ev)}</span>
          </div>
        ))}
      </div>
    );
  }

  if (block.type === 'table') {
    const tb = data as TableBlockData;
    const cols = (tb.columns ?? []).slice(0, 3);
    const rows = (tb.rows ?? []).slice(0, 2);
    if (cols.length === 0 || rows.length === 0) return null;
    return (
      <div className="flex flex-col divide-y divide-line text-[11px] leading-[16px]">
        {rows.map((row, rIdx) => {
          const c0 = row[cols[0].key];
          const c1 = cols[1] ? row[cols[1].key] : undefined;
          return (
            <div key={rIdx} className="flex items-center justify-between gap-2 py-1 first:pt-0 last:pb-0">
              <span className="truncate text-fg">{String(c0 ?? '—')}</span>
              {cols[1] ? (
                <span className="shrink-0 font-medium tabular-nums lining-nums text-muted">
                  {typeof c1 === 'number' ? formatMetricValue(c1) : String(c1 ?? '—')}
                </span>
              ) : null}
            </div>
          );
        })}
      </div>
    );
  }

  if (block.type === 'checklist') {
    const items = ((data as ChecklistBlockData).items ?? []).slice(0, 2);
    if (items.length === 0) return null;
    return (
      <div className="flex flex-col gap-1 text-[11px] leading-[16px]">
        {items.map((item, idx) => {
          const text = item.label_key
            ? String(t(item.label_key, { ...(item.label_params ?? {}), defaultValue: item.text ?? '' }))
            : (item.text ?? '');
          return (
            <div key={idx} className="flex items-center justify-between gap-2">
              <span className="truncate text-fg">{text}</span>
              <span className="shrink-0 text-dim">{t(`checklist.${item.result}`, { defaultValue: item.result })}</span>
            </div>
          );
        })}
      </div>
    );
  }

  if (block.type === 'kv') {
    const pairs = ((data as KvBlockData).pairs ?? []).slice(0, 2);
    if (pairs.length === 0) return null;
    return (
      <div className="flex flex-col gap-1 text-[11px] leading-[16px]">
        {pairs.map((pair, idx) => {
          const label = pair.label_key ? t(pair.label_key, { defaultValue: pair.key ?? '' }) : (pair.key ?? '');
          const rawVal = pair.field ? pair.field.value : pair.text;
          const unit = pair.field?.unit;
          return (
            <div key={idx} className="flex items-center justify-between gap-2">
              <span className="truncate text-dim">{label}</span>
              <span className="shrink-0 tabular-nums lining-nums text-fg">
                {rawVal === null || rawVal === undefined
                  ? '—'
                  : typeof rawVal === 'number'
                    ? formatMetricValue(rawVal, unit)
                    : String(rawVal)}
              </span>
            </div>
          );
        })}
      </div>
    );
  }

  return null;
}

/**
 * Cover-style preview card for report gallery, template library, and assistant cards.
 * Uses native 1:1 readable layout: eyebrow + 14px title + 1-line conclusion + 1 primary mini-visual.
 */
export function CoverPreview({
  snapshot,
  cover,
  title,
  titleKey,
  titleTo,
  summary,
  summaryKey,
  object,
  templateLabel,
  partial,
  kind,
  example,
}: {
  snapshot?: PageSnapshot;
  cover?: CoverBlock[] | null;
  title?: string;
  titleKey?: string;
  titleTo?: string;
  summary?: string;
  summaryKey?: string;
  object?: string;
  path?: string;
  templateLabel?: string;
  partial?: boolean;
  status?: string;
  kind?: PageKind | string;
  example?: boolean;
}) {
  const { t } = useTranslation('reports');

  const resolvedTitle =
    (snapshot?.header?.title_key
      ? t(snapshot.header.title_key, { defaultValue: snapshot.header.title ?? '' })
      : snapshot?.header?.title) ||
    (titleKey ? t(titleKey, { defaultValue: title ?? '' }) : title) ||
    templateLabel ||
    (kind ? t(`kinds.${kind}`, { defaultValue: String(kind) }) : '');

  const rawSummary =
    (summaryKey ? t(summaryKey, { defaultValue: summary ?? '' }) : summary) ||
    (snapshot?.header?.summary_key
      ? t(snapshot.header.summary_key, { defaultValue: snapshot.header.summary ?? '' })
      : snapshot?.header?.summary) ||
    '';
  const resolvedSummary = cleanCoverSummary(rawSummary);

  const { conclusion, primaryVisual } = pickCoverBlocks(snapshot, cover);
  const note = conclusion || resolvedSummary;
  // Investigation reports often repeat the headline as the summary; show it once.
  const headlineNote = note && note.trim() !== resolvedTitle.trim() ? note : '';

  const eyebrowParts = [
    kind ? t(`kinds.${kind}`, { defaultValue: '' }) : '',
    templateLabel && templateLabel !== resolvedTitle ? templateLabel : '',
    object && object !== resolvedTitle ? object : '',
  ].filter((part, idx, arr) => Boolean(part) && arr.indexOf(part) === idx);


  return (
    <div className="relative flex min-h-[196px] w-full flex-col justify-between gap-3 bg-panel-2 p-3.5 text-left">
      <div className="min-w-0">
        {(eyebrowParts.length > 0 || example || partial) && (
          <div className="mb-1.5 flex items-center justify-between gap-2 text-[11px] leading-[15px]">
            <div className="flex min-w-0 items-center gap-1.5 truncate text-dim">
              {eyebrowParts.length > 0 && <span className="truncate">{eyebrowParts.join(' · ')}</span>}
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              {example && (
                <span className="rounded bg-panel px-1.5 py-0.5 text-[11px] font-medium text-accent-fg">
                  {t('templates.exampleBadge')}
                </span>
              )}
              {partial && (
                <span className="rounded bg-warn-soft px-1.5 py-0.5 text-[11px] font-medium text-warn">
                  {t('gallery.partialBadge')}
                </span>
              )}
            </div>
          </div>
        )}

        <h3 className="m-0 line-clamp-2 text-[14px] font-semibold leading-[20px] text-fg">
          {titleTo ? (
            <Link
              to={titleTo}
              className="text-inherit no-underline transition-colors hover:text-accent-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/60 after:absolute after:inset-0"
            >
              {resolvedTitle}
            </Link>
          ) : (
            resolvedTitle
          )}
        </h3>

        {headlineNote && (
          <p className="m-0 mt-1 line-clamp-1 text-[12px] leading-[18px] text-muted">
            {headlineNote}
          </p>
        )}
      </div>

      {primaryVisual ? (
        <div className="rounded-md border border-line/70 bg-panel px-2.5 py-2">
          <CoverMiniVisual block={primaryVisual} />
        </div>
      ) : (
        <div className="flex h-[68px] items-center justify-center rounded-md border border-dashed border-line bg-panel/60 px-3 text-[11px] text-dim">
          {t('blocks.missingData')}
        </div>
      )}
    </div>
  );
}
