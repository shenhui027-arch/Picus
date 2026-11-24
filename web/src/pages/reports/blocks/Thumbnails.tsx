import { Lock, Sparkles } from 'lucide-react';
import { useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../../ui/cx';
import { formatMetricValue } from '../format';
import { usePageLabels } from '../labels';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  CoverBlock,
  EvidenceBlockData,
  KvBlockData,
  LogExcerptBlockData,
  PageKind,
  RankingBlockData,
  RcaCandidateItem,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TimelineBlockData,
  TopologyBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from '../types';

const CANVAS_W = 480;
const CANVAS_H = 270;

type ThumbSlot = 'top' | 'half' | 'wide' | 'single';

const thumbSeriesColors = [
  'var(--color-series-1)',
  'var(--color-series-2)',
  'var(--color-series-3)',
  'var(--color-series-4)',
  'var(--color-series-5)',
];

const cardFrame = 'h-full overflow-hidden rounded-lg border border-line/80 bg-panel/90';

function ThumbStats({ data, slot }: { data: StatsBlockData; slot: ThumbSlot }) {
  const { resolveLabel } = usePageLabels();
  const items = (data.items ?? []).slice(0, 4);
  if (items.length === 0) return <ThumbSkeletonLines rows={2} framed />;

  const isHalf = slot === 'half';
  const cols = isHalf
    ? 'grid-cols-2 gap-1.5'
    : items.length <= 2
      ? 'grid-cols-2 gap-2'
      : items.length === 3
        ? 'grid-cols-3 gap-2'
        : 'grid-cols-4 gap-2';

  return (
    <div className={cx('grid h-full', cols)}>
      {items.map((item, idx) => {
        const missing = item.state === 'missing' || item.value === null || item.value === undefined;
        const label = resolveLabel(item.label_key, item.label) || item.pick;
        const valText = missing ? '—' : formatMetricValue(item.value, item.unit);
        const valueSize = isHalf
          ? valText.length > 7
            ? 'text-[11.5px]'
            : 'text-[14px]'
          : valText.length > 8
            ? 'text-[13px]'
            : 'text-[17px]';
        return (
          <div
            key={idx}
            className={cx(
              'flex min-w-0 flex-col justify-between overflow-hidden border border-line/80 bg-panel/90',
              isHalf ? 'rounded-md px-2 py-1.5' : 'rounded-lg px-2.5 py-2',
            )}
          >
            <span className={cx('block truncate font-medium text-dim', isHalf ? 'text-[10px] leading-3' : 'text-[11px] leading-3.5')}>
              {label}
            </span>
            <span className={cx('block truncate font-mono font-semibold tabular-nums leading-tight', valueSize, missing ? 'text-dim' : 'text-fg')}>
              {valText}
            </span>
          </div>
        );
      })}
    </div>
  );
}

function ThumbCallout({
  title,
  titleKey,
  data,
}: {
  title?: string;
  titleKey?: string;
  data: CalloutBlockData;
}) {
  const { resolveLabel } = usePageLabels();
  const label = resolveLabel(titleKey, title) || '—';
  const border =
    data.tone === 'ok'
      ? 'border-l-ok bg-ok-soft/30'
      : data.tone === 'bad'
        ? 'border-l-bad bg-bad-soft/40'
        : data.tone === 'warn'
          ? 'border-l-warn bg-warn-soft/35'
          : 'border-l-info bg-info-soft/30';
  return (
    <div className={cx('flex h-full items-center overflow-hidden rounded-lg border border-panel-2 border-l-[3px] px-3 py-2', border)}>
      <span className="line-clamp-2 text-[12.5px] font-medium leading-[17px] text-fg">{label}</span>
    </div>
  );
}

function ThumbScorecard({ data, slot }: { data: ScorecardBlockData; slot: ThumbSlot }) {
  const score = typeof data.score === 'number' && !Number.isNaN(data.score) ? Math.round(data.score) : null;
  const r = 16;
  const c = 2 * Math.PI * r;
  const stroke =
    score === null
      ? 'var(--color-line-strong)'
      : score >= 85
        ? 'var(--color-ok)'
        : score >= 60
          ? 'var(--color-warn)'
          : 'var(--color-bad)';
  const ringSize = slot === 'top' ? 'size-11' : 'size-14';
  return (
    <div className={cx(cardFrame, 'flex items-center gap-3 px-3 py-2')}>
      <svg viewBox="0 0 42 42" className={cx(ringSize, 'shrink-0 -rotate-90')} aria-hidden>
        <circle
          cx="21"
          cy="21"
          r={r}
          fill="none"
          stroke="var(--color-panel-2)"
          strokeWidth="4"
          strokeDasharray={score === null ? '2.5 2.5' : undefined}
        />
        {score !== null && (
          <circle
            cx="21"
            cy="21"
            r={r}
            fill="none"
            stroke={stroke}
            strokeWidth="4"
            strokeLinecap="round"
            strokeDasharray={c}
            strokeDashoffset={c * (1 - score / 100)}
          />
        )}
      </svg>
      <div className="min-w-0 flex-1">
        <span className="block font-mono text-[18px] font-bold tabular-nums leading-5 text-fg">
          {score === null ? '—' : score}
        </span>
        {data.coverage && (
          <span className="mt-0.5 block truncate font-mono text-[11px] tabular-nums text-dim">
            {`${data.coverage.passed ?? 0}/${data.coverage.judged ?? 0}`}
          </span>
        )}
      </div>
    </div>
  );
}

function ThumbRanking({ data }: { data: RankingBlockData }) {
  const { t } = useTranslation('reports');
  if (data.verdict === 'no_anomaly') {
    return (
      <div className={cx(cardFrame, 'flex items-center justify-center px-3 py-2 text-[11.5px] text-dim')}>
        {t('thumb.noAnomaly')}
      </div>
    );
  }
  const items = (data.items ?? []).slice(0, 3);
  if (items.length === 0) return <ThumbSkeletonLines rows={3} framed />;
  const isRca = data.verdict !== undefined || items.some(i => 'ranks' in i || 'object' in i);
  if (isRca) {
    const rcaItems = items as RcaCandidateItem[];
    const maxBar = Math.max(1, ...rcaItems.map(i => (typeof i.bar === 'number' ? i.bar : 0)));
    return (
      <div className={cx(cardFrame, 'flex flex-col justify-center gap-2 px-2.5 py-2')}>
        {rcaItems.map((item, idx) => {
          const pct = typeof item.bar === 'number' && item.bar > 0 ? Math.max(14, (item.bar / maxBar) * 100) : 0;
          const color = item.status === 'adopted' ? 'bg-ok' : item.status === 'excluded' ? 'bg-dim/60' : 'bg-accent-fg';
          return (
            <div key={idx} className="flex items-center gap-2 text-[11px] leading-4">
              <span className="w-[78px] shrink-0 truncate font-mono text-muted">{item.object ?? `#${idx + 1}`}</span>
              <span className="h-2 flex-1 overflow-hidden rounded-full bg-panel-2">
                {pct > 0 && <span className={cx('block h-full rounded-full', color)} style={{ width: `${pct}%` }} />}
              </span>
            </div>
          );
        })}
      </div>
    );
  }
  const valItems = items as ValueRankingItem[];
  const maxVal = Math.max(1e-9, ...valItems.map(i => Math.abs(i.value || 0)));
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-2 px-2.5 py-2')}>
      {valItems.map((item, idx) => (
        <div key={idx} className="flex items-center gap-2 text-[11px] leading-4">
          <span className="w-[78px] shrink-0 truncate font-mono text-muted">{item.label}</span>
          <span className="h-2 flex-1 overflow-hidden rounded-full bg-panel-2">
            <span
              className="block h-full rounded-full bg-accent-fg"
              style={{ width: `${Math.max(12, (Math.abs(item.value) / maxVal) * 100)}%` }}
            />
          </span>
        </div>
      ))}
    </div>
  );
}

