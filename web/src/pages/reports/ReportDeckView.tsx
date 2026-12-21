import { useMemo, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import { layerTierTone } from '../topology/map/visual';
import { topologyShape } from './blocks/dashLayout';
import { usePageRenderContext } from './blocks/RichText';
import { SparklineBlock } from './blocks/VisualBlocks';
import { masterDesign } from './deckArtwork';
import { brand, tablePaint, type Template } from './deckTemplates';
import { DECK_LAYOUT } from './layoutTokens';
import { face, monoFace, type Box, type Content, type Page, type TablePart } from './pptxLayout';
import type { PresentationPlan } from './pptxPlan';
import type { ChartBlockData, TopologyBlockData, TopologyNodeCard } from './types';

const DECK_PAGE_CSS = `
@page {
  size: ${DECK_LAYOUT.width}px ${DECK_LAYOUT.height}px;
  margin: 0;
  background: #ffffff;
  color-scheme: light;
}
`;

function clipTopoLabel(text: string, maxPx: number): string {
  let px = 0;
  for (let i = 0; i < text.length; i += 1) {
    const w = text.charCodeAt(i) > 0x2e7f ? 11 : 6.5;
    if (px + w > maxPx - 8) return `${text.slice(0, Math.max(1, i))}…`;
    px += w;
  }
  return text;
}

/** High-legibility presentation topology renderer filling >= 55% of the slide panel. */
function DeckTopologyCanvas({ data, template }: { data: TopologyBlockData; template: Template }) {
  const palette = getExportChartTheme(template.interior.scheme);
  const { t } = useTranslation('reports');
  const nodes = data.nodes ?? [];
  const edges = data.edges ?? [];
  if (nodes.length === 0) {
    return <p className="report-deck-muted">{t('blocks.missingData')}</p>;
  }

  const { hops, byHop, maxRows } = topologyShape(data);
  const colW = 240;
  const cardW = 196;
  const cardH = 48;
  const rowH = maxRows >= 4 ? 66 : 78;
  const padX = 24;
  const padY = 24;
  const svgW = Math.max(640, hops.length * colW + padX * 2);
  const svgH = Math.max(220, padY * 2 + maxRows * rowH);

  const pos = new Map<string, { x: number; y: number; w: number; h: number; node: TopologyNodeCard }>();
  hops.forEach((hop, colIdx) => {
    const list = byHop.get(hop)!;
    const totalH = list.length * rowH;
    const startY = (svgH - totalH) / 2 + (rowH - cardH) / 2;
    list.forEach((node, rowIdx) => {
      const id = String(node.id);
      const x = padX + colIdx * colW + (colW - cardW) / 2;
      const y = startY + rowIdx * rowH;
      pos.set(id, { x, y, w: cardW, h: cardH, node });
    });
  });

  return (
    <div className="report-deck-topology-stage">
      <svg
        viewBox={`0 0 ${svgW} ${svgH}`}
        role="img"
        aria-label={t('topology.aria')}
        className="report-deck-topology-svg"
        preserveAspectRatio="xMidYMid meet"
      >
        <defs>
          <marker id="deck-topo-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1 L 10 5 L 0 9 z" fill={palette.dim} />
          </marker>
          <marker id="deck-topo-arrow-bad" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1 L 10 5 L 0 9 z" fill={palette.danger} />
          </marker>
          <marker id="deck-topo-arrow-warn" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1 L 10 5 L 0 9 z" fill={palette.warn} />
          </marker>
        </defs>

        {edges.map((edge, idx) => {
          const from = pos.get(edge.from);
          const to = pos.get(edge.to);
          if (!from || !to) return null;
          const forward = from.x <= to.x;
          const x1 = forward ? from.x + from.w : from.x;
          const y1 = from.y + from.h / 2;
          const x2 = forward ? to.x : to.x + to.w;
          const y2 = to.y + to.h / 2;
          const d = `M${x1} ${y1} C${(x1 + x2) / 2} ${y1}, ${(x1 + x2) / 2} ${y2}, ${x2} ${y2}`;
          const isBad = edge.state === 'bad';
          const isWarn = edge.state === 'warn';
          const stroke = isBad ? palette.danger : isWarn ? palette.warn : palette.dim;
          const marker = isBad
            ? 'url(#deck-topo-arrow-bad)'
            : isWarn
              ? 'url(#deck-topo-arrow-warn)'
              : 'url(#deck-topo-arrow)';
          return (
            <path
              key={`${edge.from}-${edge.to}-${idx}`}
              d={d}
              fill="none"
              stroke={stroke}
              strokeWidth={isBad ? 2.4 : 1.75}
              strokeDasharray={isWarn ? '6 4' : undefined}
              markerEnd={marker}
            />
          );
        })}

        {[...pos.entries()].map(([id, box]) => {
          const { node } = box;
          const tierStyle = 'tier-' + layerTierTone(node.kind ?? 'service');
          const bad = node.status === 'bad' || node.status === 'down';
          const warn = node.status === 'warn' || node.status === 'degraded';
          const fill = bad ? palette.badSoft : warn ? palette.warnSoft : palette.panel;
          const stroke = bad ? palette.danger : node.highlight ? palette.accent : warn ? palette.warn : palette.lineStrong;
          const healthy = node.status === 'ok' || node.status === 'healthy' || node.status === 'up';
          const dotColor = bad ? palette.danger : warn ? palette.warn : healthy ? palette.ok : palette.muted;
          const statusGlyph = bad ? '✕' : warn ? '▲' : healthy ? '●' : '–';
          const isCenter = id === String(data.center) || (Boolean(data.center) && node.name === data.center);
          return (
            <g key={id}>
              <rect
                x={box.x}
                y={box.y}
                width={box.w}
                height={box.h}
                rx={8}
                fill={fill}
                stroke={stroke}
                strokeWidth={isCenter || node.highlight || bad ? 2 : 1.25}
              />
              <rect
                x={box.x + 12}
                y={box.y + (box.h - 14) / 2}
                width={14}
                height={14}
                rx={3}
                fill={palette.topology[tierStyle + '-soft'] || palette.panel2}
                stroke={palette.topology[tierStyle + '-fg'] || palette.accent}
                strokeWidth={1.25}
              />
              <text
                x={box.x + 34}
                y={box.y + box.h / 2 + 5}
                fill={palette.text}
                fontSize="14"
                fontWeight={isCenter || bad ? 600 : 500}
              >
                {clipTopoLabel(node.name, box.w - 64)}
              </text>
              <text
                x={box.x + box.w - 14}
                y={box.y + box.h / 2 + 4.5}
                textAnchor="end"
                fill={dotColor}
                fontSize="12"
                fontWeight={700}
              >
                {statusGlyph}
              </text>
            </g>
          );
        })}
      </svg>

      <div className="report-deck-topology-legend" style={{ color: palette.muted }}>
        <span className="report-deck-topo-leg-item">
          <span className="report-deck-topo-glyph is-ok" aria-hidden>●</span>
          <span>{t('deck.topologyLegendNormal')}</span>
        </span>
        <span className="report-deck-topo-leg-item">
          <span className="report-deck-topo-glyph is-warn" aria-hidden>▲</span>
          <span>{t('deck.topologyLegendWarn')}</span>
        </span>
        <span className="report-deck-topo-leg-item">
          <span className="report-deck-topo-glyph is-bad" aria-hidden>✕</span>
          <span>{t('deck.topologyLegendBad')}</span>
        </span>
      </div>
    </div>
  );
}


function place({ x, y, w, h }: Box): CSSProperties {
  return { position: 'absolute', left: x, top: y, width: w, height: h };
}

function MasterLayer({ design }: { design: ReturnType<typeof masterDesign> }) {
  const { wordmark, bars, artwork } = design;
  return <div aria-hidden="true" className="report-deck-master">
    {bars.map(({ area, color }, i) => <div key={i} style={{ ...place(area), background: '#' + color }} />)}
    {artwork.map(({ area, svg }, i) => <div key={i} style={place(area)} dangerouslySetInnerHTML={{ __html: svg }} />)}
    <b style={{ ...place(wordmark.area), color: '#' + wordmark.color, fontSize: wordmark.size, display: 'flex', alignItems: 'center' }}>Picus</b>
  </div>;
}

function EvidenceTable({ part, actions, template }: { part: TablePart; actions: boolean; template: Template }) {
  const row = (i: number) => {
    const { fill, ink, line } = tablePaint(template, i);
    const Cell = i ? 'td' : 'th';
    return <tr key={i} style={{ height: part.heights[i], background: '#' + fill }}>
      {part.rows[i].map((cell, j) => <Cell key={j} scope={i ? undefined : 'col'} style={{
        fontWeight: !i || cell.bold ? 700 : 400, fontFamily: cell.mono ? monoFace : face,
        textAlign: part.right[j] ? 'right' : 'left', borderBottomColor: '#' + line,
        color: '#' + (i && cell.color ? template.interior.semanticInk(cell.color) : ink),
      }}>{cell.text}</Cell>)}
    </tr>;
  };
  return <table className={actions ? 'report-deck-actions-table' : undefined} style={{ width: part.pos.w, fontSize: part.size }}>
    <colgroup>{part.widths.map((width, i) => <col key={i} style={{ width }} />)}</colgroup>
    <thead>{row(0)}</thead>
    <tbody>{part.rows.slice(1).map((_, i) => row(i + 1))}</tbody>
  </table>;
}

function Figure({ item, template }: { item: Extract<Content, { kind: 'figure' }>; template: Template }) {
  const { t } = useTranslation('reports');
  const { prerenderedCharts } = usePageRenderContext();
  const { block, caption, svg } = item.figure;
  const pre = item.renderKey && prerenderedCharts?.get(item.renderKey);
  const plot = svg?.svg || (pre && pre.svg);
  // SVG comes only from the typed, local chart renderers. A failed split
  // cannot fall back to a different series or the original unfiltered plot.
  if (plot) return <div className="report-ssr-chart" role="img" aria-label={caption} dangerouslySetInnerHTML={{ __html: plot }} />;
  if (block.type === 'topology') return <DeckTopologyCanvas template={template} data={(block.data ?? {}) as TopologyBlockData} />;
  if (block.type === 'sparkline') return <SparklineBlock data={(block.data ?? {}) as ChartBlockData} compact={item.pos.w < 640} />;
  return prerenderedCharts ? <span>{t('deck.figureUnavailable')}</span> : null;
}

function Draw({ item, page, template }: { item: Content; page: Page; template: Template }) {
  const style = place(item.pos);
  switch (item.kind) {
    case 'text':
      return <div className={'report-deck-text report-deck-' + (item.role || 'body-text')} style={{
        ...style, fontSize: item.size, color: '#' + (item.color || brand.ink), fontWeight: item.bold ? 700 : 400,
        fontFamily: item.mono ? monoFace : face, textAlign: item.align || 'left',
      }}><span>{item.text}</span></div>;
    case 'table':
      return <div className="report-deck-table-body" style={style}>
        <EvidenceTable part={item} template={template} actions={page.kind === 'actions'} />
      </div>;
    case 'figure':
      return <div data-figure-key={item.figure.block.key} data-render-key={item.renderKey} className="report-deck-figure-canvas"
        style={item.figure.svg || item.figure.block.type === 'sparkline' ? { ...style, color: '#' + brand.ink, background: '#' + brand.paper } : style}>
        <Figure item={item} template={template} />
      </div>;
    default:
      return <div aria-hidden="true" style={{ ...style, background: '#' + item.color, borderRadius: item.kind === 'event' ? '50%' : 0 }} />;
  }
}

function masters(template: Template) {
  return new Map((Object.keys(template.sheets) as Page['master'][]).map(id => [id, masterDesign(template, id)]));
}

export function ReportDeckView({ plan }: { plan: PresentationPlan }) {
  const { pages, template } = plan;
  const designs = useMemo(() => masters(template), [template]);
  return <div className="report-deck report-static report-theme-light" data-deck-template={template.id} style={{ fontFamily: face }}>
    <style>{DECK_PAGE_CSS}</style>
    {pages.map((page, index) => {
      const design = designs.get(page.master)!;
      const dense = page.master === 'Briefing' || page.master === 'Evidence';
      return <section key={index} className={'report-deck-slide report-deck-' + (page.layout || page.kind)}
        aria-label={page.title} data-slide-kind={page.kind} data-slide-rhythm={dense ? 'dense' : 'anchor'}
        data-slide-number={index + 1} data-figure-layout={page.kind === 'figure' ? page.layout : undefined}
        style={{ color: '#' + design.stock.ink, background: '#' + design.stock.background }}>
        <MasterLayer design={design} />
        {page.items.map((item, j) => <Draw key={j} item={item} page={page} template={template} />)}
      </section>;
    })}
  </div>;
}
