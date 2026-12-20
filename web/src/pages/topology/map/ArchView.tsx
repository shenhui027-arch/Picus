import {
  Suspense,
  lazy,
  useCallback,
  useContext,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type WheelEvent as ReactWheelEvent,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Activity, Download, Maximize2, Minus, Plus, SlidersHorizontal } from 'lucide-react';
import {
  Button,
  EmptyState,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Switch,
  Tooltip,
  useKept,
} from '../../../ui';
import { reasonText } from '../format';
import type { MapStatus, MapView } from './api';

const ArchExportDialog = lazy(() => import('./ArchExportDialog').then(m => ({ default: m.ArchExportDialog })));
import {
  buildArchModel,
  layoutArch,
  type ArchBlock,
  type ArchChipItem,
  type ArchLayout,
  type ArchRow,
} from './archModel';
import {
  ARCH_CARD_FONT_SIZE,
  ARCH_LABEL_COL_W,
  ARCH_MIN_FIT_ZOOM,
  ARCH_SYS_HEAD_H,
  ArchLabelsContext,
  archPalette,
  archRowTierTone,
  bandSummaryLabel,
  foldedOverflowMembers,
  layoutBandItems,
  layoutFoldedChips,
  type ArchThemePalette,
  type PlacedChipRect,
} from './archTheme';
import { computeFitViewport } from './FlowView';
import { HostLegend } from './HostLegend';
import { HealthFocus } from './HealthFocus';
import { estimateTextWidth, middleEllipsisToWidth, statusDotClass, statusDotShape, summarizeMapHealth } from './visual';

const LINKED_ROWS: readonly ArchRow[] = ['users', 'access', 'app', 'middleware', 'data'];
const MIN_ZOOM = 0.35;
const MAX_ZOOM = 2.0;
const ARROW_LEN = 7;
const FIT_PADDING = { x: 24, top: 20, bottom: 24 };

/** Translate the selected card into the usable stage without undoing the user's zoom. */
export function revealArchSelection(
  view: { x: number; y: number; zoom: number },
  rect: Pick<PlacedChipRect, 'x' | 'y' | 'w' | 'h'>,
  stage: { w: number; h: number },
  controls?: { x: number; y: number },
) {
  const inset = 16;
  const shift = (start: number, length: number, end: number) => {
    if (length > end - 2 * inset) return (end - length) / 2 - start;
    return Math.max(inset - start, Math.min(0, end - inset - start - length));
  };
  const left = view.x + rect.x * view.zoom;
  const width = rect.w * view.zoom;
  const dx = shift(left, width, stage.w);
  const bottom = controls && left + dx + width + inset > controls.x ? controls.y : stage.h;
  const dy = shift(view.y + rect.y * view.zoom, rect.h * view.zoom, bottom);
  return dx || dy ? { ...view, x: view.x + dx, y: view.y + dy } : view;
}

export const OVERFLOW_PREVIEW_LIMIT = 12;

export function sliceOverflowPreview(
  members: ArchChipItem[],
  limit = OVERFLOW_PREVIEW_LIMIT,
): { visible: ArchChipItem[]; remaining: number } {
  const visible = members.slice(0, limit);
  return { visible, remaining: Math.max(0, members.length - visible.length) };
}

export function fitArchViewport(
  viewport: { width: number; height: number },
  size: { width: number; height: number },
) {
  const bounds = { minX: 0, minY: 0, width: size.width, height: size.height };
  const fit = computeFitViewport(viewport, bounds, FIT_PADDING, { min: 0, max: 1 });
  if (!fit || fit.zoom >= ARCH_MIN_FIT_ZOOM) return fit;

  const widthFit = (viewport.width - FIT_PADDING.x * 2) / size.width;
  const zoom = Math.min(1, Math.max(ARCH_MIN_FIT_ZOOM, widthFit));
  return computeFitViewport(viewport, bounds, FIT_PADDING, { min: zoom, max: 1 });
}

const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const round = (v: number) => Math.round(v * 10) / 10;
const pt = (p: { x: number; y: number }) => `${round(p.x)},${round(p.y)}`;

function arrowFromPoints(points: { x: number; y: number }[]): string {
  if (points.length < 2) return '';
  const end = points[points.length - 1];
  const prev = points[points.length - 2];
  const dx = end.x - prev.x;
  const dy = end.y - prev.y;
  const len = Math.hypot(dx, dy);
  const dir = len > 0.5 ? { x: dx / len, y: dy / len } : { x: 0, y: 1 };
  const base = { x: end.x - dir.x * ARROW_LEN, y: end.y - dir.y * ARROW_LEN };
  const side = { x: -dir.y * (ARROW_LEN / 2), y: dir.x * (ARROW_LEN / 2) };
  return `M${pt(end)}L${pt({ x: base.x + side.x, y: base.y + side.y })}L${pt({ x: base.x - side.x, y: base.y - side.y })}Z`;
}

function linkMidpoint(points: { x: number; y: number }[]): { x: number; y: number } {
  if (points.length === 0) return { x: 0, y: 0 };
  if (points.length === 1) return points[0];
  let bestHorizontal = -1;
  let bestOverall = -1;
  let mid = {
    x: round((points[0].x + points[1].x) / 2),
    y: round((points[0].y + points[1].y) / 2),
  };
  for (let i = 1; i < points.length; i += 1) {
    const a = points[i - 1];
    const b = points[i];
    const span = Math.hypot(b.x - a.x, b.y - a.y);
    const segMid = { x: round((a.x + b.x) / 2), y: round((a.y + b.y) / 2) };
    if (Math.abs(a.y - b.y) < 0.5 && span > bestHorizontal) {
      bestHorizontal = span;
      mid = segMid;
    } else if (bestHorizontal < 0 && span > bestOverall) {
      bestOverall = span;
      mid = segMid;
    }
  }
  return mid;
}

function renderUnitBadge(
  block: ArchBlock,
  x: number,
  y: number,
  pal: ArchThemePalette,
) {
  const abbr = (block.abbr || block.label.slice(0, 2) || '••').slice(0, 2);
  if (block.more && block.more > 0) {
    return (
      <g transform={`translate(${x},${y})`}>
        <rect x={3} y={5} width={14} height={14} rx={3} fill="none" stroke={pal.muted} strokeWidth={1.4} />
        <rect x={7} y={3} width={14} height={14} rx={3} fill={pal.card} stroke={pal.muted} strokeWidth={1.4} />
      </g>
    );
  }
  const tier = pal.tiers[archRowTierTone(block.row)];
  if (block.row === 'users') {
    return (
      <g transform={`translate(${x},${y})`}>
        <circle cx={12} cy={12} r={9} fill={tier.soft} stroke={tier.fg} strokeWidth={1.4} strokeDasharray="2.5 2" />
        <ellipse cx={12} cy={12} rx={4} ry={8.4} fill="none" stroke={tier.fg} strokeWidth={1.2} opacity={0.7} />
        <line x1={3.5} y1={12} x2={20.5} y2={12} stroke={tier.fg} strokeWidth={1.2} opacity={0.7} />
      </g>
    );
  }
  if (block.row === 'access') {
    if (block.abbr) {
      return (
        <g transform={`translate(${x},${y})`}>
          <rect x={1.5} y={1.5} width={21} height={21} rx={7} fill={tier.soft} stroke={tier.fg} strokeWidth={1.5} />
          <text
            x={12}
            y={12.5}
            textAnchor="middle"
            dominantBaseline="central"
            fill={tier.fg}
            fontSize={9.5}
            fontWeight={600}
            fontFamily={pal.fontMono}
          >
            {abbr}
          </text>
        </g>
      );
    }
    return (
      <g transform={`translate(${x},${y})`}>
        <rect x={1.5} y={1.5} width={21} height={21} rx={7} fill={tier.soft} stroke={tier.fg} strokeWidth={1.5} />
        <path
          d="M5.5 12h4.2l2.8-3.5h4.5M9.7 12l2.8 3.5h4.5M15.3 6.5 17.5 8.5l-2.2 2M15.3 13.5 17.5 15.5l-2.2 2"
          fill="none"
          stroke={tier.fg}
          strokeWidth={1.4}
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </g>
    );
  }
  if (block.row === 'app') {
    return (
      <g transform={`translate(${x},${y})`}>
        <polygon
          points="12,2.5 20.2,7.25 20.2,16.75 12,21.5 3.8,16.75 3.8,7.25"
          fill={tier.soft}
          stroke={tier.fg}
          strokeWidth={1.5}
          strokeLinejoin="round"
        />
        <circle cx={12} cy={12} r={2.2} fill={tier.fg} opacity={0.75} />
      </g>
    );
  }
  if (block.row === 'data') {
    return (
      <g transform={`translate(${x},${y})`}>
        <path
          d="M4.5 5.8v12.4c0 1.44 3.36 2.6 7.5 2.6s7.5-1.16 7.5-2.6V5.8Z"
          fill={tier.soft}
          stroke={tier.fg}
          strokeWidth={1.4}
        />
        <ellipse cx={12} cy={5.8} rx={7.5} ry={2.6} fill={tier.soft} stroke={tier.fg} strokeWidth={1.4} />
        <text
          x={12}
          y={14}
          textAnchor="middle"
          dominantBaseline="central"
          fill={tier.fg}
          fontSize={9}
          fontWeight={600}
          fontFamily={pal.fontMono}
        >
          {abbr}
        </text>
      </g>
    );
  }
  return (
    <g transform={`translate(${x},${y})`}>
      <rect x={1.5} y={1.5} width={21} height={21} rx={7} fill={tier.soft} stroke={tier.fg} strokeWidth={1.5} />
      <text
        x={12}
        y={12.5}
        textAnchor="middle"
        dominantBaseline="central"
        fill={tier.fg}
        fontSize={9.5}
        fontWeight={600}
        fontFamily={pal.fontMono}
      >
        {abbr}
      </text>
    </g>
  );
}