function ThumbTimeline({ data }: { data: TimelineBlockData }) {
  const { t } = useTranslation('reports');
  const events = (data.events ?? []).slice(0, 6);
  if (events.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  const minT = Math.min(...events.map(e => e.at));
  const maxT = Math.max(minT + 1, ...events.map(e => e.at));
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-1.5 px-3 py-2')}>
      <svg viewBox="0 0 200 32" className="block h-8 w-full" aria-hidden>
        <line x1="12" y1="16" x2="188" y2="16" stroke="var(--color-line-strong)" strokeWidth="2" strokeLinecap="round" />
        {events.map((ev, idx) => {
          const x = events.length === 1 ? 100 : 14 + ((ev.at - minT) / (maxT - minT)) * 172;
          const fill =
            ev.kind.includes('alert')
              ? 'var(--color-bad)'
              : ev.kind.includes('recovery') || ev.kind.includes('resolved')
                ? 'var(--color-ok)'
                : ev.kind.includes('investigation')
                  ? 'var(--color-accent-fg)'
                  : 'var(--color-warn)';
          return (
            <g key={idx}>
              <circle cx={x} cy="16" r="7" fill={fill} fillOpacity="0.2" />
              <circle cx={x} cy="16" r="3.8" fill={fill} />
            </g>
          );
        })}
      </svg>
      <div className="flex items-center justify-between text-[10px] font-mono text-dim">
        <span>{t('blocks.defaultTitle.timeline')}</span>
        <span>{t('thumb.eventsCount', { count: data.total ?? events.length })}</span>
      </div>
    </div>
  );
}

