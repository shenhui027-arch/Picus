import { useChartPick } from './chartSelection.js';
import { useState, type ReactNode } from 'react';
import { Segmented, type SegmentedProps } from './controls.js';
import { StatusDot, Table, TableScroll, TBody, Td, Th, THead, Tr, type SortDirection, type Tone } from './data.js';
import { Timeline, TimelineItem } from './detail.js';
import { cx } from './cx.js';

export type TrendPoint = readonly [time: number, value: number | null];
export interface TrendLineProps {
  label: string;
  subject?: string;
  describeTime?: (timestamp: number) => string;
  /** Ascending timestamps, in the same units as range and step. */
  points: readonly TrendPoint[];
  range: readonly [number, number];
  step: number;
  formatTime: (timestamp: number) => string;
  formatValue: (value: number) => string;
  missing: string;
  gapLabel: string;
  /** Optional lower/upper extents. Outliers expand the scale. */
  bounds?: readonly [number, number];
}

/** A compact, inspectable series. Omitted samples and explicit nulls both break the line. */
export function TrendLine({ subject, describeTime, label, points, range: [start, end], step, formatTime, formatValue, missing, gapLabel, bounds }: TrendLineProps) {
  const [selected, setSelected] = useState<number | null>(null);
  const pick = useChartPick(JSON.stringify(['history', subject, label]));
  const [drag, setDrag] = useState<readonly [number, number] | null>(null);
  const samples = points.filter(([at]) => at >= start && at <= end);
  const observed = samples.filter((point): point is readonly [number, number] => point[1] !== null && Number.isFinite(point[1]));
  if (!observed.length) return <div className="picus-trend-empty">{label} · {missing}</div>;
  const values = observed.map(([, value]) => value);
  const lo = Math.min(bounds?.[0] ?? 0, ...values);
  const hi = Math.max(bounds?.[1] ?? 0, ...values);
  const x = (at: number) => (at - start) / (end - start || 1) * 240;
  const y = (v: number) => 43 - (v - lo) / (hi - lo || 1) * 38;
  const lines: string[] = [];
  let last: number | undefined;
  for (const [at, value] of samples) {
    if (value === null || !Number.isFinite(value)) {
      last = undefined;
      continue;
    }
    const point = `${x(at).toFixed(2)} ${y(value).toFixed(2)}`;
    if (last === undefined || at - last > step) lines.push('M' + point);
    else lines[lines.length - 1] += 'L' + point;
    last = at;
  }
  const index = Math.min(selected ?? observed.length - 1, observed.length - 1);
  const [at, value] = observed[index];
  const gaps = lines.length > 1 || samples.length !== observed.length || observed[0][0] - start >= step || end - observed[observed.length - 1][0] >= step;
  const interactive = !!subject && pick.enabled;
  function nearest(clientX: number, input: HTMLInputElement) {
    const rect = input.getBoundingClientRect();
    const time = start + (clientX - rect.left) / rect.width * (end - start);
    return observed.reduce((best, [t], i) => Math.abs(t - time) < Math.abs(observed[best][0] - time) ? i : best, 0);
  }
  function choose(a: number, b: number, append: boolean) {
    if (!interactive) return;
    const range = [Math.min(a, b), Math.max(a, b)] as const;
    const rows = observed.filter(([t]) => t >= range[0] && t <= range[1]);
    if (!rows.length) return;
    const describe = describeTime ?? formatTime;
    const limits = rows.map(([, v]) => v);
    const detail = rows.length === 1 ? describe(rows[0][0]) + ' · ' + formatValue(rows[0][1])
      : `${describe(range[0])} – ${describe(range[1])} · n=${rows.length} · min=${formatValue(Math.min(...limits))} · max=${formatValue(Math.max(...limits))}`;
    pick.select({ key: range.join(':'), label: subject + ' · ' + label, detail, range }, append);
  }
  const readout = `${formatTime(at)} · ${formatValue(value)}`;
  return (
    <div className="picus-trend">
      <div className="picus-trend-caption"><span>{label}</span><span>{readout}</span></div>
      <div className="picus-trend-plot">
        <svg viewBox="0 0 240 48" aria-hidden preserveAspectRatio="none" fill="none">
          {interactive && [...pick.items.map(item => item.range), drag].map((band, i) => band &&
            <rect key={i} data-export-hide="" x={x(Math.min(...band))} y="0" height="48"
              width={Math.max(2, Math.abs(x(band[1]) - x(band[0])))} fill="currentColor" opacity=".18" />)}
          <path d="M0 43H240" stroke="var(--picus-line)" vectorEffect="non-scaling-stroke" />
          <path d={lines.map(line => line.includes('L') ? line : line + 'h0.01').join('')} stroke="currentColor" strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
        </svg>
        <span aria-hidden style={{ left: `${x(at) / 2.4}%`, top: `${y(value) / 48 * 100}%` }} />
        <input type="range" aria-label={label} min={0} max={observed.length - 1}
          value={index}
          aria-valuetext={readout} onChange={event => setSelected(Number(event.target.value))}
          onPointerDown={e => {
            if (!interactive || !e.isPrimary || e.button !== 0 || e.pointerType === 'touch') return;
            e.currentTarget.setPointerCapture(e.pointerId);
            const time = observed[nearest(e.clientX, e.currentTarget)][0];
            setDrag([time, time]);
          }}
          onPointerMove={e => {
            if (e.pointerType === 'touch') return;
            const i = nearest(e.clientX, e.currentTarget);
            setSelected(i);
            if (drag) setDrag([drag[0], observed[i][0]]);
          }}
          onPointerUp={e => {
            if (drag && e.button === 0) choose(drag[0], observed[nearest(e.clientX, e.currentTarget)][0], e.shiftKey);
            setDrag(null);
          }}
          onLostPointerCapture={() => setDrag(null)}
          onKeyDown={e => {
            if (e.key === 'Enter') choose(at, at, e.shiftKey);
            if (e.key === 'Escape' && drag) { e.stopPropagation(); setDrag(null); }
          }}
          onContextMenu={e => { if (interactive && e.altKey) { e.preventDefault(); setDrag(null); pick.clear(); } }}
          onPointerLeave={event => { if (!event.currentTarget.matches(':focus-visible')) setSelected(null); }}
          onBlur={() => setSelected(null)} />
      </div>
      {gaps && <span className="picus-trend-gap">{gapLabel}</span>}
    </div>
  );
}