function renderStatusDot(status: MapStatus, cx: number, cy: number, pal: ArchThemePalette) {
  const shape = statusDotShape(status);
  if (shape === 'square') {
    return (
      <g data-status-shape="square">
        <rect x={cx - 6.5} y={cy - 6.5} width={13} height={13} rx={3.5} fill={pal.bad} opacity={0.22} />
        <rect x={cx - 4} y={cy - 4} width={8} height={8} rx={2} fill={pal.bad} />
      </g>
    );
  }
  if (shape === 'triangle') {
    return (
      <polygon
        data-status-shape="triangle"
        points={`${cx},${cy - 4.5} ${cx + 5},${cy + 4} ${cx - 5},${cy + 4}`}
        fill={pal.warn}
      />
    );
  }
  if (shape === 'circle') {
    return (
      <g data-status-shape="circle">
        <circle cx={cx} cy={cy} r={6} fill={pal.ok} opacity={0.16} />
        <circle cx={cx} cy={cy} r={3.5} fill={pal.ok} />
      </g>
    );
  }
  return <circle data-status-shape="ring" cx={cx} cy={cy} r={3.5} fill="none" stroke={pal.sub} strokeWidth={1.5} />;
}

/**
 * The single renderer for the architecture picture: screen and exports draw this same SVG (§5.5).
 * `theme` picks the token set; exports pass 'light' or 'dark' and no handlers.
 */
