import { useMemo, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { usePageRenderContext } from './blocks/RichText';
import { SparklineBlock } from './blocks/VisualBlocks';
import { masterDesign } from './deckArtwork';
import { brand, tablePaint, type Template } from './deckTemplates';
import { DECK_LAYOUT } from './layoutTokens';
import { face, monoFace, type Box, type Content, type Page, type TablePart } from './pptxLayout';
import type { PresentationPlan } from './pptxPlan';
import type { ChartBlockData } from './types';

const DECK_PAGE_CSS = `
@page {
  size: ${DECK_LAYOUT.width}px ${DECK_LAYOUT.height}px;
  margin: 0;
  background: #ffffff;
  color-scheme: light;
}
`;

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

function Figure({ item }: { item: Extract<Content, { kind: 'figure' }> }) {
  const { t } = useTranslation('reports');
  const { prerenderedCharts } = usePageRenderContext();
  const { block, caption, svg } = item.figure;
  const pre = item.renderKey && prerenderedCharts?.get(item.renderKey);
  const plot = svg?.svg || (pre && pre.svg);
  // SVG comes only from the typed, local chart renderers. A failed split
  // cannot fall back to a different series or the original unfiltered plot.
  if (plot) return <div className="report-ssr-chart" role="img" aria-label={caption} dangerouslySetInnerHTML={{ __html: plot }} />;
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
    case 'band': {
      const { left, right, thickness, pos: { w, h } } = item;
      const mid = w / 2;
      const path = ['M', 0, left, 'C', mid, left, mid, right, w, right, 'V', right + thickness,
        'C', mid, right + thickness, mid, left + thickness, 0, left + thickness, 'Z'].join(' ');
      return <svg aria-hidden="true" style={style} viewBox={'0 0 ' + w + ' ' + h} preserveAspectRatio="none">
        <path d={path} fill={'#' + item.color} fillOpacity={0.56} />
      </svg>;
    }
    case 'table':
      return <div className="report-deck-table-body" style={style}>
        <EvidenceTable part={item} template={template} actions={page.kind === 'actions'} />
      </div>;
    case 'figure':
      return <div data-figure-key={item.figure.block.key} data-render-key={item.renderKey} className="report-deck-figure-canvas"
        style={(item.figure.svg && item.figure.block.type !== 'topology') || item.figure.block.type === 'sparkline' ? { ...style, color: '#' + brand.ink, background: '#' + brand.paper } : style}>
        <Figure item={item} />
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
        {page.items.map((item, j) => {
          const group = page.drawings?.find(d => j >= d.first && j < d.end);
          if (!group) return <Draw key={j} item={item} page={page} template={template} />;
          if (j !== group.first) return null;
          return <div key={j} className="report-deck-drawing" role="group" aria-label={group.caption}
            data-figure-key={group.key} style={place(group.pos)}>
            {page.items.slice(j, group.end).map((part, k) => {
              const pos = { ...part.pos, x: part.pos.x - group.pos.x, y: part.pos.y - group.pos.y };
              return <Draw key={k} item={{ ...part, pos }} page={page} template={template} />;
            })}
          </div>;
        })}
      </section>;
    })}
  </div>;
}
