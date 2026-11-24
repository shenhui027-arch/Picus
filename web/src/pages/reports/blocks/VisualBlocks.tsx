import { ChevronRight, ExternalLink, Search } from 'lucide-react';
import { Fragment, useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatNumber } from '../../../lib/format';
import { Badge, Tooltip, type Tone } from '../../../ui';
import { cx } from '../../../ui/cx';
import { useTimezone, formatTime } from '../../incidents/time';
import { formatSpan } from '../../investigate/format';
import { CopyButton, Expand } from '../../mcp/parts';
import { extractInlineRefs, formatMetricValue } from '../format';
import { usePageLabels } from '../labels';
import { RefChips } from './RichText';
import type {
  ChartBlockData,
  ChartSeries,
  LogExcerptBlockData,
  RankingBlockData,
  RcaCandidateItem,
  RcaSupportItem,
  TimelineBlockData,
  TopologyBlockData,
  TopologyNodeCard,
  ValueRankingItem,
  WaterfallBlockData,
  WaterfallSpanRow,
} from '../types';

const seriesStrokes = [
  'var(--color-series-1)',
  'var(--color-series-2)',
  'var(--color-series-3)',
  'var(--color-series-4)',
  'var(--color-series-5)',
  'var(--color-series-6)',
];

const seriesBgClasses = [
  'bg-series-1',
  'bg-series-2',
  'bg-series-3',
  'bg-series-4',
  'bg-series-5',
  'bg-series-6',
];

const rcaDims = ['strength', 'trace', 'order', 'change', 'log'] as const;

function isRcaRanking(data: RankingBlockData): boolean {
  if (data.verdict !== undefined) return true;
  return (data.items ?? []).some(item => 'ranks' in item || 'object' in item);
}

function asSupport(item: RcaSupportItem | string): RcaSupportItem {
  return typeof item === 'string' ? { text: item } : item;
}