export function ArchSvg({
  arch,
  theme,
  showStatus,
  showProtocols,
  highlight,
  focusedKey,
  overflowTooltipId,
  onHover,
  onFocusKey,
  onSelect,
}: {
  arch: ArchLayout;
  theme: 'screen' | 'light' | 'dark';
  showStatus: boolean;
  showProtocols: boolean;
  highlight?: Set<string>; // block keys kept at full opacity; others drop to 0.25
  focusedKey?: string | null;
  overflowTooltipId?: string;
  onHover?: (key: string | null) => void;
  onFocusKey?: (key: string | null) => void;
  onSelect?: (key: string) => void;
}) {
  const labels = useContext(ArchLabelsContext);
  const pal = archPalette(theme);
  const w = Math.max(arch.width, 1);
  const h = Math.max(arch.height, 1);
  const interactive = Boolean(onHover || onSelect || onFocusKey);

  const hasExplicitLinkKeys = useMemo(() => {
    if (!highlight) return false;
    for (const k of highlight) {
      if (k.startsWith('link:')) return true;
    }
    return false;
  }, [highlight]);

  const isBlockLit = (block: ArchBlock): boolean => {
    if (!highlight) return true;
    if (highlight.has(block.key)) return true;
    if (highlight.has(`${block.key}:more`)) return true;
    if (block.chips?.some(c => highlight.has(c.key))) return true;
    return false;
  };

  const activeLinkedRows = LINKED_ROWS.filter(r => arch.layout.groups.has(`band:${r}`));
  const bandRowsOrder: ArchRow[] = [
    ...activeLinkedRows,
    ...arch.model.bands.map(b => b.row),
  ];

  const expandedSystems = arch.model.blocks.filter(
    b => b.kind === 'system' && Boolean(b.members && b.members.length > 0),
  );
  const foldedSystems = arch.model.blocks.filter(
    b => b.kind === 'system' && (!b.members || b.members.length === 0),
  );
  const unitAndUserBlocks = arch.model.blocks.filter(b => b.kind !== 'system');

  const firstBottomBand = arch.model.bands[0];
  const firstBottomBox = firstBottomBand ? arch.layout.groups.get(`band:${firstBottomBand.row}`) : undefined;

  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      fontFamily={pal.fontSans}
    >
      <rect x={0} y={0} width={w} height={h} fill={pal.bg} />

      {/* 1. Tier & bottom bands (low-chroma tier wash + 3px left bar + tier fg label) */}
      {bandRowsOrder.map(row => {
        const box = arch.layout.groups.get(`band:${row}`);
        if (!box) return null;
        const tier = pal.tiers[archRowTierTone(row)];
        const r = Math.min(12, box.h / 2);
        const dy = round(r - Math.sqrt(Math.max(0, r * r - (r - 3) * (r - 3))));
        const leftBarPath = `M${box.x + 3},${box.y + dy}A${r},${r} 0 0,0 ${box.x},${box.y + r}L${box.x},${box.y + box.h - r}A${r},${r} 0 0,0 ${box.x + 3},${box.y + box.h - dy}Z`;
        return (
          <g key={`band:${row}`} data-tier-band={archRowTierTone(row)}>
            <rect
              x={box.x}
              y={box.y}
              width={box.w}
              height={box.h}
              rx={12}
              fill={tier.wash}
              stroke={tier.border}
              strokeWidth={1}
            />
            <path d={leftBarPath} fill={tier.line} />
            <text
              x={box.x + 16}
              y={box.y + box.h / 2}
              dominantBaseline="central"
              fontSize={12}
              fontWeight={600}
              fill={tier.fg}
            >
              {labels.rows[row]}
            </text>
            <line
              x1={box.x + ARCH_LABEL_COL_W}
              y1={box.y + 10}
              x2={box.x + ARCH_LABEL_COL_W}
              y2={box.y + box.h - 10}
              stroke={tier.border}
              strokeWidth={1}
            />
          </g>
        );
      })}

      {/* Divider separating linked architecture from bottom observability/infra bands */}
      {activeLinkedRows.length > 0 && firstBottomBox && (
        <line
          x1={firstBottomBox.x}
          y1={firstBottomBox.y - 8}
          x2={firstBottomBox.x + firstBottomBox.w}
          y2={firstBottomBox.y - 8}
          stroke={pal.bandLine}
          strokeWidth={1}
          strokeDasharray="4 4"
        />
      )}

      {/* 2. Bottom narrow bands items */}
      {arch.model.bands.map(band => {
        const bandBox = arch.layout.groups.get(`band:${band.row}`);
        if (!bandBox) return null;
        const items = layoutBandItems(band, bandBox);
        const isInfra = band.row === 'infra';

        return (
          <g key={`band-items:${band.row}`}>
            {items.map(item => {
              const lit = !highlight || highlight.has(item.key);
              const opacity = lit ? 1 : 0.25;
              const itemIsHost = isInfra && !item.summary;
              const textPad = itemIsHost ? 24 : 9;
              const count = item.summary || item.count === undefined ? '' : (isInfra ? String(item.count) : `×${item.count}`);
              const countSpace = count ? estimateTextWidth(count, 11) + 8 : 0;
              const label = bandSummaryLabel(item, labels);
              return (
                <g
                  key={item.key}
                  opacity={opacity}
                  style={interactive && !item.summary ? { cursor: 'pointer', transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
                  onMouseEnter={onHover && !item.summary ? () => onHover(item.key) : undefined}
                  onMouseLeave={onHover && !item.summary ? () => onHover(null) : undefined}
                  onClick={onSelect && !item.summary ? () => onSelect(item.key) : undefined}
                >
                  {arch.model.fullNames?.has(item.key) && <title>{arch.model.fullNames.get(item.key)}</title>}
                  <rect
                    x={item.x}
                    y={item.y}
                    width={item.w}
                    height={item.h}
                    rx={7}
                    fill={pal.card}
                    stroke={highlight && highlight.has(item.key) ? pal.accent : pal.cardLine}
                    strokeWidth={1}
                  />
                  {itemIsHost && (
                    <g transform={`translate(${item.x + 7},${item.y + 6})`} fill="none" stroke={pal.muted} strokeWidth={1.3}>
                      <rect x={1} y={1} width={11} height={5} rx={1.2} />
                      <rect x={1} y={8} width={11} height={5} rx={1.2} />
                    </g>
                  )}
                  <text
                    x={item.x + textPad}
                    y={item.y + item.h / 2}
                    dominantBaseline="central"
                    fontSize={11.5}
                    fontWeight={500}
                    fill={pal.fg}
                  >
                    {middleEllipsisToWidth(label, item.w - textPad - 8 - countSpace, 11.5, 500)}
                  </text>
                  {count && (
                    <text
                      x={item.x + item.w - 8}
                      y={item.y + item.h / 2}
                      textAnchor="end"
                      dominantBaseline="central"
                      fontSize={11}
                      fontFamily={pal.fontMono}
                      fill={pal.sub}
                    >
                      {count}
                    </text>
                  )}
                </g>
              );
            })}
          </g>
        );
      })}

      {/* 3. Expanded system frames */}
      {expandedSystems.map(sys => {
        const box = arch.layout.groups.get(sys.key);
        if (!box) return null;
        const sysId = sys.key.startsWith('system:') ? sys.key.slice('system:'.length) : sys.key;
        const lit = isBlockLit(sys);
        const border =
          showStatus && sys.status === 'bad'
            ? pal.bad
            : showStatus && sys.status === 'warn'
              ? pal.warn
              : pal.frameLine;

        return (
          <g
            key={sys.key}
            data-arch-system={sysId}
            opacity={lit ? 1 : 0.25}
            style={interactive ? { transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
          >
            <rect
              x={box.x}
              y={box.y}
              width={box.w}
              height={box.h}
              rx={14}
              fill={pal.frame}
              stroke={border}
              strokeWidth={1.2}
            />
            <text
              x={box.x + 12}
              y={box.y + ARCH_SYS_HEAD_H / 2 + 1}
              dominantBaseline="central"
              fontSize={12}
              fontWeight={600}
              fill={pal.fg}
            >
              {`${sys.label} · ${sys.instances ?? sys.members?.length ?? 0}`}
            </text>
            {showStatus && renderStatusDot(sys.status, box.x + box.w - 14, box.y + ARCH_SYS_HEAD_H / 2 + 1, pal)}
          </g>
        );
      })}

      {/* 4. Folded system frames with member chips */}
      {foldedSystems.map(sys => {
        const box = arch.layout.nodes.get(sys.key);
        if (!box) return null;
        const sysId = sys.key.startsWith('system:') ? sys.key.slice('system:'.length) : sys.key;
        const lit = isBlockLit(sys);
        const chips = layoutFoldedChips(sys, box);
        const anyChipLit = Boolean(highlight && chips.some(c => highlight.has(c.key)));
        const border =
          highlight?.has(sys.key)
            ? pal.accent
            : showStatus && sys.status === 'bad'
              ? pal.bad
              : showStatus && sys.status === 'warn'
                ? pal.warn
                : pal.frameLine;

        return (
          <g
            key={sys.key}
            data-arch-system={sysId}
            opacity={lit ? 1 : 0.25}
            style={interactive ? { cursor: 'pointer', transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
            onMouseEnter={onHover ? () => onHover(sys.key) : undefined}
            onMouseLeave={onHover ? () => onHover(null) : undefined}
          >
            <rect
              x={box.x}
              y={box.y}
              width={box.w}
              height={box.h}
              rx={14}
              fill={pal.frame}
              stroke={border}
              strokeWidth={highlight?.has(sys.key) ? 1.6 : 1.2}
            />
            <text
              x={box.x + 12}
              y={box.y + ARCH_SYS_HEAD_H / 2 + 1}
              dominantBaseline="central"
              fontSize={12}
              fontWeight={600}
              fill={pal.fg}
            >
              {`${sys.label} · ${sys.instances ?? chips.length}`}
            </text>
            {showStatus && renderStatusDot(sys.status, box.x + box.w - 14, box.y + ARCH_SYS_HEAD_H / 2 + 1, pal)}

            {chips.map(chip => {
              const chipLit = !highlight || !anyChipLit || highlight.has(chip.key);
              const isMoreInteractive = interactive && Boolean(chip.isMore);
              const isMoreFocused = Boolean(chip.isMore && focusedKey === chip.key);
              const chipBorder =
                highlight?.has(chip.key) || isMoreFocused
                  ? pal.accent
                  : showStatus && chip.status === 'bad'
                    ? pal.bad
                    : showStatus && chip.status === 'warn'
                      ? pal.warn
                      : pal.chipLine;
              const chipFill =
                showStatus && chip.status === 'bad'
                  ? pal.badSoft
                  : showStatus && chip.status === 'warn'
                    ? pal.warnSoft
                    : pal.chipBg;
              const hasDot = showStatus && !chip.isMore && (chip.status === 'bad' || chip.status === 'warn');

              return (
                <g
                  key={chip.key}
                  role={isMoreInteractive ? 'button' : undefined}
                  tabIndex={isMoreInteractive ? 0 : undefined}
                  aria-label={isMoreInteractive ? `${sys.label} ${chip.label}` : undefined}
                  aria-describedby={isMoreInteractive && (isMoreFocused || highlight?.has(chip.key)) ? overflowTooltipId : undefined}
                  opacity={chipLit ? 1 : 0.28}
                  style={interactive ? { cursor: 'pointer' } : undefined}
                  onMouseEnter={
                    onHover
                      ? e => {
                          e.stopPropagation();
                          onHover(chip.key);
                        }
                      : undefined
                  }
                  onMouseLeave={
                    onHover
                      ? e => {
                          e.stopPropagation();
                          onHover(sys.key);
                        }
                      : undefined
                  }
                  onFocus={isMoreInteractive && onFocusKey ? () => onFocusKey(chip.key) : undefined}
                  onBlur={isMoreInteractive && onFocusKey ? () => onFocusKey(null) : undefined}
                  onKeyDown={
                    isMoreInteractive
                      ? e => {
                          if (e.key === 'Escape') {
                            onFocusKey?.(null);
                            onHover?.(null);
                            e.currentTarget.blur();
                          }
                        }
                      : undefined
                  }
                  onClick={
                    onSelect && !chip.isMore
                      ? e => {
                          e.stopPropagation();
                          onSelect(chip.key);
                        }
                      : undefined
                  }
                >
                  {arch.model.fullNames?.has(chip.key) && <title>{arch.model.fullNames.get(chip.key)}</title>}
                  <rect
                    x={chip.x}
                    y={chip.y}
                    width={chip.w}
                    height={chip.h}
                    rx={6}
                    fill={chipFill}
                    stroke={chipBorder}
                    strokeWidth={highlight?.has(chip.key) || isMoreFocused ? 1.4 : 1}
                  />
                  <text
                    x={chip.x + (hasDot ? 8 : chip.w / 2)}
                    y={chip.y + chip.h / 2}
                    textAnchor={hasDot ? 'start' : 'middle'}
                    dominantBaseline="central"
                    fontSize={11}
                    fontWeight={chip.isMore ? 600 : 500}
                    fontFamily={chip.isMore ? pal.fontMono : pal.fontSans}
                    fill={
                      showStatus && chip.status === 'bad'
                        ? pal.badText
                        : showStatus && chip.status === 'warn'
                          ? pal.warn
                          : chip.isMore
                            ? pal.sub
                            : pal.fg
                    }
                  >
                    {middleEllipsisToWidth(chip.label, chip.w - (hasDot ? 26 : 12), 11, 500)}
                  </text>
                  {hasDot && (chip.status === 'bad' ? (
                    <rect
                      x={chip.x + chip.w - 11}
                      y={chip.y + chip.h / 2 - 3}
                      width={6}
                      height={6}
                      rx={1.5}
                      fill={pal.bad}
                    />
                  ) : (
                    <polygon
                      points={`${chip.x + chip.w - 8},${chip.y + chip.h / 2 - 3.5} ${chip.x + chip.w - 4.2},${chip.y + chip.h / 2 + 3} ${chip.x + chip.w - 11.8},${chip.y + chip.h / 2 + 3}`}
                      fill={pal.warn}
                    />
                  ))}
                </g>
              );
            })}
          </g>
        );
      })}

      {/* 5. Routed orthogonal links */}
      {arch.model.links.map(link => {
        const id = `${link.from}>${link.to}`;
        const route = arch.layout.routes.get(id);
        if (!route || !route.path) return null;

        const linkKey = `link:${id}`;
        const lit = !highlight
          ? true
          : highlight.has(linkKey) || (!hasExplicitLinkKeys && highlight.has(link.from) && highlight.has(link.to));
        const isTcp = link.evidence === 'tcp' && link.mode !== 'async';
        const isAsync = link.mode === 'async';
        const isManual = link.evidence === 'manual';

        const statusStroke =
          showStatus && link.status === 'bad'
            ? pal.bad
            : showStatus && link.status === 'warn'
              ? pal.warn
              : null;
        const baseStroke = statusStroke ?? (highlight && lit ? pal.accent : isTcp ? pal.edgeWeak : pal.edge);
        const strokeW = isTcp ? 1.25 : 1.5;
        const dashArray = isManual ? '7 3 1.5 3' : isAsync ? '8 4' : isTcp ? '2 4' : undefined;
        const arrow = arrowFromPoints(route.points);
        const mid = linkMidpoint(route.points);

        const aggText = link.via.length > 1 ? `×${link.via.length}` : '';
        const showProto = showProtocols || Boolean(highlight && lit && link.protocol);
        const labelText = showProto && link.protocol
          ? (aggText ? `${link.protocol} ${aggText}` : link.protocol)
          : aggText;
        const pillW = labelText ? Math.max(30, estimateTextWidth(labelText, 10.5) + 12) : 0;

        return (
          <g
            key={id}
            opacity={lit ? 1 : 0.25}
            style={interactive ? { cursor: 'pointer', transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
            onMouseEnter={onHover ? () => onHover(linkKey) : undefined}
            onMouseLeave={onHover ? () => onHover(null) : undefined}
          >
            {onHover && (
              <path d={route.path} fill="none" stroke="transparent" strokeWidth={12} />
            )}
            <path
              d={route.path}
              fill="none"
              stroke={baseStroke}
              strokeWidth={strokeW}
              strokeDasharray={dashArray}
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            {arrow && (
              <path
                d={arrow}
                fill={isTcp ? pal.bg : baseStroke}
                stroke={isTcp ? baseStroke : undefined}
                strokeWidth={isTcp ? 1.25 : undefined}
              />
            )}
            {isManual && !labelText && (
              <g transform={`translate(${mid.x},${mid.y})`}>
                <circle r={5} fill={pal.pillBg} stroke={pal.accent} strokeWidth={1.2} />
                <circle r={1.8} fill={pal.accent} />
              </g>
            )}
            {labelText && (
              <g transform={`translate(${mid.x},${mid.y})`}>
                <rect
                  x={-pillW / 2}
                  y={-9}
                  width={pillW}
                  height={18}
                  rx={9}
                  fill={pal.pillBg}
                  stroke={statusStroke ?? (highlight && lit ? pal.accent : pal.bandLine)}
                  strokeWidth={1}
                />
                <text
                  x={0}
                  y={0}
                  textAnchor="middle"
                  dominantBaseline="central"
                  fontSize={10.5}
                  fontWeight={500}
                  fontFamily={pal.fontMono}
                  fill={statusStroke ?? pal.muted}
                >
                  {labelText}
                </text>
              </g>
            )}
          </g>
        );
      })}

      {/* 6. Users capsules & Unit cards */}
      {unitAndUserBlocks.map(block => {
        const box = arch.layout.nodes.get(block.key);
        if (!box) return null;
        const lit = isBlockLit(block);
        const selectedRing = Boolean(highlight?.has(block.key));

        if (block.kind === 'users') {
          return (
            <g
              key={block.key}
              opacity={lit ? 1 : 0.25}
              style={interactive ? { transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
              onMouseEnter={onHover ? () => onHover(block.key) : undefined}
              onMouseLeave={onHover ? () => onHover(null) : undefined}
            >
              <rect
                x={box.x}
                y={box.y}
                width={box.w}
                height={box.h}
                rx={box.h / 2}
                fill={pal.pillBg}
                stroke={selectedRing ? pal.accent : pal.frameLine}
                strokeWidth={1}
                strokeDasharray={selectedRing ? undefined : '4 3'}
              />
              <g
                transform={`translate(${box.x + 12},${box.y + (box.h - 14) / 2}) scale(0.5833)`}
                fill="none"
                stroke={pal.muted}
                strokeWidth={2}
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <circle cx={12} cy={8} r={4} />
                <path d="M5 20a7 7 0 0 1 14 0" />
              </g>
              <text
                x={box.x + 26}
                y={box.y + box.h / 2}
                dominantBaseline="central"
                fontSize={12}
                fontWeight={500}
                fill={pal.muted}
              >
                {labels.usersLabel}
              </text>
            </g>
          );
        }

        const isOverflow = Boolean(block.more && block.more > 0);
        const isOverflowInteractive = interactive && isOverflow && Boolean(block.hiddenChips?.length);
        const isOverflowFocused = isOverflowInteractive && focusedKey === block.key;
        const cardFill =
          showStatus && block.status === 'bad'
            ? pal.badSoft
            : showStatus && block.status === 'warn'
              ? pal.warnSoft
              : pal.card;
        const cardStroke =
          selectedRing || isOverflowFocused
            ? pal.accent
            : showStatus && block.status === 'bad'
              ? pal.bad
              : showStatus && block.status === 'warn'
                ? pal.warn
                : pal.cardLine;
        const strokeW =
          selectedRing || isOverflowFocused || (showStatus && (block.status === 'bad' || block.status === 'warn'))
            ? 1.5
            : 1;

        const textBudget = Math.max(40, box.w - 64);
        const primaryText = isOverflow
          ? labels.moreUnits(block.more!)
          : middleEllipsisToWidth(block.label, textBudget, ARCH_CARD_FONT_SIZE, 600);

        const topoText =
          block.topology && block.topology !== 'single'
            ? (labels.topology[block.topology] ?? block.topology)
            : '';
        const secParts = [
          !isOverflow && block.instances && block.instances > 1 ? `×${block.instances}` : '',
          topoText,
        ].filter(Boolean);
        const secondaryText = secParts.join(' · ');

        const badgeX = box.x + 10;
        const badgeY = box.y + Math.round((box.h - 24) / 2);
        const textX = badgeX + 24 + 8;
        const primaryY = secondaryText ? box.y + 15.5 : box.y + box.h / 2;

        return (
          <g
            key={block.key}
            role={isOverflowInteractive ? 'button' : undefined}
            tabIndex={isOverflowInteractive ? 0 : undefined}
            aria-label={isOverflowInteractive ? primaryText : undefined}
            aria-describedby={isOverflowInteractive && (isOverflowFocused || selectedRing) ? overflowTooltipId : undefined}
            opacity={lit ? 1 : 0.25}
            style={interactive ? { cursor: 'pointer', transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
            onMouseEnter={onHover ? () => onHover(block.key) : undefined}
            onMouseLeave={onHover ? () => onHover(null) : undefined}
            onFocus={isOverflowInteractive && onFocusKey ? () => onFocusKey(block.key) : undefined}
            onBlur={isOverflowInteractive && onFocusKey ? () => onFocusKey(null) : undefined}
            onKeyDown={
              isOverflowInteractive
                ? e => {
                    if (e.key === 'Escape') {
                      onFocusKey?.(null);
                      onHover?.(null);
                      e.currentTarget.blur();
                    }
                  }
                : undefined
            }
            onClick={onSelect && !isOverflow ? () => onSelect(block.key) : undefined}
          >
            {arch.model.fullNames?.has(block.key) && <title>{arch.model.fullNames.get(block.key)}</title>}
            {/* Multi-instance stacked borders (§4.3) */}
            {(block.instances ?? 1) >= 3 && (
              <rect
                x={box.x + 5}
                y={box.y + 5}
                width={box.w}
                height={box.h}
                rx={10}
                fill={pal.card}
                stroke={pal.cardLine}
                strokeWidth={1}
                opacity={0.45}
              />
            )}
            {(block.instances ?? 1) >= 2 && (
              <rect
                x={box.x + 2.5}
                y={box.y + 2.5}
                width={box.w}
                height={box.h}
                rx={10}
                fill={pal.card}
                stroke={pal.cardLine}
                strokeWidth={1}
                opacity={0.75}
              />
            )}
            <rect
              x={box.x}
              y={box.y}
              width={box.w}
              height={box.h}
              rx={10}
              fill={cardFill}
              stroke={cardStroke}
              strokeWidth={strokeW}
            />
            {(!showStatus || (block.status !== 'bad' && block.status !== 'warn')) && (
              <line
                x1={box.x + 10}
                y1={box.y + 1}
                x2={box.x + box.w - 10}
                y2={box.y + 1}
                stroke={pal.cardHighlight}
                strokeWidth={1}
              />
            )}
            {renderUnitBadge(block, badgeX, badgeY, pal)}
            <text
              x={textX}
              y={primaryY}
              dominantBaseline="central"
              fontSize={ARCH_CARD_FONT_SIZE}
              fontWeight={600}
              fill={pal.fg}
            >
              {primaryText}
            </text>
            {secondaryText && (
              <text
                x={textX}
                y={box.y + 32}
                dominantBaseline="central"
                fontSize={11}
                fontWeight={400}
                fontFamily={pal.fontMono}
                fill={pal.sub}
              >
                {secondaryText}
              </text>
            )}
            {showStatus && !isOverflow && renderStatusDot(block.status, box.x + box.w - 13, box.y + box.h / 2, pal)}
          </g>
        );
      })}
    </svg>
  );
}

/**
 * The architecture view (?view=arch): toolbar (system filter, status toggle, export button), the
 * ArchSvg canvas with pan and zoom, hover lists, double-click to expand a system, and the export panel.
 */
export function ArchView({ map, onSelectNode, selectedId }: { map: MapView; selectedId?: number | null; onSelectNode: (nodeId: number) => void }) {
  const { t } = useTranslation('topology');
  const stageRef = useRef<HTMLDivElement>(null);
  const statusSwitchId = useId();
  const protoSwitchId = useId();
  const overflowTooltipId = useId();

  const [selectedSystem, setSelectedSystem] = useState<string>('all');
  const [showStatus, setShowStatus] = useState(true);
  const [showProtocols, setShowProtocols] = useState(false);
  const [expandedOverrides, setExpandedOverrides] = useState<Map<string, boolean>>(() => new Map());
  const [hoveredKey, setHoveredKey] = useState<string | null>(null);
  const [focusedKey, setFocusedKey] = useState<string | null>(null);
  const [pointerPos, setPointerPos] = useState<{ x: number; y: number }>({ x: 0, y: 0 });
  const [exportOpen, setExportOpen] = useState(false);
  const controlsRef = useRef<HTMLDivElement>(null);
  const [viewport, setViewport] = useState({ w: 0, h: 0, controlX: 0, controlY: 0 });
  const [transform, setTransform] = useState<{ x: number; y: number; zoom: number }>({ x: 0, y: 0, zoom: 1 });
  const panRef = useRef<{ startX: number; startY: number; origX: number; origY: number } | null>(null);

  const compByKey = useMemo(() => new Map(map.components.map(c => [c.key, c])), [map.components]);
  const orphanKeys = useMemo(() => new Set(map.orphans.map(o => o.key)), [map.orphans]);

  // Compute effective expanded system IDs (default: <= 8 app members when scale is normal).
  const appMemberCountBySys = useMemo(() => {
    const counts = new Map<string, number>();
    for (const c of map.components) {
      if (c.tier !== 'app' || orphanKeys.has(c.key)) continue;
      for (const sid of c.system_ids) {
        counts.set(sid, (counts.get(sid) ?? 0) + 1);
      }
    }
    return counts;
  }, [map.components, orphanKeys]);

  const effectiveExpanded = useMemo(() => {
    const activeCount = map.components.filter(c => c.tier !== 'observability' && !orphanKeys.has(c.key)).length;
    const isLarge = selectedSystem === 'all' && activeCount > 100;
    const set = new Set<string>();
    for (const sys of map.systems) {
      const override = expandedOverrides.get(sys.id);
      if (override !== undefined) {
        if (override) set.add(sys.id);
      } else if (!isLarge && (appMemberCountBySys.get(sys.id) ?? 0) <= 8) {
        set.add(sys.id);
      }
    }
    return set;
  }, [map.systems, map.components, selectedSystem, expandedOverrides, appMemberCountBySys, orphanKeys]);

  const arch = useMemo(() => {
    const model = buildArchModel(map, {
      system: selectedSystem,
      expanded: effectiveExpanded,
      showStatus: true,
      showProtocols: true,
    });
    return layoutArch(model);
  }, [map, selectedSystem, effectiveExpanded]);

  const hostByKey = useMemo(
    () => new Map(arch.model.bands.find(b => b.row === 'infra')?.items.map(item => [item.key, item])),
    [arch.model.bands],
  );

  const labels = useMemo(
    () => ({
      rows: {
        users: t('arch.tiers.users'),
        access: t('arch.tiers.access'),
        app: t('arch.tiers.app'),
        middleware: t('arch.tiers.middleware'),
        data: t('arch.tiers.data'),
        observability: t('arch.tiers.observability'),
        infra: t('arch.tiers.infra'),
      },
      usersLabel: t('map.userNode'),
      topology: {
        primary_replica: t('map.topology.primary_replica'),
        cluster: t('map.topology.cluster'),
        split: t('map.topology.split'),
      },
      legendSync: t('map.legendSync'),
      legendAsync: t('map.legendAsync'),
      legendTcp: t('map.legendTcp'),
      legendManual: t('legend.manual'),
      legendInstances: t('arch.legendInstances'),
      legendOk: t('legend.healthOk'),
      legendWarn: t('legend.healthWarn'),
      legendBad: t('legend.healthBad'),
      legendUnknown: t('map.legendUnknown'),
      moreUnits: (count: number) => t('arch.moreUnits', { count }),
      orphanCount: (count: number) => t('arch.orphanCount', { count }),
      observabilityCount: (count: number) => t('arch.observabilityCount', { count }),
    }),
    [t],
  );

  // Measure canvas stage viewport.
  useLayoutEffect(() => {
    const el = stageRef.current;
    const controls = controlsRef.current;
    if (!el || !controls) return;
    const measure = () => setViewport({
      w: el.clientWidth, h: el.clientHeight, controlX: controls.offsetLeft, controlY: controls.offsetTop,
    });
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const obs = new ResizeObserver(measure);
    obs.observe(el);
    obs.observe(controls);
    return () => obs.disconnect();
  }, []);

  // Compute opacity highlight set on hover or keyboard focus (never triggers layout).
  const blockByKey = useMemo(() => new Map(arch.model.blocks.map(b => [b.key, b])), [arch.model.blocks]);
  const linkById = useMemo(
    () => new Map(arch.model.links.map(l => [`${l.from}>${l.to}`, l])),
    [arch.model.links],
  );

  const overflowByKey = useMemo(() => {
    const entryMap = new Map<
      string,
      {
        title: string;
        sysKey: string | null;
        members: ArchChipItem[];
        rect: Pick<PlacedChipRect, 'x' | 'y' | 'w' | 'h'>;
      }
    >();
    for (const block of arch.model.blocks) {
      if (block.kind === 'system' && (!block.members || block.members.length === 0)) {
        const box = arch.layout.nodes.get(block.key);
        if (!box) continue;
        const chips = layoutFoldedChips(block, box);
        const moreChip = chips.find(c => c.isMore);
        if (!moreChip) continue;
        const members = foldedOverflowMembers(block, chips);
        if (members.length === 0) continue;
        entryMap.set(moreChip.key, {
          title: block.label,
          sysKey: block.key,
          members,
          rect: moreChip,
        });
      } else if (block.more && block.more > 0 && block.hiddenChips?.length) {
        const box = arch.layout.nodes.get(block.key);
        if (!box) continue;
        entryMap.set(block.key, {
          title: block.label || labels.moreUnits(block.more),
          sysKey: null,
          members: block.hiddenChips,
          rect: box,
        });
      }
    }
    return entryMap;
  }, [arch, labels]);

  const selection = useMemo(() => {
    if (selectedId == null) return;
    const component = map.components.find(item => item.node_ids.includes(selectedId));
    const key = component?.key ?? [...hostByKey].find(([, host]) => host.hostIds?.includes(selectedId))?.[0];
    if (!key) return;
    const node = arch.layout.nodes.get(key);
    if (node) return { key, rect: node };
    for (const [overflow, entry] of overflowByKey) {
      if (entry.members.some(item => item.key === key)) return { key: overflow, rect: entry.rect };
    }
    const owner = arch.model.blocks.find(block => block.chips?.some(chip => chip.key === key));
    const box = owner && arch.layout.nodes.get(owner.key);
    if (owner && box) return { key, rect: layoutFoldedChips(owner, box).find(chip => chip.key === key) ?? box };
    for (const band of arch.model.bands) {
      const bandBox = arch.layout.groups.get(`band:${band.row}`);
      if (!bandBox) continue;
      const item = layoutBandItems(band, bandBox).find(item => item.key === key);
      if (item) return { key, rect: item };
    }
  }, [selectedId, map.components, arch, hostByKey, overflowByKey]);
  const selectedKey = selection?.key;
  const scopeSig = `${selectedSystem}:${[...effectiveExpanded].sort().join(',')}:${arch.model.blocks.length}:${arch.model.links.length}`;
  const lastView = useRef<{ scope: string; size: string; focus: string } | null>(null);
  const fitToViewport = useCallback((manual = true) => {
    if (!viewport.w || !viewport.h || !arch.width) return;
    const size = `${viewport.w}x${viewport.h}`;
    const focus = selection
      ? [selectedId, selection.key, selection.rect.x, selection.rect.y, selection.rect.w, selection.rect.h, viewport.controlX, viewport.controlY].join(':')
      : '';
    const last = lastView.current;
    // Background polling must not pull the camera back while the operator is panning.
    if (!manual && last?.scope === scopeSig && last.size === size && last.focus === focus) return;
    lastView.current = { scope: scopeSig, size, focus };
    const fit = manual || !last || last.scope !== scopeSig || (!selection && last.size !== size)
      ? fitArchViewport({ width: viewport.w, height: viewport.h }, arch) : null;
    setTransform(previous => selection
      ? revealArchSelection(fit ?? previous, selection.rect, viewport, { x: viewport.controlX, y: viewport.controlY })
      : fit ?? previous);
  }, [arch, viewport, scopeSig, selectedId, selection]);
  useLayoutEffect(() => fitToViewport(false), [fitToViewport]);
  const highlight = useMemo<Set<string> | undefined>(() => {
    const activeKey = hoveredKey ?? focusedKey ?? selectedKey;
    if (!activeKey) return undefined;
    const set = new Set<string>();

    const overflowEntry = overflowByKey.get(activeKey);
    if (overflowEntry) {
      set.add(activeKey);
      if (overflowEntry.sysKey) set.add(overflowEntry.sysKey);
      const hiddenKeySet = new Set(overflowEntry.members.map(m => m.key));
      for (const l of arch.model.links) {
        if (
          l.via.some(v => hiddenKeySet.has(v.from) || hiddenKeySet.has(v.to))
          || l.from === activeKey
          || l.to === activeKey
        ) {
          set.add(`link:${l.from}>${l.to}`);
          set.add(l.from);
          set.add(l.to);
        }
      }
      return set;
    }

    if (activeKey.startsWith('host:')) {
      const ids = new Set(hostByKey.get(activeKey)?.hostIds);
      set.add(activeKey);
      for (const b of arch.model.blocks) {
        if (b.hostIds.some(id => ids.has(id))) set.add(b.key);
        for (const chip of b.chips ?? []) {
          const c = compByKey.get(chip.key);
          if (c?.host_ids.some(id => ids.has(id))) {
            set.add(chip.key);
            set.add(b.key);
          }
        }
      }
      for (const item of arch.model.bands.find(b => b.row === 'observability')?.items ?? []) {
        if (item.hostIds?.some(id => ids.has(id))) set.add(item.key);
      }
      return set;
    }

    if (activeKey.startsWith('link:')) {
      const id = activeKey.slice('link:'.length);
      const l = linkById.get(id);
      if (l) {
        set.add(activeKey);
        set.add(l.from);
        set.add(l.to);
      }
      return set;
    }

    // Check if activeKey is a chip inside a folded system box.
    const ownerSys = arch.model.blocks.find(b => b.chips?.some(c => c.key === activeKey));
    if (ownerSys) {
      set.add(activeKey);
      set.add(ownerSys.key);
      for (const l of arch.model.links) {
        if (l.via.some(v => v.from === activeKey || v.to === activeKey)) {
          set.add(`link:${l.from}>${l.to}`);
          set.add(l.from);
          set.add(l.to);
        }
      }
      return set;
    }

    // Standard block (unit, system, users, or observability item).
    set.add(activeKey);
    for (const l of arch.model.links) {
      if (l.from === activeKey || l.to === activeKey) {
        set.add(`link:${l.from}>${l.to}`);
        set.add(l.from);
        set.add(l.to);
      }
    }
    return set;
  }, [hoveredKey, focusedKey, selectedKey, arch.model, compByKey, hostByKey, linkById, overflowByKey]);

  const handleSelectKey = useCallback(
    (key: string) => {
      if (key.startsWith('host:')) {
        const id = hostByKey.get(key)?.hostIds?.[0];
        if (id !== undefined) onSelectNode(id);
        return;
      }
      const comp = compByKey.get(key);
      if (comp && comp.node_ids.length > 0) {
        onSelectNode(comp.node_ids[0]);
      }
    },
    [compByKey, hostByKey, onSelectNode],
  );

  const toggleSystemExpand = useCallback(
    (sysId: string) => {
      setExpandedOverrides(prev => {
        const next = new Map(prev);
        next.set(sysId, !effectiveExpanded.has(sysId));
        return next;
      });
    },
    [effectiveExpanded],
  );

  const adjustZoom = (factor: number) => {
    setTransform(prev => {
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, prev.zoom * factor));
      if (nextZoom === prev.zoom) return prev;
      const cx = viewport.w / 2;
      const cy = viewport.h / 2;
      const ratio = nextZoom / prev.zoom;
      return {
        zoom: nextZoom,
        x: Math.round(cx - (cx - prev.x) * ratio),
        y: Math.round(cy - (cy - prev.y) * ratio),
      };
    });
  };

  const handleWheel = (e: ReactWheelEvent<HTMLDivElement>) => {
    const el = stageRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const px = e.clientX - rect.left;
    const py = e.clientY - rect.top;
    const factor = e.deltaY < 0 ? 1.1 : 0.91;
    setTransform(prev => {
      const nextZoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, prev.zoom * factor));
      if (nextZoom === prev.zoom) return prev;
      const ratio = nextZoom / prev.zoom;
      return {
        zoom: nextZoom,
        x: Math.round(px - (px - prev.x) * ratio),
        y: Math.round(py - (py - prev.y) * ratio),
      };
    });
  };

  const handlePointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 || (e.target as Element).closest('button')) return;
    panRef.current = {
      startX: e.clientX,
      startY: e.clientY,
      origX: transform.x,
      origY: transform.y,
    };
  };

  const handlePointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const rect = stageRef.current?.getBoundingClientRect();
    if (rect) {
      setPointerPos({ x: e.clientX - rect.left, y: e.clientY - rect.top });
    }
    const pan = panRef.current;
    if (!pan) return;
    if (!e.currentTarget.hasPointerCapture(e.pointerId)) {
      if (Math.hypot(e.clientX - pan.startX, e.clientY - pan.startY) < 4) return;
      e.currentTarget.setPointerCapture(e.pointerId);
    }
    setTransform(prev => ({
      ...prev,
      x: pan.origX + (e.clientX - pan.startX),
      y: pan.origY + (e.clientY - pan.startY),
    }));
  };

  const handlePointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!panRef.current) return;
    panRef.current = null;
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      e.currentTarget.releasePointerCapture(e.pointerId);
    }
  };

  // Abnormal summary (including link statuses) & unknown health list (unified toolbar with FlowView).
  const healthSummary = useMemo(
    () =>
      summarizeMapHealth(
        map.components.filter(c => !orphanKeys.has(c.key)),
        map.links.filter(l => !orphanKeys.has(l.from) && !orphanKeys.has(l.to)),
        map.coverage,
      ),
    [map.components, map.links, map.coverage, orphanKeys],
  );
  const unknownComps = useMemo(
    () => map.components.filter(c => c.status === 'unknown').sort((a, b) => compare(a.name, b.name)),
    [map.components],
  );
  const summaryFocusKey = healthSummary.primaryCompKey
    ?? (healthSummary.primaryLink
      ? (compByKey.has(healthSummary.primaryLink.to) ? healthSummary.primaryLink.to : healthSummary.primaryLink.from)
      : null);
  const summaryFocusName = healthSummary.primaryCompName
    ?? (healthSummary.primaryLink
      ? `${compByKey.get(healthSummary.primaryLink.from)?.name ?? healthSummary.primaryLink.from} → ${compByKey.get(healthSummary.primaryLink.to)?.name ?? healthSummary.primaryLink.to}`
      : null);

  // Hover / keyboard-focus tooltip summary.
  const activeKey = hoveredKey ?? focusedKey;
  const tooltipInfo = useMemo(() => {
    if (!activeKey) return null;
    const overflowEntry = overflowByKey.get(activeKey);
    if (overflowEntry) {
      return {
        kind: 'overflow' as const,
        title: overflowEntry.title,
        members: overflowEntry.members,
        rect: overflowEntry.rect,
      };
    }
    if (activeKey.startsWith('link:')) {
      const link = linkById.get(activeKey.slice('link:'.length));
      if (!link) return null;
      const fromName = arch.model.fullNames?.get(link.from) || blockByKey.get(link.from)?.label || labels.usersLabel;
      const toName = arch.model.fullNames?.get(link.to) || blockByKey.get(link.to)?.label || link.to;
      const viaLines = link.via.slice(0, 8).map(v => ({
        from: arch.model.fullNames?.get(v.from) ?? compByKey.get(v.from)?.name ?? (v.from.startsWith('users:') ? labels.usersLabel : v.from),
        to: arch.model.fullNames?.get(v.to) ?? compByKey.get(v.to)?.name ?? v.to,
      }));
      return { kind: 'link' as const, link, fromName, toName, viaLines };
    }
    if (activeKey.startsWith('host:')) {
      const host = hostByKey.get(activeKey);
      return host ? { kind: 'host' as const, name: host.label, count: host.count ?? 0 } : null;
    }
    const comp = compByKey.get(activeKey);
    if (comp) {
      const relatedLinks = arch.model.links.filter(l =>
        l.via.some(v => v.from === activeKey || v.to === activeKey),
      );
      return { kind: 'comp' as const, comp, relatedLinks };
    }
    const blk = blockByKey.get(activeKey);
    if (blk && blk.kind === 'system') {
      return { kind: 'system' as const, block: blk };
    }
    return null;
  }, [activeKey, overflowByKey, linkById, blockByKey, compByKey, hostByKey, arch.model, labels.usersLabel]);

  const currentScopeLabel =
    selectedSystem === 'all'
      ? t('arch.exportGlobal')
      : (map.systems.find(s => s.id === selectedSystem)?.name ?? t('arch.exportGlobal'));
  const exportMounted = useKept(exportOpen || null);

  return (
    <ArchLabelsContext.Provider value={labels}>
      <div className="picus-arch flex h-full min-h-[420px] w-full min-w-0 flex-col overflow-hidden">
        {/* Toolbar */}
        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-panel px-4 py-2.5">
          <Select value={selectedSystem} onValueChange={setSelectedSystem}>
            <SelectTrigger aria-label={t('filter.application')} className="w-auto! max-w-[220px] border-line bg-panel">
              <span className="flex min-w-0 items-center gap-1.5">
                <span className="shrink-0 text-dim">{t('map.systemLabel')}</span>
                <span className="truncate"><SelectValue /></span>
              </span>
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t('filter.all')}</SelectItem>
              {map.systems.map(sys => (
                <SelectItem key={sys.id} value={sys.id}>{sys.name}</SelectItem>
              ))}
            </SelectContent>
          </Select>

          {showStatus && summaryFocusKey && summaryFocusName ? (
            <HealthFocus summary={healthSummary} name={summaryFocusName} onClick={() => handleSelectKey(summaryFocusKey)} />
          ) : showStatus ? (
            <span className="inline-flex h-8 items-center gap-1.5 px-1.5 text-xs text-muted">
              <span aria-hidden className={healthSummary.tone === 'ok' ? 'flow-dot-ok' : 'flow-dot-unknown'} />
              <span>{t('map.summaryNoIssues')}</span>
            </span>
          ) : null}

          <Popover>
            <PopoverTrigger asChild>
              <button
                type="button"
                className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-panel px-2.5 text-xs text-muted transition-colors hover:border-line-strong hover:text-fg"
              >
                <Activity size={13} aria-hidden className="text-dim" />
                <span className="tabular-nums">
                  {t('map.coverage', { withHealth: map.coverage.with_health, total: map.coverage.total })}
                </span>
              </button>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-80 p-3">
              <div className="mb-2 flex items-center justify-between gap-2">
                <span className="text-xs font-semibold text-fg">{t('map.coverageTitle')}</span>
                <span className="font-mono text-[11px] tabular-nums text-dim">
                  {map.coverage.with_health}/{map.coverage.total}
                </span>
              </div>
              {unknownComps.length === 0 ? (
                <p className="text-xs text-muted">{t('map.coverageAllKnown')}</p>
              ) : (
                <ul className="m-0 flex max-h-60 list-none flex-col gap-1 overflow-y-auto p-0">
                  {unknownComps.map(comp => (
                    <li key={comp.key}>
                      <button
                        type="button"
                        onClick={() => handleSelectKey(comp.key)}
                        className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-panel-2"
                      >
                        <span className="min-w-0 flex-1 truncate font-mono text-fg" title={comp.fullName}>{comp.name}</span>
                        <span className="shrink-0 text-[11px] text-dim">
                          {comp.reason
                            ? reasonText(comp.reason)
                            : t('map.coverageUnknown')}
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </PopoverContent>
          </Popover>

          {arch.model.orphanCount > 0 && (
            <span className="text-xs text-muted">{labels.orphanCount(arch.model.orphanCount)}</span>
          )}

          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Popover>
              <PopoverTrigger asChild>
                <Button variant="secondary">
                  <SlidersHorizontal size={13} aria-hidden />
                  <span className="max-sm:sr-only">{t('filter.displayOptions')}</span>
                </Button>
              </PopoverTrigger>
              <PopoverContent align="end" className="w-56 space-y-2.5 p-3">
                <div className="flex items-center justify-between gap-2 text-[13px] text-fg">
                  <label htmlFor={statusSwitchId} className="cursor-pointer select-none">
                    {t('arch.showStatus')}
                  </label>
                  <Switch id={statusSwitchId} checked={showStatus} onCheckedChange={setShowStatus} />
                </div>
                <div className="flex items-center justify-between gap-2 text-[13px] text-fg">
                  <label htmlFor={protoSwitchId} className="cursor-pointer select-none">
                    {t('arch.showProtocols')}
                  </label>
                  <Switch id={protoSwitchId} checked={showProtocols} onCheckedChange={setShowProtocols} />
                </div>
              </PopoverContent>
            </Popover>

            <Button variant="secondary" onClick={() => setExportOpen(true)}>
              <Download size={14} aria-hidden />
              <span>{t('arch.export')}</span>
            </Button>
          </div>
        </div>

        {/* Canvas stage */}
        <div
          ref={stageRef}
          className="arch-stage relative min-h-0 flex-1 overflow-hidden select-none"
          onWheel={handleWheel}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerUp}
          onPointerCancel={handlePointerUp}
          onPointerLeave={e => {
            if (!e.currentTarget.hasPointerCapture(e.pointerId)) panRef.current = null;
          }}
          onDoubleClick={e => {
            const sysEl = (e.target as Element).closest('[data-arch-system]');
            const sysId = sysEl?.getAttribute('data-arch-system');
            if (sysId) toggleSystemExpand(sysId);
          }}
        >
          {arch.model.blocks.length === 0 && arch.model.bands.length === 0 ? (
            <div className="flex h-full items-center justify-center p-6">
              <EmptyState
                title={t('arch.emptyTitle')}
                action={
                  selectedSystem !== 'all' ? (
                    <Button size="sm" onClick={() => setSelectedSystem('all')}>
                      {t('arch.showGlobal')}
                    </Button>
                  ) : undefined
                }
              >
                {selectedSystem !== 'all' ? t('arch.emptyAppHint') : undefined}
              </EmptyState>
            </div>
          ) : (
            <div
              style={{
                transform: `translate(${transform.x}px, ${transform.y}px) scale(${transform.zoom})`,
                transformOrigin: '0 0',
                width: arch.width,
                height: arch.height,
              }}
            >
              <ArchSvg
                arch={arch}
                theme="screen"
                showStatus={showStatus}
                showProtocols={showProtocols}
                highlight={highlight}
                focusedKey={focusedKey}
                overflowTooltipId={overflowTooltipId}
                onHover={setHoveredKey}
                onFocusKey={setFocusedKey}
                onSelect={handleSelectKey}
              />
            </div>
          )}

          {/* Hover / Focus Tooltip */}
          {tooltipInfo && (() => {
            const overflowPreview = tooltipInfo.kind === 'overflow'
              ? sliceOverflowPreview(tooltipInfo.members)
              : null;
            const tooltipStyle: { left: number; top?: number; bottom?: number } = (() => {
              if (tooltipInfo.kind !== 'overflow') {
                return {
                  left: Math.min(pointerPos.x + 14, Math.max(8, (viewport.w || 900) - 336)),
                  top: pointerPos.y + 14,
                };
              }
              const r = tooltipInfo.rect;
              const chipCenterX = transform.x + (r.x + r.w / 2) * transform.zoom;
              const chipTopY = transform.y + r.y * transform.zoom;
              const chipBottomY = transform.y + (r.y + r.h) * transform.zoom;
              const left = Math.max(8, Math.min(Math.round(chipCenterX - 120), Math.max(8, (viewport.w || 900) - 272)));
              if (viewport.h > 0 && chipBottomY + 260 > viewport.h && chipTopY > 180) {
                return { left, bottom: Math.max(8, Math.round(viewport.h - chipTopY + 8)) };
              }
              return { left, top: Math.max(8, Math.round(chipBottomY + 8)) };
            })();

            return (
              <div
                id={tooltipInfo.kind === 'overflow' ? overflowTooltipId : undefined}
                role="tooltip"
                className="pointer-events-none absolute z-40 w-max max-w-[320px] rounded-lg border border-line-strong bg-panel px-3 py-2 shadow-float [overflow-wrap:anywhere]"
                style={tooltipStyle}
              >
                {tooltipInfo.kind === 'overflow' && overflowPreview ? (
                  <div className="flex min-w-[200px] max-w-[260px] flex-col gap-1.5">
                    <div className="flex items-center justify-between gap-3">
                      <span className="truncate text-xs font-semibold text-fg">{tooltipInfo.title}</span>
                      <span className="shrink-0 text-[11px] tabular-nums text-dim">
                        {t('arch.foldedMembers', { count: tooltipInfo.members.length })}
                      </span>
                    </div>
                    <ul className="m-0 flex list-none flex-col gap-1 border-t border-line pt-1.5 p-0">
                      {overflowPreview.visible.map(member => (
                        <li key={member.key} className="flex items-center gap-2">
                          <span
                            aria-hidden
                            data-status-shape={statusDotShape(member.status)}
                            className={`shrink-0 ${statusDotClass(member.status)}`}
                          />
                          <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg">
                            {arch.model.fullNames?.get(member.key) ?? member.label}
                          </span>
                          <span className="sr-only">{t(`status.${member.status}`)}</span>
                        </li>
                      ))}
                    </ul>
                    {overflowPreview.remaining > 0 && (
                      <p className="m-0 border-t border-line pt-1 text-[11px] tabular-nums text-muted">
                        {t('arch.moreOverflow', { count: overflowPreview.remaining })}
                      </p>
                    )}
                  </div>
                ) : tooltipInfo.kind === 'link' ? (
                  <div className="flex flex-col gap-1">
                    <p className="font-mono text-xs font-semibold text-fg">
                      {tooltipInfo.fromName} → {tooltipInfo.toName}
                    </p>
                    <p className="text-[11px] text-muted">
                      {t(`map.edgeEvidence.${tooltipInfo.link.evidence}`)}
                      {tooltipInfo.link.protocol ? ` · ${tooltipInfo.link.protocol}` : ''}
                    </p>
                    {tooltipInfo.viaLines.length > 0 && (
                      <ul className="m-0 flex list-none flex-col gap-0.5 border-t border-line pt-1 p-0 font-mono text-[11px] text-dim">
                        {tooltipInfo.viaLines.map((v, i) => (
                          <li key={i}>{v.from} → {v.to}</li>
                        ))}
                        {tooltipInfo.link.via.length > tooltipInfo.viaLines.length && (
                          <li>+{tooltipInfo.link.via.length - tooltipInfo.viaLines.length}</li>
                        )}
                      </ul>
                    )}
                  </div>
                ) : tooltipInfo.kind === 'host' ? (
                  <div className="flex flex-col gap-0.5">
                    <p className="font-mono text-xs font-semibold text-fg">{tooltipInfo.name}</p>
                    <p className="text-[11px] text-muted">
                      {t('arch.hostComponents', { count: tooltipInfo.count })}
                    </p>
                  </div>
                ) : tooltipInfo.kind === 'system' ? (
                  <div className="flex flex-col gap-0.5">
                    <p className="text-xs font-semibold text-fg">
                      {tooltipInfo.block.label} · {tooltipInfo.block.instances ?? 0}
                    </p>
                    <p className="text-[11px] text-dim">{t('arch.expandHint')}</p>
                  </div>
                ) : tooltipInfo.kind === 'comp' ? (
                  <div className="flex flex-col gap-1">
                    <div className="flex items-center justify-between gap-3">
                      <span className="min-w-0 font-mono text-xs font-semibold text-fg">{tooltipInfo.comp.fullName ?? tooltipInfo.comp.name}</span>
                      <span className="shrink-0 text-[11px] text-muted">{t(`status.${tooltipInfo.comp.status}`)}</span>
                    </div>
                    {tooltipInfo.comp.reason && (
                      <p className="text-[11px] text-muted">
                        {reasonText(tooltipInfo.comp.reason)}
                      </p>
                    )}
                    {tooltipInfo.relatedLinks.length > 0 && (
                      <p className="text-[11px] text-dim">
                        {t('arch.hoverChipRelations', {
                          targets: tooltipInfo.relatedLinks
                            .map(l => blockByKey.get(l.to)?.label ?? l.to)
                            .slice(0, 5)
                            .join(', '),
                        })}
                      </p>
                    )}
                  </div>
                ) : null}
              </div>
            );
          })()}

          {/* Legend & Zoom Controls */}
          <div ref={controlsRef} className="absolute bottom-4 right-4 z-20 flex items-center gap-2">
            <Popover>
              <PopoverTrigger asChild>
                <button
                  type="button"
                  className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-2.5 text-xs text-muted transition-colors hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
                >
                  <SlidersHorizontal size={13} aria-hidden />
                  <span>{t('legend.title')}</span>
                </button>
              </PopoverTrigger>
              <PopoverContent align="end" side="top" className="max-h-[var(--radix-popover-content-available-height)] w-[256px] overflow-y-auto p-3 text-xs">
                <div className="mb-2 grid grid-cols-2 gap-1.5 text-xs text-muted">
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-ok" />{t('legend.healthOk')}</span>
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-warn" />{t('legend.healthWarn')}</span>
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-bad" />{t('legend.healthBad')}</span>
                  <span className="inline-flex items-center gap-1.5"><span aria-hidden className="flow-dot-unknown" />{t('map.legendUnknown')}</span>
                </div>
                <div className="mb-2 h-px bg-line" />
                <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-xs text-muted">
                  <li className="flex items-center gap-2.5">
                    <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge)" strokeWidth="1.6" /></svg>
                    <span>{t('map.legendSync')}</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge)" strokeWidth="1.6" strokeDasharray="8 4" /></svg>
                    <span>{t('map.legendAsync')}</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <svg aria-hidden width="28" height="10"><line x1="1" y1="5" x2="27" y2="5" stroke="var(--color-topo-edge-weak)" strokeWidth="1.4" strokeDasharray="2 4" /></svg>
                    <span>{t('map.legendTcp')}</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <span className="inline-flex w-[28px] justify-center font-mono text-[10px] font-semibold text-muted">×N</span>
                    <span>{t('arch.legendInstances')}</span>
                  </li>
                </ul>
                <div className="my-2 h-px bg-line" />
                <div className="mb-2 grid grid-cols-2 gap-1.5 text-xs text-muted">
                  {([
                    ['access', 'access'],
                    ['app', 'app'],
                    ['mw', 'middleware'],
                    ['data', 'data'],
                  ] as const).map(([tone, rowKey]) => (
                    <span key={tone} className="inline-flex items-center gap-1.5">
                      <span
                        aria-hidden
                        className="size-2.5 shrink-0 rounded-[3px] border-[1.5px]"
                        style={{
                          borderColor: `var(--color-topo-tier-${tone}-fg)`,
                          backgroundColor: `var(--color-topo-tier-${tone}-soft)`,
                        }}
                      />
                      <span>{t(`arch.tiers.${rowKey}`)}</span>
                    </span>
                  ))}
                </div>
                <HostLegend hosts={map.hosts} />
              </PopoverContent>
            </Popover>

            <div className="flex h-8 overflow-hidden rounded-lg border border-line-strong bg-panel">
              <Tooltip content={t('canvas.zoomOut')}>
                <button
                  type="button"
                  aria-label={t('canvas.zoomOut')}
                  onClick={() => adjustZoom(1 / 1.15)}
                  className="motion-fast grid h-full w-8 place-items-center border-r border-line text-fg transition-colors hover:bg-panel-2"
                >
                  <Minus size={14} aria-hidden />
                </button>
              </Tooltip>
              <Tooltip content={t('canvas.fit')}>
                <button
                  type="button"
                  aria-label={t('canvas.fit')}
                  onClick={() => fitToViewport()}
                  className="motion-fast grid h-full w-8 place-items-center border-r border-line text-fg transition-colors hover:bg-panel-2"
                >
                  <Maximize2 size={13} aria-hidden />
                </button>
              </Tooltip>
              <Tooltip content={t('canvas.zoomIn')}>
                <button
                  type="button"
                  aria-label={t('canvas.zoomIn')}
                  onClick={() => adjustZoom(1.15)}
                  className="motion-fast grid h-full w-8 place-items-center text-fg transition-colors hover:bg-panel-2"
                >
                  <Plus size={14} aria-hidden />
                </button>
              </Tooltip>
            </div>
          </div>
        </div>

        {exportMounted && (
          <Suspense fallback={null}>
            <ArchExportDialog
              open={exportOpen}
              onOpenChange={setExportOpen}
              map={map}
              selectedSystem={selectedSystem}
              scopeLabel={currentScopeLabel}
              initialStatus={showStatus}
              initialProtocols={showProtocols}
            />
          </Suspense>
        )}
      </div>
    </ArchLabelsContext.Provider>
  );
}