function ThumbTopology({ data }: { data: TopologyBlockData }) {
  const nodes = (data.nodes ?? []).slice(0, 6);
  if (nodes.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  const edges = data.edges ?? [];
  const byHop = new Map<number, typeof nodes>();
  for (const n of nodes) {
    const hop = Math.min(2, Math.max(0, n.hops ?? 0));
    const list = byHop.get(hop) ?? [];
    list.push(n);
    byHop.set(hop, list);
  }
  const hops = [...byHop.keys()].sort((a, b) => a - b);
  const pos = new Map<string, { x: number; y: number }>();
  hops.forEach((hop, cIdx) => {
    const list = byHop.get(hop)!;
    const x = hops.length === 1 ? 100 : 28 + (cIdx / (hops.length - 1)) * 144;
    list.forEach((n, rIdx) => {
      const y = list.length === 1 ? 38 : 16 + (rIdx / (list.length - 1)) * 44;
      pos.set(String(n.id), { x, y });
    });
  });

  return (
    <div className={cx(cardFrame, 'flex items-center justify-center p-2')}>
      <svg viewBox="0 0 200 76" className="block h-full w-full" aria-hidden>
        {edges.slice(0, 8).map((e, idx) => {
          const a = pos.get(e.from);
          const b = pos.get(e.to);
          if (!a || !b) return null;
          return (
            <line
              key={idx}
              x1={a.x}
              y1={a.y}
              x2={b.x}
              y2={b.y}
              stroke={e.state === 'bad' ? 'var(--color-bad)' : 'var(--color-topo-flow)'}
              strokeWidth="1.6"
            />
          );
        })}
        {nodes.map((n, idx) => {
          const p = pos.get(String(n.id));
          if (!p) return null;
          const fill =
            n.status === 'bad'
              ? 'var(--color-bad)'
              : n.highlight
                ? 'var(--color-accent-fg)'
                : n.status === 'warn'
                  ? 'var(--color-warn)'
                  : 'var(--color-topo-svc-line)';
          return (
            <g key={idx}>
              <circle cx={p.x} cy={p.y} r={n.id === data.center ? 7.5 : 5.5} fill={fill} fillOpacity="0.22" />
              <circle cx={p.x} cy={p.y} r={n.id === data.center ? 4.8 : 3.6} fill={fill} />
            </g>
          );
        })}
      </svg>
    </div>
  );
}

function ThumbChart({ block }: { block: CoverBlock }) {
  const { resolveSliceLabel } = usePageLabels();
  const data = (block.data ?? {}) as ChartBlockData;
  const kind = block.type === 'sparkline' ? 'line' : (data.kind || block.kind || 'line');

  if (kind === 'line' || kind === 'area') {
    const all = data.series ?? [];
    const lines = data.axis_units
      ? [all.find(s => !s.axis), all.find(s => s.axis === 1)].filter(s => s !== undefined)
      : all.slice(0, 3);
    const timestamps = lines.flatMap(s => s.points.map(([t]) => t));
    if (timestamps.length === 0) return <ThumbSkeletonLines rows={2} framed />;
    const minT = Math.min(...timestamps);
    const span = Math.max(1, Math.max(...timestamps) - minT);
    const range = (axis: number) => {
      const values = lines.filter(s => (s.axis ?? 0) === axis).flatMap(s => s.points.flatMap(([, v]) => typeof v === 'number' ? [v] : []));
      const lo = values.length ? Math.min(...values) : 0;
      const hi = values.length ? Math.max(...values) : lo;
      return [lo, Math.max(hi - lo, 1e-6)] as const;
    };
    const [lo, scale] = range(0);
    const threshold = typeof data.threshold?.value === 'number' ? data.threshold.value : null;
    const thY = threshold === null ? null : 62 - Math.min(1, Math.max(0, (threshold - lo) / scale)) * 50;
    return (
      <div className={cx(cardFrame, 'flex items-center px-2 py-1.5')}>
        <svg viewBox="0 0 200 72" className="block h-full w-full" aria-hidden>
          {lines.map((line, idx) => {
            const [minV, extent] = line.axis === 1 ? range(1) : [lo, scale];
            const color = data.palette === 'signals'
              ? line.unit === 'ratio' || line.unit === '%' ? 'var(--color-bad)' : 'var(--color-accent-fg)'
              : data.palette === 'capacity' && idx === 0 ? 'var(--color-accent-fg)' : thumbSeriesColors[idx % thumbSeriesColors.length];
            const coords = line.points.map(([t, v]) => v === null ? null : [
              (6 + (t - minT) / span * 188).toFixed(1), (62 - (v - minV) / extent * 50).toFixed(1),
            ]);
            const d = coords.map((point, i) => point ? `${i > 0 && coords[i - 1] ? 'L' : 'M'}${point.join(' ')}` : '').join(' ');
            const area = kind === 'area' && coords.length > 1 && coords.every(point => point !== null);
            return (
              <g key={idx}>
                {area && <path d={`${d} L${coords.at(-1)?.[0]} 64 L${coords[0]?.[0]} 64 Z`} fill={color} fillOpacity="0.14" />}
                <path d={d} fill="none" stroke={color} strokeWidth="2.1" strokeLinejoin="round" strokeLinecap="round" />
                {coords.map((point, i) => point && !coords[i - 1] && !coords[i + 1]
                  ? <circle key={i} cx={point[0]} cy={point[1]} r="2" fill={color} /> : null)}
              </g>
            );
          })}
          {thY !== null && (
            <line x1="4" y1={thY} x2="196" y2={thY} stroke="var(--color-bad)" strokeDasharray="4 3" strokeWidth="1.2" />
          )}
        </svg>
      </div>
    );
  }

  if (kind === 'stacked_bar') {
    const rawCats = data.categories ?? [];
    if (rawCats.length === 0) return <ThumbSkeletonLines rows={2} framed />;
    const labels: string[] = [];
    const seriesNames: string[] = [];
    const grouped = new Map<string, Map<string, number>>();
    for (const c of rawCats) {
      if (!labels.includes(c.label) && labels.length < 6) labels.push(c.label);
      if (!labels.includes(c.label)) continue;
      const sName = c.series || 'value';
      if (!seriesNames.includes(sName)) seriesNames.push(sName);
      const g = grouped.get(c.label) ?? new Map<string, number>();
      g.set(sName, (g.get(sName) ?? 0) + Math.max(0, c.value));
      grouped.set(c.label, g);
    }
    const maxTotal = Math.max(
      1e-6,
      ...labels.map((l) => [...(grouped.get(l)?.values() ?? [])].reduce((a, b) => a + b, 0)),
    );
    const slotW = 180 / labels.length;
    const barW = Math.min(34, Math.max(10, slotW - 8));
    return (
      <div className={cx(cardFrame, 'flex items-center px-2 py-1.5')}>
        <svg viewBox="0 0 200 72" className="block h-full w-full" aria-hidden>
          {labels.map((label, idx) => {
            const x = 10 + idx * slotW + (slotW - barW) / 2;
            const g = grouped.get(label);
            let cursorY = 66;
            return seriesNames.map((sName, sIdx) => {
              const v = g?.get(sName) ?? 0;
              const h = Math.max(v > 0 ? 3 : 0, (v / maxTotal) * 56);
              cursorY -= h;
              return (
                <rect
                  key={`${idx}-${sIdx}`}
                  x={x}
                  y={cursorY}
                  width={barW}
                  height={h}
                  rx={sIdx === seriesNames.length - 1 ? 2 : 0}
                  fill={thumbSeriesColors[sIdx % thumbSeriesColors.length]}
                />
              );
            });
          })}
        </svg>
      </div>
    );
  }

  if (kind === 'bar') {
    const cats = (data.categories ?? []).slice(0, 6);
    if (cats.length === 0) return <ThumbSkeletonLines rows={2} framed />;
    if (data.orientation === 'horizontal') {
      const min = Math.min(0, ...cats.map(c => c.value));
      const span = Math.max(1e-6, Math.max(0, ...cats.map(c => c.value)) - min);
      const origin = 8 + (-min / span) * 184;
      return (
        <div className={cx(cardFrame, 'flex items-center px-2 py-1.5')}>
          <svg viewBox="0 0 200 72" className="block h-full w-full" aria-hidden>
            {cats.map((c, idx) => {
              const width = Math.abs(c.value) / span * 184;
              return <rect key={idx} x={c.value >= 0 ? origin : origin - width} y={6 + idx * 10} width={width} height="7" rx="2" fill="var(--color-accent-fg)" />;
            })}
          </svg>
        </div>
      );
    }
    const maxV = Math.max(1e-6, ...cats.map(c => c.value));
    const slotW = 180 / cats.length;
    const barW = Math.min(34, Math.max(10, slotW - 8));
    return (
      <div className={cx(cardFrame, 'flex items-center px-2 py-1.5')}>
        <svg viewBox="0 0 200 72" className="block h-full w-full" aria-hidden>
          {cats.map((c, idx) => {
            const h = Math.max(6, (c.value / maxV) * 56);
            const x = 10 + idx * slotW + (slotW - barW) / 2;
            return (
              <rect
                key={idx}
                x={x}
                y={66 - h}
                width={barW}
                height={h}
                rx={3}
                fill={thumbSeriesColors[idx % thumbSeriesColors.length]}
              />
            );
          })}
        </svg>
      </div>
    );
  }

  if (kind === 'pie' || kind === 'donut') {
    const slices = (data.slices ?? []).slice(0, 5);
    const total = slices.reduce((s, item) => s + Math.max(0, item.value), 0);
    if (total <= 0) return <ThumbSkeletonLines rows={2} framed />;
    const r = 17;
    const circ = 2 * Math.PI * r;
    let offset = 0;
    return (
      <div className={cx(cardFrame, 'flex items-center gap-3 px-3 py-2')}>
        <svg viewBox="0 0 46 46" className="size-[58px] shrink-0 -rotate-90" aria-hidden>
          {slices.map((s, idx) => {
            const len = (Math.max(0, s.value) / total) * circ;
            const color =
              s.key === 'pass'
                ? 'var(--color-ok)'
                : s.key === 'warn'
                  ? 'var(--color-warn)'
                  : s.key === 'fail'
                    ? 'var(--color-bad)'
                    : s.key === 'nodata'
                      ? 'var(--color-line-strong)'
                      : thumbSeriesColors[idx % thumbSeriesColors.length];
            const node = (
              <circle
                key={idx}
                cx="23"
                cy="23"
                r={kind === 'donut' ? r : 11}
                fill="none"
                stroke={color}
                strokeWidth={kind === 'donut' ? 6.5 : 22}
                strokeDasharray={`${len} ${circ}`}
                strokeDashoffset={-offset}
              />
            );
            offset += len;
            return node;
          })}
        </svg>
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          {slices.slice(0, 3).map((s, idx) => (
            <div key={idx} className="flex items-center justify-between gap-2 text-[11px] leading-4">
              <span className="truncate text-muted">{resolveSliceLabel(s.key, s.label)}</span>
              <span className="shrink-0 font-mono font-semibold tabular-nums text-fg">{s.value}</span>
            </div>
          ))}
        </div>
      </div>
    );
  }

  if (kind === 'heatmap') {
    const pts = data.points ?? [];
    if (pts.length > 0) {
      const xs: string[] = [];
      const ys: string[] = [];
      for (const p of pts) {
        if (!xs.includes(String(p.x)) && xs.length < 8) xs.push(String(p.x));
        if (!ys.includes(String(p.y)) && ys.length < 4) ys.push(String(p.y));
      }
      const cols = Math.max(1, xs.length);
      const rows = Math.max(1, ys.length);
      const maxVal = Math.max(1e-6, ...pts.map(p => (typeof p.value === 'number' ? p.value : 0)));
      const cellW = 188 / cols - 2;
      const cellH = 60 / rows - 2;
      return (
        <div className={cx(cardFrame, 'flex items-center px-2 py-1.5')}>
          <svg viewBox="0 0 200 72" className="block h-full w-full" aria-hidden>
            {pts.map((p, idx) => {
              const xi = xs.indexOf(String(p.x));
              const yi = ys.indexOf(String(p.y));
              if (xi < 0 || yi < 0) return null;
              const val = typeof p.value === 'number' ? p.value : 0;
              const op = 0.16 + Math.min(1, Math.max(0, val / maxVal)) * 0.8;
              return (
                <rect
                  key={idx}
                  x={6 + xi * (cellW + 2)}
                  y={6 + yi * (cellH + 2)}
                  width={cellW}
                  height={cellH}
                  rx="2"
                  fill="var(--color-accent-fg)"
                  fillOpacity={op}
                />
              );
            })}
          </svg>
        </div>
      );
    }
    return <ThumbSkeletonLines rows={2} framed />;
  }

  if (kind === 'gauge' || kind === 'progress') {
    const val = typeof data.field?.value === 'number' ? data.field.value : null;
    const pct = val === null ? 0 : Math.max(0, Math.min(100, data.field?.unit === 'ratio' ? val * 100 : val));
    return (
      <div className={cx(cardFrame, 'flex items-center justify-center px-2 py-1.5')}>
        <svg viewBox="0 0 120 64" className="block h-full w-full" aria-hidden>
          <path d="M 20 52 A 40 40 0 0 1 100 52" fill="none" stroke="var(--color-panel-2)" strokeWidth="8" strokeLinecap="round" />
          <path
            d="M 20 52 A 40 40 0 0 1 100 52"
            fill="none"
            stroke="var(--color-ok)"
            strokeWidth="8"
            strokeLinecap="round"
            strokeDasharray={`${(pct / 100) * 125.7} 125.7`}
          />
          <text x="60" y="50" textAnchor="middle" fill="var(--color-fg)" fontSize="13" fontFamily="var(--font-mono)" fontWeight="700">
            {val === null ? '—' : formatMetricValue(val, data.field?.unit || data.unit)}
          </text>
        </svg>
      </div>
    );
  }

  if (kind === 'scatter') {
    const pts = (data.points ?? []).slice(0, 12);
    const numsX = pts.map(p => Number(p.x)).filter(Number.isFinite);
    const numsY = pts.map(p => Number(p.y)).filter(Number.isFinite);
    if (numsX.length === 0 || numsY.length === 0) return <ThumbSkeletonLines rows={2} framed />;
    const minX = Math.min(...numsX);
    const maxX = Math.max(minX + 1, ...numsX);
    const minY = Math.min(...numsY);
    const maxY = Math.max(minY + 1, ...numsY);
    return (
      <div className={cx(cardFrame, 'flex items-center px-2 py-1.5')}>
        <svg viewBox="0 0 200 72" className="block h-full w-full" aria-hidden>
          {pts.map((p, idx) => {
            const cxPos = 14 + ((Number(p.x) - minX) / (maxX - minX)) * 172;
            const cyPos = 60 - ((Number(p.y) - minY) / (maxY - minY)) * 48;
            return <circle key={idx} cx={cxPos} cy={cyPos} r="4" fill={thumbSeriesColors[idx % thumbSeriesColors.length]} fillOpacity="0.88" />;
          })}
        </svg>
      </div>
    );
  }

  if (kind === 'sankey') {
    const links = (data.links ?? []).slice(0, 3);
    if (links.length === 0) return <ThumbSkeletonLines rows={2} framed />;
    return (
      <div className={cx(cardFrame, 'flex flex-col justify-center gap-1.5 px-2.5 py-2 text-[11px]')}>
        {links.map((l, idx) => (
          <div key={idx} className="flex items-center justify-between gap-2 font-mono">
            <span className="truncate text-muted">{`${l.from} → ${l.to}`}</span>
            <span className="shrink-0 font-semibold text-fg">{formatMetricValue(l.value, data.unit)}</span>
          </div>
        ))}
      </div>
    );
  }

  return <ThumbSkeletonLines rows={2} framed />;
}

function ThumbTable({ data }: { data: TableBlockData }) {
  const rows = (data.rows ?? []).slice(0, 3);
  const cols = (data.columns ?? []).slice(0, 3);
  if (rows.length === 0 || cols.length === 0) return <ThumbSkeletonLines rows={3} framed />;
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-1.5 px-2.5 py-2 text-[10.5px]')}>
      {rows.map((row, idx) => (
        <div key={idx} className="grid grid-cols-3 gap-2 rounded bg-bg/65 px-2 py-1 font-mono">
          {cols.map(col => (
            <span key={col.key} className="truncate text-muted">
              {row[col.key] !== undefined && row[col.key] !== null ? String(row[col.key]) : '—'}
            </span>
          ))}
        </div>
      ))}
    </div>
  );
}

