import { ExternalLink } from 'lucide-react';
import { useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { layerTierTone, middleEllipsisToWidth, tierTokens } from '../../topology/map/visual';
import type { TopologyBlockData, TopologyNodeCard } from '../types';
import { topologyFocus, topologyLinkPath, topologyShape, topologyStatus } from './dashLayout';
import { usePageRenderContext } from './RichText';
import { useContainerWidth } from './useNarrowWidth';

/** Pure SVG 1–2 hop mini topology graph reusing the console's tier tokens. */
/** Below this share of its natural width a left-to-right path is redrawn top to bottom. */
const TOPOLOGY_MIN_SCALE = 0.85;
const TOPOLOGY_SLOT_W = 148;
const TOPOLOGY_VERTICAL_GAP = 52;
const TOPOLOGY_VERTICAL_PAD = 12;

export function TopologyBlock({ data }: { data: TopologyBlockData }) {
  const { t } = useTranslation('reports');
  const { t: tTopology } = useTranslation('topology', { useSuspense: false });
  const { staticMode, reading } = usePageRenderContext();
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  const focus = topologyFocus(data);
  const { hops, byHop, width: wideW, height: wideH, rowHeight: rowH, maxScale } = topologyShape(data);

  // In a narrow rail a path of three or more hops would shrink its names past reading; there it runs
  // top to bottom instead. Exports keep the left-to-right drawing they were laid out for.
  const frame = useRef<HTMLDivElement | null>(null);
  const frameWidth = useContainerWidth(frame);
  const vertical = !staticMode && hops.length >= 3 && frameWidth > 0 && frameWidth < wideW * TOPOLOGY_MIN_SCALE;

  if (nodes.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const cardH = 28;
  const pos = new Map<string, { x: number; y: number; w: number; h: number; rank: number; node: TopologyNodeCard }>();
  let svgW = wideW;
  let svgH = wideH;
  if (vertical) {
    const slotW = TOPOLOGY_SLOT_W;
    const cardW = slotW - 24;
    const widest = Math.max(2, ...hops.map(hop => byHop.get(hop)!.length));
    svgW = widest * slotW;
    svgH = TOPOLOGY_VERTICAL_PAD * 2 + (hops.length - 1) * TOPOLOGY_VERTICAL_GAP + cardH;
    hops.forEach((hop, rowIdx) => {
      const list = byHop.get(hop)!;
      const startX = (svgW - list.length * slotW) / 2;
      list.forEach((node, colIdx) => {
        pos.set(String(node.id), {
          x: startX + colIdx * slotW + (slotW - cardW) / 2,
          y: TOPOLOGY_VERTICAL_PAD + rowIdx * TOPOLOGY_VERTICAL_GAP,
          w: cardW,
          h: cardH,
          rank: rowIdx,
          node,
        });
      });
    });
  } else {
    // Spend extra horizontal space on names and links, without growing row heights.
    const naturalCol = wideW / hops.length;
    const available = staticMode && !frameWidth ? 720 : frameWidth;
    const colW = Math.max(naturalCol, Math.min(264, available / maxScale / hops.length));
    svgW = colW * hops.length;
    const cardW = Math.min(214, colW - Math.max(24, colW * 0.18));
    hops.forEach((hop, colIdx) => {
      const list = byHop.get(hop)!;
      const totalH = list.length * rowH;
      const startY = (svgH - totalH) / 2 + (rowH - cardH) / 2;
      list.forEach((node, rowIdx) => {
        const id = String(node.id);
        const x = colIdx * colW + (colW - cardW) / 2;
        const y = startY + rowIdx * rowH;
        pos.set(id, { x, y, w: cardW, h: cardH, rank: colIdx, node });
      });
    });
  }

  return (
    <div className="flex h-full flex-col gap-2">
      <div ref={frame} className="flex flex-1 items-center justify-center rounded-lg border border-panel-2 bg-bg/50 p-2">
        {/* Drawn near its natural size: a two-node path stays a short band instead of being blown up to the card width. */}
        <svg
          viewBox={`0 0 ${svgW} ${svgH}`}
          role="img"
          aria-label={t('topology.aria')}
          className="block h-auto w-full select-none"
          style={{ maxWidth: svgW * maxScale }}
        >
          {edges.map((edge, idx) => {
            const from = pos.get(edge.from);
            const to = pos.get(edge.to);
            if (!from || !to) return null;
            const d = topologyLinkPath(from, to, vertical, vertical ? svgW : svgH);
            const edgeStatus = topologyStatus(edge.state);
            const stroke =
              edgeStatus === 'bad'
                ? 'var(--color-bad)'
                : edgeStatus === 'warn'
                  ? 'var(--color-warn)'
                  : 'var(--color-topo-flow)';
            return (
              <path
                key={`${edge.from}-${edge.to}-${idx}`}
                d={d}
                fill="none"
                stroke={stroke}
                strokeWidth={edgeStatus === 'bad' ? 1.8 : 1.25}
                strokeLinejoin="round"
                strokeOpacity={0.75}
              />
            );
          })}
          {[...pos.entries()].map(([id, box]) => {
            const { node } = box;
            const kindLabel = node.kind
              ? tTopology(`kind.${node.kind}`, { defaultValue: staticMode ? t('table.values.unknown') : node.kind })
              : node.kind;
            const tierStyle = tierTokens(layerTierTone(node.kind ?? 'service'));
            const status = topologyStatus(node.status);
            const bad = status === 'bad', warn = status === 'warn';
            const fill = bad
              ? 'var(--color-bad-soft)'
              : warn
                ? 'var(--color-warn-soft)'
                : 'var(--color-topo-card)';
            const stroke = bad
              ? 'var(--color-bad)'
              : node.highlight
                ? 'var(--color-accent-fg)'
                : warn
                  ? 'var(--color-warn)'
                  : 'var(--color-topo-card-line)';
            const dotColor = bad ? 'var(--color-bad)' : warn ? 'var(--color-warn)' : status === 'ok' ? 'var(--color-ok)' : 'var(--color-muted)';
            const isCenter = node === focus;
            return (
              <g key={id}>
                <title>{`${node.name}${kindLabel ? ` (${kindLabel})` : ''}`}</title>
                <rect
                  x={box.x}
                  y={box.y}
                  width={box.w}
                  height={box.h}
                  rx={6}
                  fill={fill}
                  stroke={stroke}
                  strokeWidth={isCenter || node.highlight ? 1.8 : 1.1}
                />
                <rect
                  x={box.x + 6}
                  y={box.y + (box.h - 10) / 2}
                  width={10}
                  height={10}
                  rx={3}
                  fill={tierStyle.soft}
                  stroke={tierStyle.fg}
                  strokeWidth={1.25}
                />
                <text
                  x={box.x + 21}
                  y={box.y + box.h / 2 + 3.5}
                  fill="var(--color-fg)"
                  fontSize="12"
                  fontWeight={isCenter ? 600 : 400}
                >
                  {middleEllipsisToWidth(node.name, box.w - 34, 12, isCenter ? 600 : 400)}
                </text>
                <circle cx={box.x + box.w - 9} cy={box.y + box.h / 2} r={3} fill={dotColor} />
              </g>
            );
          })}
        </svg>
      </div>
      {!staticMode && !reading && data.path && (
        <div className="flex justify-end print:hidden" data-export-hide="">
          <Link to={data.path} className="inline-flex items-center gap-1 text-xs font-medium text-accent-fg hover:underline">
            <span>{t('topology.openFull')}</span>
            <ExternalLink size={12} aria-hidden />
          </Link>
        </div>
      )}
    </div>
  );
}