export type StateChange = { key: string; time: ReactNode; status: ReactNode; tone?: Tone; detail?: ReactNode };

export function StateTimeline({ label, items }: { label: string; items: readonly StateChange[] }) {
  if (!items.length) return null;
  return (
    <Timeline aria-label={label} className="picus-state-timeline">
      {items.map(item => (
        <TimelineItem key={item.key} icon={<StatusDot tone={item.tone} />} time={item.time}>
          <span>{item.status}</span>
          {item.detail != null && <div className="picus-detail-note">{item.detail}</div>}
        </TimelineItem>
      ))}
    </Timeline>
  );
}

export type CountFilterProps<T extends string> = Omit<SegmentedProps<T>, 'options'> & {
  options: readonly { value: T; label: ReactNode; count: ReactNode; disabled?: boolean }[];
};

export function CountFilter<T extends string>({ options, ...props }: CountFilterProps<T>) {
  return <Segmented {...props} options={options.map(({ label, count, ...option }) => ({
    ...option, label: <>{label}<span className="picus-filter-count">{count}</span></>,
  }))} />;
}

export interface DetailColumn<Row> {
  key: string;
  label: ReactNode;
  render: (row: Row) => ReactNode;
  align?: 'left' | 'center' | 'right';
  className?: string;
  sort?: SortDirection;
  onSort?: (next: SortDirection) => void;
}

export interface DetailTableProps<Row> {
  label: string;
  rows: readonly Row[];
  rowKey: (row: Row) => string | number;
  columns: readonly DetailColumn<Row>[];
  rowClassName?: (row: Row) => string | undefined;
  className?: string;
  missing: ReactNode;
}

/** Each column owns its header and cells, including shared visibility and alignment. */
export function DetailTable<Row>({ label, rows, rowKey, columns, rowClassName, className, missing }: DetailTableProps<Row>) {
  return (
    <TableScroll aria-label={label} className="picus-detail-scroll">
      <Table aria-label={label} className={cx('picus-detail-table', className)}>
        <THead><Tr>{columns.map(({ key, label, align, className, sort, onSort }) => (
          <Th key={key} align={align} className={className} sort={sort} onSort={onSort}>{label}</Th>
        ))}</Tr></THead>
        <TBody>
          {rows.map(row => (
            <Tr key={rowKey(row)} className={rowClassName?.(row)}>
              {columns.map(({ key, render, align, className }) => (
                <Td key={key} align={align} className={className}>{render(row) ?? missing}</Td>
              ))}
            </Tr>
          ))}
        </TBody>
      </Table>
    </TableScroll>
  );
}