function ThumbEvidence({ data }: { data: EvidenceBlockData }) {
  const counts = data.counts ?? {};
  const abnormal = counts.abnormal ?? 0;
  const total = data.total ?? (data.rows?.length ?? 0);
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-2 px-2.5 py-2')}>
      <div className="flex items-center justify-between font-mono text-[11px]">
        <span className={abnormal > 0 ? 'font-semibold text-bad' : 'font-semibold text-ok'}>{abnormal}/{total}</span>
      </div>
      <ThumbSkeletonLines rows={2} />
    </div>
  );
}

function ThumbChecklist({ data }: { data: ChecklistBlockData }) {
  const { resolveLabel } = usePageLabels();
  const items = (data.items ?? []).slice(0, 3);
  if (items.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-1.5 px-2.5 py-2 text-[11px]')}>
      {items.map((item, idx) => {
        const dot = item.result === 'pass' ? 'bg-ok' : item.result === 'fail' ? 'bg-bad' : 'bg-warn';
        const label = resolveLabel(item.label_key, item.text, item.label_params) || '—';
        return (
          <div key={idx} className="flex items-center gap-2">
            <span className={cx('size-2 shrink-0 rounded-full', dot)} />
            <span className="truncate text-muted">{label}</span>
          </div>
        );
      })}
    </div>
  );
}

