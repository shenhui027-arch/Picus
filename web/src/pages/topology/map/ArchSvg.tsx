import { useContext, useMemo } from 'react';
import type { EdgeSelection } from './edgeSelection';
import type { MapStatus } from './api';
import { LINKED_ROWS, type ArchBlock, type ArchRow } from './archModel';
import type { ArchLayout } from './archLayout';
import {
  ARCH_CARD_FONT_SIZE,
  ARCH_LABEL_COL_W,
  ARCH_SYS_HEAD_H,
  ArchLabelsContext,
  archPalette,
  archRowTierTone,
  bandSummaryLabel,
  layoutBandItems,
  layoutFoldedChips,
  type ArchThemePalette,
} from './archTheme';
import { estimateTextWidth, middleEllipsisToWidth, statusDotShape } from './visual';

const ARROW_LEN = 7;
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
  edgeSelection,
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
  edgeSelection?: EdgeSelection;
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

        const target = edgeSelection?.(link.via);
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
            {...target}
            onFocus={target ? () => onFocusKey?.(linkKey) : undefined}
            onBlur={target ? () => onFocusKey?.(null) : undefined}
            opacity={lit || target?.['aria-pressed'] ? 1 : 0.25}
            style={interactive ? { cursor: 'pointer', transition: 'opacity var(--motion-fast) var(--ease-smooth)' } : undefined}
            onMouseEnter={onHover ? () => onHover(linkKey) : undefined}
            onMouseLeave={onHover ? () => onHover(null) : undefined}
          >
            {onHover && (
              <path d={route.path} fill="none" stroke={target?.['aria-pressed'] ? pal.accent : 'transparent'} strokeOpacity={0.24} strokeWidth={12} />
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