function RcaCandidateRow({
  index,
  item,
  maxBar,
}: {
  index: number;
  item: RcaCandidateItem;
  maxBar: number;
}) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca' });
  const timezone = useTimezone();
  const [open, setOpen] = useState(item.status === 'adopted');
  const neutral = new Set(item.neutral_signals ?? []);
  const barVal = typeof item.bar === 'number' && item.bar > 0 ? item.bar : null;
  const barPct = barVal !== null && maxBar > 0 ? Math.max(8, Math.round((barVal / maxBar) * 100)) : 0;

  const statusTone: Tone =
    item.status === 'adopted' ? 'ok' : item.status === 'excluded' ? 'neutral' : 'warn';
  const statusLabel =
    item.status === 'adopted'
      ? t('ranking.adopted')
      : item.status === 'excluded'
        ? t('ranking.excluded')
        : t('ranking.undecided');

  const reasonParts = extractInlineRefs(item.reason ?? '');
  const mergedRefs = [...new Set([...(item.refs ?? []), ...reasonParts.refs])];
  const supports = (item.supports ?? []).map(asSupport);
  const against = (item.against ?? []).map(asSupport);
  const onsetStr = item.onset?.start && !Number.isNaN(Date.parse(item.onset.start))
    ? formatClock(item.onset.start, timezone)
    : item.onset?.start;
  const firstFailure = item.first_failure?.service
    ? `${item.first_failure.service}${item.first_failure.operation ? ` · ${item.first_failure.operation}` : ''}${item.first_failure.peer ? ` → ${item.first_failure.peer}` : ''}`
    : null;

  return (
    <li className="rounded-lg border border-panel-2 bg-bg/45 px-3 py-2">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(prev => !prev)}
          className="motion-fast flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1.5 text-left transition-colors hover:text-accent-fg"
        >
          <span className="w-4 shrink-0 font-mono text-xs tabular-nums text-dim">{index + 1}</span>
          <span className="max-w-[180px] truncate font-mono text-[13px] font-semibold text-fg">
            {item.object ?? tInv('unknown')}
          </span>
          {item.kind && (
            <Badge tone="neutral">{tInv(`kind.${item.kind}`, { defaultValue: item.kind })}</Badge>
          )}
          <div className="flex min-w-[100px] flex-1 items-center gap-2">
            <div className="h-2 min-w-[72px] max-w-[180px] flex-1 overflow-hidden rounded-full bg-panel-2">
              {barVal !== null ? (
                <div
                  className={cx(
                    'h-full rounded-full transition-[width] motion-base',
                    item.status === 'adopted'
                      ? 'bg-ok'
                      : item.status === 'excluded'
                        ? 'bg-dim/70'
                        : 'bg-accent-fg',
                  )}
                  style={{ width: `${barPct}%` }}
                />
              ) : (
                <div className="h-full w-full border border-dashed border-line-strong/60 bg-transparent" />
              )}
            </div>
            <div className="hidden items-center gap-1 sm:flex" aria-hidden>
              {rcaDims.map(dim => {
                const rank = item.ranks?.[dim];
                const known = typeof rank === 'number' && rank > 0 && !neutral.has(dim);
                return (
                  <Tooltip
                    key={dim}
                    content={`${tInv(`signal.${dim}`)}: ${known ? `#${rank}` : tInv('unknown')}`}
                  >
                    <span
                      className={cx(
                        'size-1.5 rounded-full',
                        known ? (item.status === 'adopted' ? 'bg-ok' : 'bg-accent-fg') : 'bg-line-strong',
                      )}
                    />
                  </Tooltip>
                );
              })}
            </div>
          </div>
          <Badge tone={statusTone}>{statusLabel}</Badge>
          <ChevronRight
            size={14}
            aria-hidden
            className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')}
          />
        </button>
        <RefChips refs={mergedRefs} />
      </div>

      {reasonParts.clean && (
        <p className="m-0 mt-1 truncate pl-6 text-xs text-muted" title={reasonParts.clean}>
          {reasonParts.clean}
        </p>
      )}

      <Expand open={open}>
        <div className="mt-2 flex flex-col gap-2 border-t border-panel-2 pt-2 pl-6 text-xs">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted">
            <span className="font-mono text-[11px] text-dim">
              {t('ranking.coverage', { count: item.coverage ?? 0, total: 5 })}
            </span>
            {rcaDims.map(dim => {
              const rank = item.ranks?.[dim];
              const known = typeof rank === 'number' && rank > 0 && !neutral.has(dim);
              return (
                <span key={dim} className="inline-flex items-center gap-1">
                  <span className="text-dim">{tInv(`signal.${dim}`)}</span>
                  <span className={cx('font-mono tabular-nums', known ? 'font-semibold text-fg' : 'text-dim')}>
                    {known ? `#${rank}` : tInv('unknown')}
                  </span>
                </span>
              );
            })}
          </div>
          {(firstFailure || onsetStr) && (
            <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted">
              {firstFailure && (
                <span>
                  {tInv('firstFailure')} <span className="font-mono text-code-fg">{firstFailure}</span>
                </span>
              )}
              {onsetStr && (
                <span>
                  {tInv('onset')} <span className="font-mono text-code-fg">{onsetStr}</span>
                </span>
              )}
            </div>
          )}
          {supports.length + against.length > 0 && (
            <ul className="m-0 flex list-none flex-col gap-1 p-0">
              {supports.map((s, idx) => (
                <li key={`s-${idx}`} className="flex items-start gap-1.5 text-muted">
                  <Badge tone="ok">{tInv('supports')}</Badge>
                  <span className="min-w-0 flex-1 break-words">{s.text}</span>
                </li>
              ))}
              {against.map((a, idx) => (
                <li key={`a-${idx}`} className="flex items-start gap-1.5 text-muted">
                  <Badge tone="warn">{tInv('against')}</Badge>
                  <span className="min-w-0 flex-1 break-words">{a.text}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      </Expand>
    </li>
  );
}

/** RCA 5-dimension ranking or generic metric/log ranking with horizontal bars. */
export function RankingBlock({ data }: { data: RankingBlockData }) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca' });

  if (isRcaRanking(data)) {
    const items = (data.items ?? []) as RcaCandidateItem[];
    if (data.verdict === 'no_anomaly') {
      return (
        <div className="rounded-lg border border-panel-2 bg-bg/40 px-3 py-2.5 text-[13px] text-muted">
          {tInv('noAnomaly')}
        </div>
      );
    }
    const maxBar = Math.max(
      1,
      ...items.map(item => (typeof item.bar === 'number' && item.bar > 0 ? item.bar : 0)),
    );
    return (
      <div className="flex flex-col gap-2">
        {data.verdict === 'insufficient_baseline' && (
          <p className="m-0 rounded-md border border-warn/35 bg-warn-soft/40 px-2.5 py-1.5 text-xs text-warn">
            {tInv('insufficientBaseline', {
              have: data.baseline_minutes ?? tInv('missing'),
              need: data.baseline_required_minutes ?? 30,
            })}
          </p>
        )}
        {data.ambiguous_scope && data.ambiguous_scope.length > 0 && (
          <p className="m-0 text-xs text-warn">{tInv('reason.ambiguous_scope')}</p>
        )}
        {items.length === 0 ? (
          <p className="m-0 text-xs text-dim">{tInv('noCandidates')}</p>
        ) : (
          <ol className="m-0 flex list-none flex-col gap-1.5 p-0">
            {items.map((item, idx) => (
              <RcaCandidateRow key={item.id ?? idx} index={idx} item={item} maxBar={maxBar} />
            ))}
          </ol>
        )}
      </div>
    );
  }

  const items = (data.items ?? []) as ValueRankingItem[];
  if (items.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }
  const maxVal = Math.max(1e-9, ...items.map(item => Math.abs(item.value || 0)));

  return (
    <ol className="m-0 flex list-none flex-col gap-2 p-0">
      {items.map((item, idx) => {
        const pct = Math.max(4, Math.min(100, Math.round((Math.abs(item.value) / maxVal) * 100)));
        return (
          <li key={`${item.label}-${idx}`} className="flex flex-col gap-1">
            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="flex min-w-0 items-center gap-1.5">
                <span className="w-4 shrink-0 font-mono text-dim">{idx + 1}</span>
                {item.level && <Badge tone={item.level === 'error' ? 'bad' : 'warn'}>{item.level}</Badge>}
                <span className="truncate font-mono text-fg" title={item.label}>{item.label}</span>
              </span>
              <span className="shrink-0 font-mono font-semibold tabular-nums text-fg">
                {formatMetricValue(item.value, item.unit)}
              </span>
            </div>
            <div className="h-1.5 overflow-hidden rounded-full bg-panel-2">
              <div className="h-full rounded-full bg-accent-fg" style={{ width: `${pct}%` }} />
            </div>
          </li>
        );
      })}
    </ol>
  );
}

function eventDotClass(kind: string): string {
  switch (kind) {
    case 'first_alert':
    case 'alert':
    case 'alert_fired':
    case 'alert_fired_created':
      return 'bg-bad ring-bad/25';
    case 'onset':
    case 'root_cause':
    case 'restart':
      return 'bg-warn ring-warn/25';
    case 'recovery':
    case 'resolved':
    case 'alert_recovered':
      return 'bg-ok ring-ok/25';
    case 'investigation_started':
    case 'investigation_finished':
      return 'bg-accent-fg ring-accent-fg/25';
    default:
      return 'bg-info ring-info/25';
  }
}

/** Event timeline: horizontal rail when <= 6 points in wide containers, vertical timeline otherwise. */
export function TimelineBlock({ data }: { data: TimelineBlockData }) {
  const { t } = useTranslation('reports');
  const { resolveTimelineEvent } = usePageLabels();
  const timezone = useTimezone();
  const events = data.events ?? [];
  if (events.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const useHorizontal = events.length <= 6;
  const showHoriz = events.length >= 5 ? 'hidden @[560px]:block' : 'hidden @[460px]:block';
  const showVert = events.length >= 5 ? '@[560px]:hidden' : '@[460px]:hidden';

  return (
    <div className="@container flex flex-col gap-2">
      {useHorizontal && (
        <div className={showHoriz}>
          <div className="relative flex w-full items-start justify-between gap-2 pt-1">
            <div aria-hidden className="absolute left-4 right-4 top-[13px] h-px bg-line-strong" />
            {events.map((event, idx) => {
              const iso = new Date(event.at).toISOString();
              const shortClock = formatClock(iso, timezone);
              const fullClock = formatClock(iso, timezone, true);
              const label = resolveTimelineEvent(event);
              return (
                <div key={`${event.at}-${idx}`} className="relative z-[1] flex min-w-0 flex-1 flex-col items-center text-center">
                  <Tooltip content={`${fullClock}${event.ref ? ` · ${event.ref}` : ''}`}>
                    <span
                      tabIndex={0}
                      className={cx('mt-1.5 size-2.5 rounded-full ring-4', eventDotClass(event.kind))}
                    />
                  </Tooltip>
                  <time dateTime={iso} className="mt-1.5 font-mono text-[11px] tabular-nums text-fg">
                    {shortClock}
                  </time>
                  <span className="mt-0.5 line-clamp-2 max-w-[120px] break-words text-[11px] leading-4 text-muted" title={label}>
                    {label}
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      )}

      <ol className={cx('m-0 flex list-none flex-col gap-1.5 p-0', useHorizontal && showVert)}>
        {events.map((event, idx) => {
          const iso = new Date(event.at).toISOString();
          const label = resolveTimelineEvent(event);
          return (
            <li key={`${event.at}-${idx}`} className="flex items-start gap-2.5 text-xs leading-5">
              <span aria-hidden className={cx('mt-1.5 size-2 shrink-0 rounded-full ring-2', eventDotClass(event.kind))} />
              <Tooltip content={formatClock(iso, timezone, true)}>
                <time dateTime={iso} className="w-16 shrink-0 font-mono tabular-nums text-dim">
                  {formatTime(iso, timezone)}
                </time>
              </Tooltip>
              <span className="min-w-0 flex-1 break-words text-fg">{label}</span>
              {event.ref && <RefChips refs={[event.ref]} maxVisible={1} />}
            </li>
          );
        })}
      </ol>

      {(data.omitted ?? 0) > 0 && (
        <p className="m-0 text-[11px] text-dim">{t('timeline.omitted', { count: data.omitted })}</p>
      )}
    </div>
  );
}

const topoLayerColors: Record<string, { bg: string; line: string; fg: string }> = {
  application: { bg: 'var(--color-topo-app-bg)', line: 'var(--color-topo-app-line)', fg: 'var(--color-topo-app-fg)' },
  service: { bg: 'var(--color-topo-svc-bg)', line: 'var(--color-topo-svc-line)', fg: 'var(--color-topo-svc-fg)' },
  workload: { bg: 'var(--color-topo-wl-bg)', line: 'var(--color-topo-wl-line)', fg: 'var(--color-topo-wl-fg)' },
  middleware: { bg: 'var(--color-topo-mw-bg)', line: 'var(--color-topo-mw-line)', fg: 'var(--color-topo-mw-fg)' },
  datastore: { bg: 'var(--color-topo-mw-bg)', line: 'var(--color-topo-mw-line)', fg: 'var(--color-topo-mw-fg)' },
  device: { bg: 'var(--color-topo-dev-bg)', line: 'var(--color-topo-dev-line)', fg: 'var(--color-topo-dev-fg)' },
  host: { bg: 'var(--color-topo-dev-bg)', line: 'var(--color-topo-dev-line)', fg: 'var(--color-topo-dev-fg)' },
  network: { bg: 'var(--color-topo-net-bg)', line: 'var(--color-topo-net-line)', fg: 'var(--color-topo-net-fg)' },
};

function clipText(s: string, max: number): string {
  return s.length > max ? `${s.slice(0, max - 1)}…` : s;
}

/** Pure SVG 1–2 hop mini topology graph reusing the console's layer tokens. */
export function TopologyBlock({ data }: { data: TopologyBlockData }) {
  const { t } = useTranslation('reports');
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  if (nodes.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const byHop = new Map<number, TopologyNodeCard[]>();
  for (const node of nodes) {
    const hop = node.hops ?? 0;
    const list = byHop.get(hop) ?? [];
    list.push(node);
    byHop.set(hop, list);
  }
  const hops = [...byHop.keys()].sort((a, b) => a - b);
  const maxRows = Math.max(1, ...hops.map(h => byHop.get(h)!.length));
  const svgW = 420;
  const rowH = 44;
  const padY = 14;
  const svgH = Math.max(120, padY * 2 + maxRows * rowH);
  const colW = svgW / Math.max(1, hops.length);
  const cardW = Math.min(124, Math.max(88, colW - 22));
  const cardH = 28;

  const pos = new Map<string, { x: number; y: number; w: number; h: number; node: TopologyNodeCard }>();
  hops.forEach((hop, colIdx) => {
    const list = byHop.get(hop)!;
    const totalH = list.length * rowH;
    const startY = (svgH - totalH) / 2 + (rowH - cardH) / 2;
    list.forEach((node, rowIdx) => {
      const id = String(node.id);
      const x = colIdx * colW + (colW - cardW) / 2;
      const y = startY + rowIdx * rowH;
      pos.set(id, { x, y, w: cardW, h: cardH, node });
    });
  });

  return (
    <div className="flex flex-col gap-2">
      <div className="rounded-lg border border-panel-2 bg-bg/50 p-2">
        <svg viewBox={`0 0 ${svgW} ${svgH}`} role="img" aria-label={t('topology.aria')} className="block h-auto w-full select-none">
          {edges.map((edge, idx) => {
            const from = pos.get(edge.from);
            const to = pos.get(edge.to);
            if (!from || !to) return null;
            const x1 = from.x + from.w;
            const y1 = from.y + from.h / 2;
            const x2 = to.x;
            const y2 = to.y + to.h / 2;
            const d = `M${x1} ${y1} C${(x1 + x2) / 2} ${y1}, ${(x1 + x2) / 2} ${y2}, ${x2} ${y2}`;
            const stroke =
              edge.state === 'bad'
                ? 'var(--color-bad)'
                : edge.state === 'warn'
                  ? 'var(--color-warn)'
                  : 'var(--color-topo-flow)';
            return (
              <path
                key={`${edge.from}-${edge.to}-${idx}`}
                d={d}
                fill="none"
                stroke={stroke}
                strokeWidth={edge.state === 'bad' ? 1.8 : 1.25}
                strokeOpacity={0.75}
              />
            );
          })}
          {[...pos.entries()].map(([id, box]) => {
            const { node } = box;
            const layerStyle = topoLayerColors[(node.kind ?? 'service').toLowerCase()] ?? topoLayerColors.service;
            const bad = node.status === 'bad' || node.status === 'down';
            const warn = node.status === 'warn' || node.status === 'degraded';
            const stroke = bad
              ? 'var(--color-bad)'
              : node.highlight
                ? 'var(--color-accent-fg)'
                : warn
                  ? 'var(--color-warn)'
                  : layerStyle.line;
            const dotColor = bad ? 'var(--color-bad)' : warn ? 'var(--color-warn)' : 'var(--color-ok)';
            const isCenter = id === data.center;
            return (
              <g key={id}>
                <title>{`${node.name}${node.kind ? ` (${node.kind})` : ''}`}</title>
                <rect
                  x={box.x}
                  y={box.y}
                  width={box.w}
                  height={box.h}
                  rx={6}
                  fill={bad ? 'var(--color-bad-soft)' : 'var(--color-topo-card)'}
                  stroke={stroke}
                  strokeWidth={isCenter || node.highlight ? 1.8 : 1.1}
                />
                <circle cx={box.x + 9} cy={box.y + box.h / 2} r={3} fill={dotColor} />
                <text
                  x={box.x + 16}
                  y={box.y + box.h / 2 + 3.5}
                  fill="var(--color-fg)"
                  fontSize="10.5"
                  fontFamily="var(--font-mono)"
                >
                  {clipText(node.name, Math.max(7, Math.floor((box.w - 22) / 6.2)))}
                </text>
              </g>
            );
          })}
        </svg>
      </div>
      {data.path && (
        <div className="flex justify-end">
          <Link to={data.path} className="inline-flex items-center gap-1 text-xs font-medium text-accent-fg hover:underline">
            <span>{t('topology.openFull')}</span>
            <ExternalLink size={12} aria-hidden />
          </Link>
        </div>
      )}
    </div>
  );
}

function orderWaterfallSpans(rows: WaterfallSpanRow[]): { row: WaterfallSpanRow; depth: number; key: string }[] {
  const byId = new Map<string, number>();
  rows.forEach((r, idx) => {
    if (r.span_id && !byId.has(r.span_id)) byId.set(r.span_id, idx);
  });
  const children = new Map<number, number[]>();
  const roots: number[] = [];
  rows.forEach((r, idx) => {
    const pIdx = r.parent_id ? byId.get(r.parent_id) : undefined;
    if (pIdx !== undefined && pIdx !== idx) {
      const list = children.get(pIdx) ?? [];
      list.push(idx);
      children.set(pIdx, list);
    } else {
      roots.push(idx);
    }
  });
  const visited = new Uint8Array(rows.length);
  const out: { row: WaterfallSpanRow; depth: number; key: string }[] = [];
  const walk = (indices: number[], depth: number) => {
    for (const idx of indices) {
      if (visited[idx]) continue;
      visited[idx] = 1;
      out.push({ row: rows[idx], depth, key: `${idx}-${rows[idx].span_id ?? idx}` });
      const kids = children.get(idx);
      if (kids) walk(kids, Math.min(depth + 1, 8));
    }
  };
  walk(roots, 0);
  rows.forEach((_, idx) => {
    if (!visited[idx]) walk([idx], 0);
  });
  return out;
}

/** Pure React/CSS span or time-range waterfall matching TraceDetail.tsx visual style. */
export function WaterfallBlock({
  data,
  truncated,
}: {
  data: WaterfallBlockData;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const rows = data.rows ?? [];
  const ordered = useMemo(
    () =>
      data.pick === 'ranges'
        ? rows.map((row, idx) => ({ row, depth: 0, key: `${idx}-${row.id ?? idx}` }))
        : orderWaterfallSpans(rows),
    [data.pick, rows],
  );

  if (rows.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const serviceColors = new Map<string, string>();
  for (const { row } of ordered) {
    const svc = row.service || 'default';
    if (!serviceColors.has(svc)) {
      serviceColors.set(svc, seriesBgClasses[serviceColors.size % seriesBgClasses.length]);
    }
  }

  const baseStart = data.pick === 'ranges' ? Math.min(...rows.map(r => r.start ?? 0)) : 0;
  const totalDuration =
    data.pick === 'ranges'
      ? Math.max(1, Math.max(...rows.map(r => r.end ?? baseStart)) - baseStart)
      : Math.max(1, data.duration_ms ?? Math.max(...rows.map(r => (r.offset_ms ?? 0) + r.duration_ms)));

  const toggle = (key: string) =>
    setExpanded(prev => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });

  return (
    <div className="flex flex-col gap-2">
      {(data.trace_id || data.path) && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
          <span className="font-mono">
            {data.trace_id && <span>{data.trace_id.slice(0, 16)}</span>}
            {data.duration_ms !== undefined && <span className="ml-2 text-fg">{formatSpan(data.duration_ms)}</span>}
          </span>
          {data.path && (
            <Link to={data.path} className="inline-flex items-center gap-1 font-medium text-accent-fg hover:underline">
              <span>{t('waterfall.openTrace')}</span>
              <ExternalLink size={12} aria-hidden />
            </Link>
          )}
        </div>
      )}

      <div className="overflow-x-auto rounded-lg border border-panel-2 bg-bg/40 p-2.5">
        <div className="min-w-[460px]">
          <div className="grid grid-cols-[190px_minmax(0,1fr)] gap-x-3 pb-1 text-[10.5px] font-mono tabular-nums text-dim" aria-hidden>
            <span>{t('waterfall.operation')}</span>
            <span className="flex justify-between">
              <span>0</span>
              <span>{formatMetricValue(totalDuration / 2, 'ms')}</span>
              <span>{formatMetricValue(totalDuration, 'ms')}</span>
            </span>
          </div>
          {ordered.map(({ row, depth, key }) => {
            const offset = data.pick === 'ranges' ? (row.start ?? baseStart) - baseStart : Math.max(0, row.offset_ms ?? 0);
            const left = Math.min(99, Math.max(0, (offset / totalDuration) * 100));
            const width = Math.min(100 - left, Math.max(1.2, (row.duration_ms / totalDuration) * 100));
            const isError = row.status === 'error' || row.status === 'bad';
            const isOpen = expanded.has(key);
            const svcColor = serviceColors.get(row.service || 'default') ?? seriesBgClasses[0];
            const title =
              data.pick === 'ranges'
                ? row.label || row.service || String(row.id ?? '')
                : `${row.service ?? ''}${row.operation ? ` · ${row.operation}` : ''}`;
            const entries = Object.entries(row.attributes ?? {});

            return (
              <div key={key} className="border-t border-panel-2/70">
                <button
                  type="button"
                  aria-expanded={isOpen}
                  onClick={() => toggle(key)}
                  className={cx(
                    'motion-fast grid min-h-[28px] w-full grid-cols-[190px_minmax(0,1fr)] items-center gap-x-3 rounded px-1 text-left transition-colors hover:bg-panel-2/60',
                    row.highlight && 'bg-accent-soft/40',
                  )}
                >
                  <span
                    className={cx('flex items-center gap-1.5 truncate font-mono text-[11.5px]', isError ? 'text-bad' : 'text-fg')}
                    style={{ paddingLeft: depth * 12 }}
                    title={title}
                  >
                    <span aria-hidden className={cx('size-1.5 shrink-0 rounded-sm', isError ? 'bg-bad' : svcColor)} />
                    <span className="truncate">{title}</span>
                  </span>
                  <span className="relative h-4">
                    <span
                      className={cx(
                        'absolute top-[3px] h-2.5 rounded-[3px]',
                        isError ? 'bg-bad' : svcColor,
                        row.highlight && 'ring-1 ring-accent-fg',
                      )}
                      style={{ left: `${left}%`, width: `${width}%` }}
                    />
                    <span
                      className="absolute top-0 whitespace-nowrap font-mono text-[10.5px] tabular-nums leading-4 text-muted"
                      style={left + width > 78 ? { right: `${100 - left + 1}%` } : { left: `${left + width + 1}%` }}
                    >
                      {formatMetricValue(row.duration_ms, 'ms')}
                    </span>
                  </span>
                </button>
                {isOpen && (
                  <div className="mb-1.5 ml-3 rounded bg-panel-2/60 px-2.5 py-1.5 font-mono text-[11px] leading-4 text-muted">
                    {row.status_message && <p className="m-0 text-bad-text">{row.status_message}</p>}
                    {entries.length > 0 ? (
                      <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-0.5">
                        {entries.slice(0, 8).map(([k, v]) => (
                          <Fragment key={k}>
                            <dt className="text-dim">{k}</dt>
                            <dd className="m-0 break-all text-code-fg">{String(v)}</dd>
                          </Fragment>
                        ))}
                      </dl>
                    ) : !row.status_message && (
                      <span className="text-dim">{t('waterfall.durationLabel', { value: formatMetricValue(row.duration_ms, 'ms') })}</span>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </div>

      {(truncated || (typeof data.total === 'number' && data.total > rows.length)) && (
        <p className="m-0 text-[11px] text-dim">
          {t('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })}
        </p>
      )}
    </div>
  );
}

const levelTone: Record<string, Tone> = {
  error: 'bad',
  fatal: 'bad',
  warn: 'warn',
  warning: 'warn',
  info: 'info',
  debug: 'neutral',
};

function HighlightedText({ text, highlight }: { text: string; highlight?: string }) {
  if (!highlight) return <>{text}</>;
  const idx = text.indexOf(highlight);
  if (idx < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, idx)}
      <mark className="rounded bg-mark px-0.5 text-fg">{highlight}</mark>
      {text.slice(idx + highlight.length)}
    </>
  );
}

/** Masked raw log lines in a code surface with level badges, site-timezone clock, and safe substring highlight. */
export function LogExcerptBlock({
  data,
  truncated,
}: {
  data: LogExcerptBlockData;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const timezone = useTimezone();
  const lines = data.lines ?? [];
  if (lines.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  return (
    <div className="flex flex-col gap-1.5">
      <div className="overflow-x-auto rounded-lg border border-line bg-code-bg p-2 font-mono text-[11.5px] leading-5 text-code-fg">
        {lines.map((entry, idx) => {
          const level = (entry.level ?? '').toLowerCase();
          return (
            <div
              key={`${entry.index}-${idx}`}
              className="flex items-start gap-2 rounded px-1.5 py-0.5 hover:bg-panel-2/40"
            >
              {entry.at !== undefined && (
                <span className="shrink-0 tabular-nums text-dim">
                  {formatClock(new Date(entry.at).toISOString(), timezone)}
                </span>
              )}
              {entry.level && <Badge tone={levelTone[level] ?? 'neutral'}>{entry.level}</Badge>}
              {(entry.service || entry.host) && (
                <span className="shrink-0 text-muted">{entry.service || entry.host}</span>
              )}
              <span className="min-w-0 flex-1 whitespace-pre-wrap break-all">
                <HighlightedText text={entry.line ?? ''} highlight={entry.highlight} />
              </span>
            </div>
          );
        })}
      </div>
      {(truncated || (typeof data.total === 'number' && data.total > lines.length)) && (
        <p className="m-0 text-[11px] text-dim">
          {t('blocks.showingRows', { shown: lines.length, total: data.total ?? lines.length })}
        </p>
      )}
    </div>
  );
}

function buildLinePaths(
  series: ChartSeries[],
  minT: number,
  maxT: number,
  minV: number,
  maxV: number,
  w: number,
  h: number,
  padX: number,
  padY: number,
): { d: string; areaD: string }[] {
  const spanT = Math.max(1, maxT - minT);
  const spanV = Math.max(1e-9, maxV - minV);
  const innerW = w - padX * 2;
  const innerH = h - padY * 2;
  const xOf = (t: number) => padX + ((t - minT) / spanT) * innerW;
  const yOf = (v: number) => padY + (1 - (v - minV) / spanV) * innerH;

  return series.map(s => {
    const segments: string[] = [];
    const areaSegments: string[] = [];
    let current: [number, number][] = [];
    const flush = () => {
      if (current.length === 0) return;
      const lineCmds = current
        .map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`)
        .join(' ');
      segments.push(lineCmds);
      if (current.length > 1) {
        const first = current[0];
        const last = current[current.length - 1];
        const base = padY + innerH;
        areaSegments.push(`${lineCmds} L${last[0].toFixed(1)} ${base.toFixed(1)} L${first[0].toFixed(1)} ${base.toFixed(1)} Z`);
      }
      current = [];
    };
    for (const [t, val] of s.points) {
      if (val === null || Number.isNaN(val)) {
        flush();
      } else {
        current.push([xOf(t), yOf(val)]);
      }
    }
    flush();
    return { d: segments.join(' '), areaD: areaSegments.join(' ') };
  });
}

function LineOrAreaChart({
  data,
  filled,
  compact,
}: {
  data: ChartBlockData;
  filled: boolean;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const timezone = useTimezone();
  const gradId = useId();
  const series = data.series ?? [];
  const allPoints = series.flatMap(s => s.points);
  const validVals = allPoints.map(([, v]) => v).filter((v): v is number => v !== null && !Number.isNaN(v));
  const times = allPoints.map(([ts]) => ts);

  if (series.length === 0 || validVals.length === 0 || times.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const thresholdVal =
    data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
      ? data.threshold.value
      : null;

  const minT = Math.min(...times);
  const maxT = Math.max(...times);
  const rawMinV = Math.min(...validVals, ...(thresholdVal !== null ? [thresholdVal] : []));
  const rawMaxV = Math.max(...validVals, ...(thresholdVal !== null ? [thresholdVal] : []));
  const minV = rawMinV > 0 && rawMinV < rawMaxV * 0.25 ? 0 : rawMinV;
  const maxV = rawMaxV === minV ? minV + 1 : rawMaxV;

  const w = 480;
  const h = compact ? 116 : 156;
  const padX = 8;
  const padY = 12;
  const paths = buildLinePaths(series, minT, maxT, minV, maxV, w, h, padX, padY);
  const unit = data.unit || series[0]?.unit;

  const hlStart = data.highlight?.start;
  const hlEnd = data.highlight?.end;
  const spanT = Math.max(1, maxT - minT);
  const xOf = (ts: number) => padX + ((ts - minT) / spanT) * (w - padX * 2);
  const yOf = (val: number) => padY + (1 - (val - minV) / Math.max(1e-9, maxV - minV)) * (h - padY * 2);

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {series.map((s, idx) => {
            const nums = s.points.map(([, v]) => v).filter((v): v is number => v !== null);
            const last = nums.length > 0 ? nums[nums.length - 1] : null;
            return (
              <span key={s.label || idx} className="inline-flex items-center gap-1.5">
                <span aria-hidden className="size-2 rounded-full" style={{ background: seriesStrokes[idx % seriesStrokes.length] }} />
                <span className="max-w-[160px] truncate text-muted">{s.label}</span>
                {last !== null && (
                  <span className="font-mono font-semibold tabular-nums text-fg">
                    {formatMetricValue(last, s.unit || unit)}
                  </span>
                )}
              </span>
            );
          })}
        </div>
        {thresholdVal !== null && (
          <span className="font-mono text-[11px] tabular-nums text-bad">
            {t('chart.threshold', { value: formatMetricValue(thresholdVal, data.threshold?.unit || unit) })}
          </span>
        )}
      </div>

      <svg viewBox={`0 0 ${w} ${h}`} className="block h-auto w-full overflow-visible" role="img" aria-label={t('chart.seriesAria')}>
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={seriesStrokes[0]} stopOpacity="0.22" />
            <stop offset="100%" stopColor={seriesStrokes[0]} stopOpacity="0.01" />
          </linearGradient>
        </defs>
        {[0, 0.5, 1].map(ratio => {
          const y = padY + ratio * (h - padY * 2);
          return <line key={ratio} x1={padX} y1={y} x2={w - padX} y2={y} stroke="var(--color-panel-2)" strokeWidth="1" />;
        })}
        {hlStart !== undefined && hlEnd !== undefined && (
          <rect
            x={Math.max(padX, xOf(hlStart))}
            y={padY}
            width={Math.max(2, Math.min(w - padX, xOf(hlEnd)) - Math.max(padX, xOf(hlStart)))}
            height={h - padY * 2}
            fill="var(--color-warn-soft)"
            fillOpacity="0.55"
          />
        )}
        {hlStart !== undefined && hlEnd === undefined && (
          <line
            x1={xOf(hlStart)}
            y1={padY}
            x2={xOf(hlStart)}
            y2={h - padY}
            stroke="var(--color-warn)"
            strokeDasharray="3 3"
            strokeWidth="1.2"
          />
        )}
        {thresholdVal !== null && (
          <line
            x1={padX}
            y1={yOf(thresholdVal)}
            x2={w - padX}
            y2={yOf(thresholdVal)}
            stroke="var(--color-bad)"
            strokeDasharray="4 3"
            strokeWidth="1.2"
          />
        )}
        {(filled || series.length === 1) && paths[0]?.areaD && (
          <path d={paths[0].areaD} fill={`url(#${gradId})`} />
        )}
        {paths.map((p, idx) => (
          <path
            key={idx}
            d={p.d}
            fill="none"
            stroke={seriesStrokes[idx % seriesStrokes.length]}
            strokeWidth="1.8"
            strokeLinejoin="round"
            strokeLinecap="round"
          />
        ))}
      </svg>

      <div className="flex items-center justify-between font-mono text-[10.5px] tabular-nums text-dim">
        <span>{formatTime(new Date(minT).toISOString(), timezone)}</span>
        <span>
          {formatMetricValue(minV, unit)} – {formatMetricValue(maxV, unit)}
        </span>
        <span>{formatTime(new Date(maxT).toISOString(), timezone)}</span>
      </div>
    </div>
  );
}

function BarOrStackedChart({ data, stacked }: { data: ChartBlockData; stacked: boolean }) {
  const { t } = useTranslation('reports');
  const rows = data.categories ?? [];
  if (rows.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;

  const labels: string[] = [];
  const seriesNames: string[] = [];
  const map = new Map<string, Map<string, number>>();
  for (const row of rows) {
    if (!labels.includes(row.label)) labels.push(row.label);
    const sName = row.series ?? 'default';
    if (!seriesNames.includes(sName)) seriesNames.push(sName);
    const group = map.get(row.label) ?? new Map<string, number>();
    group.set(sName, (group.get(sName) ?? 0) + row.value);
    map.set(row.label, group);
  }
  const unit = data.unit || rows[0]?.unit;
  const maxTotal = Math.max(
    1e-9,
    ...labels.map(label => {
      const g = map.get(label)!;
      return stacked ? [...g.values()].reduce((a, b) => a + b, 0) : Math.max(...g.values());
    }),
  );

  return (
    <div className="flex flex-col gap-2">
      {seriesNames.length > 1 && (
        <div className="flex flex-wrap gap-3 text-xs text-muted">
          {seriesNames.map((name, idx) => (
            <span key={name} className="inline-flex items-center gap-1.5">
              <span aria-hidden className="size-2 rounded-sm" style={{ background: seriesStrokes[idx % seriesStrokes.length] }} />
              <span>{name}</span>
            </span>
          ))}
        </div>
      )}
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
        {labels.map(label => {
          const group = map.get(label)!;
          const total = [...group.values()].reduce((a, b) => a + b, 0);
          return (
            <li key={label} className="flex items-center gap-2.5 text-xs">
              <span className="w-28 shrink-0 truncate font-mono text-muted" title={label}>{label}</span>
              <div className="flex h-2.5 min-w-0 flex-1 overflow-hidden rounded-full bg-panel-2">
                {seriesNames.map((sName, sIdx) => {
                  const v = group.get(sName) ?? 0;
                  if (v <= 0) return null;
                  const pct = (v / maxTotal) * 100;
                  return (
                    <div
                      key={sName}
                      className="h-full"
                      style={{
                        width: `${pct}%`,
                        background: seriesStrokes[sIdx % seriesStrokes.length],
                      }}
                    />
                  );
                })}
              </div>
              <span className="w-16 shrink-0 text-right font-mono font-semibold tabular-nums text-fg">
                {formatMetricValue(total, unit)}
              </span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

const sliceStatusColors: Record<string, string> = {
  pass: 'var(--color-ok)',
  ok: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  fail: 'var(--color-bad)',
  nodata: 'var(--color-line-strong)',
  other: 'var(--color-bar)',
};

function PieOrDonutChart({ data, donut }: { data: ChartBlockData; donut: boolean }) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const slices = data.slices ?? [];
  const total = slices.reduce((sum, s) => sum + Math.max(0, s.value), 0);
  if (slices.length === 0 || total <= 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const radius = donut ? 38 : 22;
  const circumference = 2 * Math.PI * radius;
  let offset = 0;

  return (
    <div className="flex flex-col items-start gap-4 sm:flex-row sm:items-center">
      <div className="relative size-[104px] shrink-0">
        <svg viewBox="0 0 100 100" className="size-full -rotate-90" role="img" aria-label={t('chart.pieAria')}>
          {slices.map((slice, idx) => {
            const frac = Math.max(0, slice.value) / total;
            const len = frac * circumference;
            const color =
              (slice.key && sliceStatusColors[slice.key]) ||
              seriesStrokes[idx % seriesStrokes.length];
            const el = (
              <circle
                key={`${slice.key ?? slice.label ?? idx}`}
                cx="50"
                cy="50"
                r={radius}
                fill="none"
                stroke={color}
                strokeWidth={donut ? 14 : 44}
                strokeDasharray={`${len} ${circumference}`}
                strokeDashoffset={-offset}
              />
            );
            offset += len;
            return el;
          })}
        </svg>
        {donut && (
          <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center">
            <span className="font-mono text-base font-bold tabular-nums text-fg">
              {formatNumber(total, { maximumFractionDigits: 0 })}
            </span>
          </div>
        )}
      </div>
      <ul className="m-0 grid min-w-0 flex-1 list-none grid-cols-1 gap-1.5 p-0 text-xs sm:grid-cols-2">
        {slices.map((slice, idx) => {
          const color =
            (slice.key && sliceStatusColors[slice.key]) ||
            seriesStrokes[idx % seriesStrokes.length];
          const label = resolveSliceLabel(slice.key, slice.label);
          const pct = (Math.max(0, slice.value) / total) * 100;
          return (
            <li key={`${slice.key ?? slice.label ?? idx}`} className="flex items-center justify-between gap-2 rounded bg-bg/40 px-2 py-1">
              <span className="flex min-w-0 items-center gap-1.5">
                <span aria-hidden className="size-2 shrink-0 rounded-full" style={{ background: color }} />
                <span className="truncate text-muted">{label}</span>
              </span>
              <span className="shrink-0 font-mono font-semibold tabular-nums text-fg">
                {formatMetricValue(slice.value, slice.unit)}{' '}
                <span className="font-normal text-dim">({formatNumber(pct, { maximumFractionDigits: 0 })}%)</span>
              </span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function GaugeOrProgressChart({ data }: { data: ChartBlockData }) {
  const { t } = useTranslation('reports');
  const field = data.field;
  const val = typeof field?.value === 'number' && !Number.isNaN(field.value) ? field.value : null;
  if (!field || field.state === 'missing' || val === null) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }
  const unit = field.unit || data.unit;
  const pct = unit === 'ratio' ? Math.max(0, Math.min(100, val * 100)) : Math.max(0, Math.min(100, val));
  const tone = pct >= 90 ? 'stroke-bad text-bad' : pct >= 75 ? 'stroke-warn text-warn' : 'stroke-ok text-ok';

  if (data.kind === 'progress') {
    return (
      <div className="flex flex-col gap-1.5">
        <div className="flex items-baseline justify-between text-xs">
          <span className="text-muted">{field.label || field.pick}</span>
          <span className="font-mono text-base font-semibold tabular-nums text-fg">
            {formatMetricValue(val, unit)}
          </span>
        </div>
        <div className="h-2.5 overflow-hidden rounded-full bg-panel-2">
          <div className={cx('h-full rounded-full', pct >= 90 ? 'bg-bad' : pct >= 75 ? 'bg-warn' : 'bg-ok')} style={{ width: `${pct}%` }} />
        </div>
      </div>
    );
  }

  const r = 42;
  const arcLen = Math.PI * r;
  return (
    <div className="flex flex-col items-center gap-1 py-1">
      <svg viewBox="0 0 110 64" className="w-36" role="img" aria-label={formatMetricValue(val, unit)}>
        <path d="M 13 55 A 42 42 0 0 1 97 55" fill="none" stroke="var(--color-panel-2)" strokeWidth="9" strokeLinecap="round" />
        <path
          d="M 13 55 A 42 42 0 0 1 97 55"
          fill="none"
          strokeWidth="9"
          strokeLinecap="round"
          strokeDasharray={`${(pct / 100) * arcLen} ${arcLen}`}
          className={tone.split(' ')[0]}
        />
        <text x="55" y="51" textAnchor="middle" fill="var(--color-fg)" fontSize="15" fontWeight="700" fontFamily="var(--font-mono)">
          {formatMetricValue(val, unit)}
        </text>
      </svg>
    </div>
  );
}

function HeatmapChart({ data }: { data: ChartBlockData }) {
  const { t } = useTranslation('reports');
  const points = data.points ?? [];
  if (points.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  const xs = [...new Set(points.map(p => String(p.x)))];
  const ys = [...new Set(points.map(p => String(p.y)))];
  const cellMap = new Map<string, number>();
  let maxV = 0;
  for (const p of points) {
    const v = typeof p.value === 'number' ? p.value : 0;
    cellMap.set(`${p.x}\0${p.y}`, v);
    if (v > maxV) maxV = v;
  }
  const cellW = 18;
  const cellH = 14;
  const w = xs.length * cellW;
  const h = ys.length * cellH;
  return (
    <div className="overflow-x-auto">
      <svg viewBox={`0 0 ${Math.max(120, w)} ${Math.max(40, h)}`} className="block h-auto max-h-48 w-full" role="img" aria-label={t('chart.heatmapAria')}>
        {ys.map((yVal, yi) =>
          xs.map((xVal, xi) => {
            const v = cellMap.get(`${xVal}\0${yVal}`) ?? 0;
            const alpha = maxV > 0 ? Math.max(0.12, v / maxV) : 0.1;
            return (
              <rect
                key={`${xi}-${yi}`}
                x={xi * cellW + 1}
                y={yi * cellH + 1}
                width={cellW - 2}
                height={cellH - 2}
                rx={2}
                fill="var(--color-accent-fg)"
                fillOpacity={alpha}
              >
                <title>{`${xVal} / ${yVal}: ${formatMetricValue(v, data.unit)}`}</title>
              </rect>
            );
          }),
        )}
      </svg>
    </div>
  );
}

function ScatterOrSankeyChart({ data }: { data: ChartBlockData }) {
  const { t } = useTranslation('reports');
  if (data.kind === 'sankey') {
    const links = data.links ?? [];
    if (links.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    return (
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-xs">
        {links.slice(0, 12).map((link, idx) => (
          <li key={idx} className="flex items-center justify-between gap-2 rounded bg-bg/40 px-2.5 py-1 font-mono">
            <span className="truncate text-fg">{link.from} → {link.to}</span>
            <span className="shrink-0 font-semibold tabular-nums text-accent-fg">{formatMetricValue(link.value, data.unit)}</span>
          </li>
        ))}
      </ul>
    );
  }
  const points = data.points ?? [];
  if (points.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  const numsX = points.map(p => Number(p.x)).filter(Number.isFinite);
  const numsY = points.map(p => Number(p.y)).filter(Number.isFinite);
  if (numsX.length === 0 || numsY.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  const minX = Math.min(...numsX);
  const maxX = Math.max(minX + 1, ...numsX);
  const minY = Math.min(...numsY);
  const maxY = Math.max(minY + 1, ...numsY);
  return (
    <svg viewBox="0 0 360 120" className="block h-auto w-full" role="img" aria-label={t('chart.scatterAria')}>
      <rect x="8" y="8" width="344" height="104" fill="none" stroke="var(--color-panel-2)" />
      {points.map((p, idx) => {
        const cxPos = 12 + ((Number(p.x) - minX) / (maxX - minX)) * 336;
        const cyPos = 108 - ((Number(p.y) - minY) / (maxY - minY)) * 96;
        return (
          <circle key={idx} cx={cxPos} cy={cyPos} r={3} fill={seriesStrokes[idx % 3]} fillOpacity={0.85}>
            <title>{`${p.label ? `${p.label}: ` : ''}(${p.x}, ${p.y})`}</title>
          </circle>
        );
      })}
    </svg>
  );
}

/** Pure SVG sparkline block (<=3 series, threshold line, highlight window). */
export function SparklineBlock({ data, compact }: { data: ChartBlockData; compact?: boolean }) {
  return <LineOrAreaChart data={data} filled={(data.series?.length ?? 0) <= 1} compact={compact} />;
}

/** Batch 2 pure-SVG chart block supporting all 11 declared chart kinds without loading ECharts. */
export function ChartBlock({ data, compact }: { data: ChartBlockData; compact?: boolean }) {
  switch (data.kind) {
    case 'line':
      return <LineOrAreaChart data={data} filled={false} compact={compact} />;
    case 'area':
      return <LineOrAreaChart data={data} filled compact={compact} />;
    case 'bar':
      return <BarOrStackedChart data={data} stacked={false} />;
    case 'stacked_bar':
      return <BarOrStackedChart data={data} stacked />;
    case 'pie':
      return <PieOrDonutChart data={data} donut={false} />;
    case 'donut':
      return <PieOrDonutChart data={data} donut />;
    case 'gauge':
    case 'progress':
      return <GaugeOrProgressChart data={data} />;
    case 'heatmap':
      return <HeatmapChart data={data} />;
    case 'scatter':
    case 'sankey':
      return <ScatterOrSankeyChart data={data} />;
    default:
      return <LineOrAreaChart data={data} filled={false} compact={compact} />;
  }
}

export function CopyQueryInline({ query, label }: { query: string; label: string }) {
  return (
    <span className="inline-flex items-center gap-1 text-xs text-dim">
      <Search size={12} aria-hidden />
      <CopyButton text={query} label={label} showText={false} />
    </span>
  );
}