function ThumbKv({ data }: { data: KvBlockData }) {
  const { resolveLabel } = usePageLabels();
  const pairs = (data.pairs ?? []).slice(0, 3);
  if (pairs.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-1.5 px-2.5 py-2 text-[11px]')}>
      {pairs.map((p, idx) => (
        <div key={idx} className="flex items-center justify-between gap-2">
          <span className="truncate text-dim">{resolveLabel(p.label_key, p.key)}</span>
          <span className="truncate font-mono font-medium text-fg">
            {p.field ? formatMetricValue(p.field.value, p.field.unit) : p.text || '—'}
          </span>
        </div>
      ))}
    </div>
  );
}

function ThumbComparison({ data }: { data: ComparisonBlockData }) {
  const items = (data.items ?? []).slice(0, 4);
  if (items.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  return (
    <div className="grid h-full grid-cols-2 gap-1.5">
      {items.map((item, idx) => (
        <div key={idx} className="flex items-center justify-between gap-1.5 rounded-md border border-line/80 bg-panel/90 px-2 py-1 text-[11px]">
          <span className="truncate text-dim">{item.label}</span>
          <span className={cx('font-mono font-semibold tabular-nums', item.tone === 'ok' ? 'text-ok' : item.tone === 'bad' ? 'text-bad' : 'text-info')}>
            {item.change !== undefined ? `${item.change > 0 ? '↑' : '↓'}${Math.abs(Math.round(item.change * 100))}%` : '—'}
          </span>
        </div>
      ))}
    </div>
  );
}

function ThumbActionList({ data }: { data: ActionListBlockData }) {
  const items = (data.items ?? []).slice(0, 3);
  if (items.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  return (
    <div className={cx(cardFrame, 'flex flex-col justify-center gap-1.5 px-2.5 py-2 text-[11px]')}>
      {items.map((item, idx) => (
        <div key={idx} className="flex items-center gap-2">
          <span className={cx('size-2 shrink-0 rounded-full', item.kind === 'read_only' ? 'bg-ok' : 'bg-warn')} />
          <span className="truncate text-muted">{item.title}</span>
        </div>
      ))}
    </div>
  );
}

function ThumbWaterfall({ data }: { data: WaterfallBlockData }) {
  const rows = (data.rows ?? []).slice(0, 4);
  if (rows.length === 0) return <ThumbSkeletonLines rows={3} framed />;
  return (
    <div className={cx(cardFrame, 'flex items-center px-2.5 py-2')}>
      <svg viewBox="0 0 200 60" className="block h-full w-full" aria-hidden>
        {rows.map((row, idx) => {
          const left = (idx * 24) % 72;
          const w = Math.max(32, 108 - idx * 14);
          return (
            <rect
              key={idx}
              x={left}
              y={idx * 14 + 4}
              width={w}
              height="8"
              rx="2.5"
              fill={row.status === 'error' ? 'var(--color-bad)' : thumbSeriesColors[idx % thumbSeriesColors.length]}
            />
          );
        })}
      </svg>
    </div>
  );
}

function ThumbLogExcerpt({ data }: { data: LogExcerptBlockData }) {
  const lines = (data.lines ?? []).slice(0, 3);
  if (lines.length === 0) return <ThumbSkeletonLines rows={2} framed />;
  return (
    <div className="flex h-full flex-col justify-center gap-2 overflow-hidden rounded-lg border border-line/80 bg-bg/90 p-2.5">
      {lines.map((l, idx) => (
        <div key={idx} className="flex items-center gap-2">
          <span className={cx('size-2 shrink-0 rounded-full', l.level?.toLowerCase() === 'error' ? 'bg-bad' : 'bg-warn')} />
          <span className="h-2 flex-1 rounded-full bg-panel-2" />
        </div>
      ))}
    </div>
  );
}

function ThumbSkeletonLines({ rows = 2, framed = false }: { rows?: number; framed?: boolean }) {
  return (
    <div
      className={cx('flex flex-col justify-center gap-2', framed ? cx(cardFrame, 'px-3 py-2') : 'py-0.5')}
      aria-hidden
    >
      {Array.from({ length: rows }, (_, idx) => (
        <span
          key={idx}
          className="block h-2 rounded-full bg-panel-2"
          style={{ width: `${idx % 2 === 0 ? 86 : 64}%` }}
        />
      ))}
    </div>
  );
}

/** Micro SVG/CSS preview for any of the 17 block types. */
export function BlockThumb({ block, slot = 'wide' }: { block: CoverBlock; slot?: ThumbSlot }) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  if (block.state === 'missing') {
    const label = resolveLabel(block.title_key, block.title) || block.key;
    return (
      <div className="flex h-full items-center justify-between overflow-hidden rounded-lg border border-dashed border-line-strong/70 bg-panel/40 px-3 py-2 text-[11px] text-dim">
        <span className="truncate">{label}</span>
        <span className="shrink-0">{t('blocks.missingShort')}</span>
      </div>
    );
  }
  switch (block.type) {
    case 'stats':
      return <ThumbStats data={(block.data ?? {}) as StatsBlockData} slot={slot} />;
    case 'callout':
      return <ThumbCallout title={block.title} titleKey={block.title_key} data={(block.data ?? {}) as CalloutBlockData} />;
    case 'scorecard':
      return <ThumbScorecard data={(block.data ?? {}) as ScorecardBlockData} slot={slot} />;
    case 'ranking':
      return <ThumbRanking data={(block.data ?? {}) as RankingBlockData} />;
    case 'timeline':
      return <ThumbTimeline data={(block.data ?? {}) as TimelineBlockData} />;
    case 'topology':
      return <ThumbTopology data={(block.data ?? {}) as TopologyBlockData} />;
    case 'sparkline':
    case 'chart':
      return <ThumbChart block={block} />;
    case 'table':
      return <ThumbTable data={(block.data ?? {}) as TableBlockData} />;
    case 'evidence':
      return <ThumbEvidence data={(block.data ?? {}) as EvidenceBlockData} />;
    case 'checklist':
      return <ThumbChecklist data={(block.data ?? {}) as ChecklistBlockData} />;
    case 'kv':
      return <ThumbKv data={(block.data ?? {}) as KvBlockData} />;
    case 'comparison':
      return <ThumbComparison data={(block.data ?? {}) as ComparisonBlockData} />;
    case 'action_list':
      return <ThumbActionList data={(block.data ?? {}) as ActionListBlockData} />;
    case 'waterfall':
      return <ThumbWaterfall data={(block.data ?? {}) as WaterfallBlockData} />;
    case 'log_excerpt':
      return <ThumbLogExcerpt data={(block.data ?? {}) as LogExcerptBlockData} />;
    case 'text':
    default:
      return <ThumbSkeletonLines rows={2} framed />;
  }
}

const topBandTypes = new Set(['stats', 'callout', 'scorecard', 'comparison', 'timeline']);

/**
 * Ongrid Artifacts style 16:9 thumbnail canvas: renders at a fixed 480x270 virtual
 * canvas and proportionally scales via ResizeObserver so contents never clip.
 */
export function CoverPreview({
  cover,
  summary,
  summaryKey,
  object,
  path,
  partial,
  status,
  kind,
  example,
}: {
  cover?: CoverBlock[] | null;
  summary?: string;
  summaryKey?: string;
  object?: string;
  path?: string;
  partial?: boolean;
  status?: string;
  kind?: PageKind | string;
  example?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const hostRef = useRef<HTMLDivElement>(null);
  const [scale, setScale] = useState(0.75);

  useLayoutEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    const update = () => {
      const width = el.clientWidth;
      if (width > 0) setScale(width / CANVAS_W);
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const blocks = (cover ?? []).slice(0, 3);
  const resolvedSummary = resolveLabel(summaryKey, summary);
  const statusDot =
    status === 'confirmed' || status === 'done'
      ? 'bg-ok'
      : status === 'awaiting_review' || status === 'inconclusive'
        ? 'bg-warn'
        : status === 'rejected'
          ? 'bg-dim'
          : 'bg-accent-fg';

  return (
    <div
      ref={hostRef}
      className="relative aspect-[16/9] w-full select-none overflow-hidden rounded-t-[11px] border-b border-line bg-code-bg"
    >
      <div
        style={{
          width: CANVAS_W,
          height: CANVAS_H,
          transform: `scale(${scale})`,
          transformOrigin: 'top left',
        }}
        className="absolute left-0 top-0 flex flex-col gap-2.5 bg-[radial-gradient(circle_at_top_left,color-mix(in_srgb,var(--color-accent)_9%,transparent),transparent_58%)] px-4 pb-3 pt-3.5"
      >
        <div className="flex h-[22px] shrink-0 items-center justify-between gap-2 text-[12px]">
          <span className="flex min-w-0 items-center gap-1.5">
            <span aria-hidden className={cx('size-2 shrink-0 rounded-full', statusDot)} />
            <span className="truncate font-mono text-muted">
              {object || (kind ? t(`kinds.${kind}`, { defaultValue: kind }) : path || 'page')}
            </span>
          </span>
          <span className="flex shrink-0 items-center gap-1.5">
            {example && (
              <span className="inline-flex items-center gap-1 rounded bg-accent-soft px-1.5 py-0.5 text-[10.5px] font-medium text-accent-text">
                <Sparkles size={10} aria-hidden />
                {t('templates.exampleBadge')}
              </span>
            )}
            {partial && (
              <span className="inline-flex items-center gap-1 rounded bg-warn-soft px-1.5 py-0.5 text-[10.5px] text-warn">
                <Lock size={10} aria-hidden />
                {t('gallery.partialBadge')}
              </span>
            )}
          </span>
        </div>

        <div className="flex h-[178px] shrink-0 flex-col gap-2.5 overflow-hidden">
          {blocks.length === 0 ? (
            <div className={cx(cardFrame, 'flex flex-col items-center justify-center gap-2 px-6 text-center')}>
              <div className="w-40">
                <ThumbSkeletonLines rows={2} />
              </div>
              <span className="text-[11px] text-dim">{t('blocks.missingData')}</span>
            </div>
          ) : blocks.length === 1 ? (
            <div className="h-full min-h-0 overflow-hidden">
              <BlockThumb block={blocks[0]} slot="single" />
            </div>
          ) : blocks.length === 2 ? (
            topBandTypes.has(blocks[0].type) ? (
              <>
                <div className="h-[68px] shrink-0 overflow-hidden">
                  <BlockThumb block={blocks[0]} slot="top" />
                </div>
                <div className="h-[100px] shrink-0 overflow-hidden">
                  <BlockThumb block={blocks[1]} slot="wide" />
                </div>
              </>
            ) : (
              <div className="grid h-full grid-cols-2 gap-2.5 overflow-hidden">
                <div className="h-full min-w-0 overflow-hidden">
                  <BlockThumb block={blocks[0]} slot="half" />
                </div>
                <div className="h-full min-w-0 overflow-hidden">
                  <BlockThumb block={blocks[1]} slot="half" />
                </div>
              </div>
            )
          ) : (
            <>
              <div className="h-[68px] shrink-0 overflow-hidden">
                <BlockThumb block={blocks[0]} slot="top" />
              </div>
              <div className="grid h-[100px] shrink-0 grid-cols-2 gap-2.5 overflow-hidden">
                <div className="h-full min-w-0 overflow-hidden">
                  <BlockThumb block={blocks[1]} slot="half" />
                </div>
                <div className="h-full min-w-0 overflow-hidden">
                  <BlockThumb block={blocks[2]} slot="half" />
                </div>
              </div>
            </>
          )}
        </div>

        <div className="flex h-[24px] shrink-0 items-center justify-between gap-3 border-t border-line/80 pt-1.5 text-[11.5px]">
          <span className="min-w-0 truncate text-muted">{resolvedSummary || '—'}</span>
          {path && <span className="shrink-0 font-mono text-[10.5px] text-dim">{path}</span>}
        </div>
      </div>
    </div>
  );
}
