import { useMemo, type CSSProperties, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { cx } from '../../ui/cx';
import { rcaVerdictText } from '../investigate/rcaVerdict';
import { layerTierTone, tierTokens } from '../topology/map/visual';
import {
  CalloutBlock,
  ChecklistBlock,
  ComparisonBlock,
  KvBlock,
  ScorecardBlock,
  StatsBlock,
  TableBlock,
  TextBlock,
} from './blocks/CoreBlocks';
import { topologyShape } from './blocks/dashLayout';
import { PageRenderContext, usePageRenderContext } from './blocks/RichText';
import { labelVisualLength } from './blocks/chart/buildOption';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { ChartBlock, LogExcerptBlock, RankingBlock, SparklineBlock } from './blocks/VisualBlocks';
import { PhaseTimeline } from './blocks/PhaseTimeline';
import { hasPhaseTimeline } from './blocks/phaseModel';
import { kpiToneClass } from './ReportDocumentView';
import { formatMetricValue, formatUnitLabel } from './format';
import { nowrapTableColumns, usePageLabels } from './labels';
import { DECK_LAYOUT, DECK_SLOTS } from './layoutTokens';
import type { Deck, DeckPage } from './reportDeck';
import { prepareDocTimelineEvents, resolveExportTimezone, type ReportAppendix, type ReportFigure, type ReportKpi } from './reportDoc';

/** A short table opens its rows toward the template's table rhythm instead of hugging the panel top. */
/** A text slide this short (visual length, CJK counts 2) reads as one statement, set large. */
const DECK_STATEMENT_MAX = 240;

function DeckKpiCard({ kpi }: { kpi: ReportKpi }) {
  const visLen = labelVisualLength(kpi.value);
  const symbol = kpiStatusSymbol(kpi.tone);
  return (
    <div className="report-deck-kpi">
      <div className="report-deck-kpi-label">{kpi.label}</div>
      <div className={cx('report-deck-kpi-value', kpiToneClass[kpi.tone], visLen > 13 ? 'is-xlong' : visLen > 9 && 'is-long')}>
        {kpi.value}
      </div>
      {kpi.compare && (
        <div className={cx('report-deck-kpi-compare', kpi.tone !== 'neutral' && kpiToneClass[kpi.tone])}>
          {symbol && <span className="report-deck-kpi-symbol" aria-hidden>{symbol}</span>}
          <span>{kpi.compare}</span>
        </div>
      )}
    </div>
  );
}

/** Short tables stretch their rows to fill the slide, leaving a tenth of the space for a row that wraps more than estimated. */
function deckRowRhythm(rows: number, space = 320): CSSProperties | undefined {
  if (rows <= 0 || rows > 5) return undefined;
  return { ['--deck-row-h' as string]: `${Math.min(88, Math.floor((space * 0.85) / rows))}px` } as CSSProperties;
}
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  KvBlockData,
  LogExcerptBlockData,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  TopologyNodeCard,
  WaterfallBlockData,
} from './types';

const DECK_PAGE_CSS = `
@page {
  size: ${DECK_LAYOUT.width}px ${DECK_LAYOUT.height}px;
  margin: 0;
  background: #ffffff;
  color-scheme: light;
}
`;

function stripRedundantAxisUnits(data: ChartBlockData, pre?: PrerenderedChart): ChartBlockData {
  if (!pre || !data.axis_units || pre.visuals.length === 0) return data;
  const allHaveUnit = pre.visuals.every(vis => {
    const unitTag = formatUnitLabel(vis.unit);
    if (!unitTag) return true;
    const name = vis.name.trim();
    return name.endsWith(`(${unitTag})`) || name.endsWith(`（${unitTag}）`);
  });
  return allHaveUnit ? { ...data, axis_units: undefined } : data;
}

function kpiStatusSymbol(tone: 'ok' | 'warn' | 'bad' | 'neutral'): string {
  switch (tone) {
    case 'ok':
      return '●';
    case 'warn':
      return '▲';
    case 'bad':
      return '■';
    default:
      return '';
  }
}

function riskToneClass(risk: string): string {
  if (risk === 'immediate' || risk === 'approval') return 'is-bad';
  if (risk === 'ticket' || risk === 'follow_up') return 'is-warn';
  if (risk === 'read_only' || risk === 'prevent') return 'is-ok';
  return 'is-neutral';
}

function DeckFooter({
  reportNo,
  unconfirmed,
  notice,
  pageNumber,
  totalPages,
}: {
  reportNo: string;
  unconfirmed: boolean;
  notice?: string;
  pageNumber: number;
  totalPages: number;
}) {
  const { t } = useTranslation('reports');
  const tagText = notice || (unconfirmed ? t('doc.cover.aiUnconfirmed') : '');
  return (
    <footer className="report-deck-footer">
      <div className="report-deck-footer-left">
        {tagText && <span className="report-deck-ai-tag">{tagText}</span>}
      </div>
      <div className="report-deck-footer-right">
        <span className="report-deck-page-meta">{`${reportNo} · ${pageNumber} / ${totalPages}`}</span>
      </div>
    </footer>
  );
}

function DeckContentShell({
  kind,
  rhythm,
  pageNumber,
  totalPages,
  title,
  sectionTag,
  leftMeta,
  footer,
  children,
}: {
  kind: DeckPage['kind'];
  rhythm: DeckPage['rhythm'];
  pageNumber: number;
  totalPages: number;
  title: ReactNode;
  sectionTag?: string;
  leftMeta?: string;
  footer: Deck['footer'];
  children: ReactNode;
}) {
  return (
    <section
      className={cx('report-deck-slide', `report-deck-slide-${kind}`)}
      data-slide-kind={kind}
      data-slide-rhythm={rhythm}
      data-slide-number={pageNumber}
    >
      <div className="report-deck-topbar">
        <span className="report-deck-topbar-brand">{leftMeta || 'PICUS'}</span>
        {sectionTag && <span className="report-deck-section-tag">{sectionTag}</span>}
      </div>

      <header className="report-deck-title-slot">
        <h2 className="report-deck-title">{title}</h2>
      </header>

      <div className="report-deck-body">{children}</div>

      <DeckFooter
        reportNo={footer.reportNo}
        unconfirmed={footer.unconfirmed}
        notice={footer.notice}
        pageNumber={pageNumber}
        totalPages={totalPages}
      />
    </section>
  );
}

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
function DeckTopologyCanvas({ data }: { data: TopologyBlockData }) {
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
            <path d="M 0 1 L 10 5 L 0 9 z" fill="#64748B" />
          </marker>
          <marker id="deck-topo-arrow-bad" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1 L 10 5 L 0 9 z" fill="#C62828" />
          </marker>
          <marker id="deck-topo-arrow-warn" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
            <path d="M 0 1 L 10 5 L 0 9 z" fill="#B45309" />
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
          const stroke = isBad ? '#C62828' : isWarn ? '#B45309' : '#64748B';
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
          const tierStyle = tierTokens(layerTierTone(node.kind ?? 'service'));
          const bad = node.status === 'bad' || node.status === 'down';
          const warn = node.status === 'warn' || node.status === 'degraded';
          const fill = bad ? '#FDECEC' : warn ? '#FEF5E0' : '#FFFFFF';
          const stroke = bad ? '#C62828' : node.highlight ? '#4F46E5' : warn ? '#B45309' : '#CBD5E1';
          const dotColor = bad ? '#C62828' : warn ? '#B45309' : '#0B7A53';
          const statusGlyph = bad ? '✕' : warn ? '▲' : '●';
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
                fill={tierStyle.soft}
                stroke={tierStyle.fg}
                strokeWidth={1.25}
              />
              <text
                x={box.x + 34}
                y={box.y + box.h / 2 + 5}
                fill="#1E293B"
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

      <div className="report-deck-topology-legend">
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

function DeckFigureCanvas({
  fig,
  compact,
  overrideKey,
  hideLegend,
}: {
  fig: ReportFigure;
  compact?: boolean;
  overrideKey?: string;
  hideLegend?: boolean;
}) {
  const { prerenderedCharts } = usePageRenderContext();
  const { block } = fig;
  const chartKey = overrideKey ?? block.key;
  const chartData =
    block.type === 'chart'
      ? stripRedundantAxisUnits((block.data ?? {}) as ChartBlockData, prerenderedCharts?.get(chartKey))
      : undefined;

  return (
    <div className={cx('report-deck-figure-canvas', hideLegend && 'is-legend-hidden')}>
      {block.type === 'chart' && chartData && (
        <ChartBlock
          data={chartData}
          blockKey={chartKey}
          compact={compact}
          hideToolbar
          staticMode
        />
      )}
      {block.type === 'sparkline' && (
        <SparklineBlock data={(block.data ?? {}) as ChartBlockData} compact={compact} />
      )}
      {block.type === 'topology' && (
        <DeckTopologyCanvas data={(block.data ?? {}) as TopologyBlockData} />
      )}
    </div>
  );
}

function DeckWaterfallTable({ data }: { data: WaterfallBlockData }) {
  const { t } = useTranslation('reports');
  const rows = data.rows ?? [];
  if (rows.length === 0) {
    return <p className="report-deck-muted">{t('blocks.missingData')}</p>;
  }
  const isRanges = data.pick === 'ranges';
  const baseStart = isRanges ? Math.min(...rows.map(r => r.start ?? 0)) : 0;
  const totalDuration = isRanges
    ? Math.max(1, Math.max(...rows.map(r => r.end ?? baseStart)) - baseStart)
    : Math.max(1, data.duration_ms ?? Math.max(...rows.map(r => (r.offset_ms ?? 0) + r.duration_ms)));

  return (
    <table className="report-deck-table">
      <thead>
        <tr>
          <th>{t('waterfall.operation')}</th>
          <th className="report-deck-num-col">{t('chart.table.value')}</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((row, idx) => {
          const name = isRanges
            ? row.label || row.service || String(row.id ?? '')
            : [row.service, row.operation || row.label].filter(Boolean).join(' · ');
          const start = isRanges ? (row.start ?? baseStart) - baseStart : Math.max(0, row.offset_ms ?? 0);
          const pctLeft = Math.min(100, Math.max(0, (start / totalDuration) * 100));
          const pctWidth = Math.min(100 - pctLeft, Math.max(2, (row.duration_ms / totalDuration) * 100));
          const isBad = row.status === 'error' || row.status === 'bad';
          return (
            <tr key={`${row.span_id ?? row.id ?? idx}`}>
              <td>
                <div className="report-deck-wf-row">
                  <span className={cx('report-deck-wf-name', isBad && 'text-bad')}>
                    {isBad ? `✕ ${name}` : name}
                  </span>
                  <span className="report-deck-wf-track" aria-hidden>
                    <span
                      className={cx('report-deck-wf-bar', isBad && 'is-bad')}
                      style={{ left: `${pctLeft}%`, width: `${pctWidth}%` }}
                    />
                  </span>
                </div>
              </td>
              <td className="report-deck-num-col">{formatMetricValue(row.duration_ms, 'ms')}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

function timelineNodeTone(kind: string): 'is-bad' | 'is-warn' | 'is-ok' | 'is-accent' {
  switch (kind) {
    case 'first_alert':
    case 'alert':
    case 'alert_fired':
    case 'alert_fired_created':
      return 'is-bad';
    case 'onset':
    case 'root_cause':
    case 'restart':
      return 'is-warn';
    case 'recovery':
    case 'resolved':
    case 'alert_recovered':
      return 'is-ok';
    default:
      return 'is-accent';
  }
}

function DeckTimelineBlock({ data, allowHorizontal, rowLimit = 8 }: { data: TimelineBlockData; allowHorizontal: boolean; rowLimit?: number }) {
  const { t } = useTranslation('reports');
  const { resolveTimelineEvent } = usePageLabels();
  const { timezone } = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveExportTimezone(timezone, siteTz);
  const events = data.events ?? [];
  if (events.length === 0) {
    return <p className="report-deck-muted">{t('blocks.missingData')}</p>;
  }
  if (hasPhaseTimeline(events)) {
    return <PhaseTimeline data={data} variant="deck" maxRows={rowLimit} />;
  }
  const fallback = t('table.values.unknown');
  const resolved = events.map(ev => ({
    at: ev.at,
    kind: ev.kind,
    label: resolveTimelineEvent(ev, fallback),
    ref: ev.ref,
  }));
  const { sameDay, date, rows } = prepareDocTimelineEvents(resolved, effectiveTz);

  if (allowHorizontal && rows.length <= DECK_SLOTS.timeline.horizontalMax) {
    const first = rows[0];
    const last = rows[rows.length - 1];
    const summaryText = sameDay && date
      ? `${date} · ${first.time} – ${last.time} (${effectiveTz})`
      : `${first.time} – ${last.time} (${effectiveTz})`;

    return (
      <div className="report-deck-timeline-h">
        <div className="report-deck-timeline-track">
          <div className="report-deck-timeline-axis" aria-hidden />
          {rows.map((row, idx) => (
            <div key={`${row.at}-${idx}`} className="report-deck-timeline-step">
              <div className="report-deck-timeline-time-h">{row.time}</div>
              <div className={cx('report-deck-timeline-node', timelineNodeTone(row.kind))} aria-hidden />
              <div className="report-deck-timeline-step-label">
                <span>{row.label}</span>
                {row.count > 1 && (
                  <span className="report-deck-timeline-count">
                    {t('doc.timeline.repeatCount', { count: row.count })}
                  </span>
                )}
              </div>
            </div>
          ))}
        </div>
        <div className="report-deck-timeline-bar">{summaryText}</div>
      </div>
    );
  }

  return (
    <div className="report-deck-timeline-wrap">
      {sameDay && date && <div className="report-deck-timeline-date">{date}</div>}
      <table className="report-deck-table">
        <thead>
          <tr>
            <th className="report-deck-time-col">{t('table.columns.at')}</th>
            <th>{t('doc.appendix.colDetail')}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row, idx) => (
            <tr key={`${row.at}-${idx}`}>
              <td className="report-deck-time-col report-deck-mono">{row.time}</td>
              <td>
                <span>{row.label}</span>
                {row.count > 1 && (
                  <span className="report-deck-timeline-count">
                    {t('doc.timeline.repeatCount', { count: row.count })}
                  </span>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function DeckRcaRankingTable({ data }: { data: RankingBlockData }) {
  const { t } = useTranslation('reports');
  const { t: tInv } = useTranslation('investigate', { keyPrefix: 'rca' });
  const items = (data.items ?? []) as RcaCandidateItem[];
  const verdict = rcaVerdictText(data, tInv);
  if (verdict) {
    return <p className="report-deck-muted">{verdict}</p>;
  }
  if (items.length === 0) {
    return <p className="report-deck-muted">{t('blocks.missingData')}</p>;
  }

  return (
    <table className="report-deck-table">
      <thead>
        <tr>
          <th className="report-deck-obj-col">{t('table.columns.object')}</th>
          <th className="report-deck-status-col">{t('table.columns.status')}</th>
          <th>{t('doc.appendix.colDetail')}</th>
        </tr>
      </thead>
      <tbody>
        {items.map((item, idx) => {
          const st = item.status === 'adopted' ? 'adopted' : item.status === 'excluded' ? 'excluded' : 'undecided';
          const dotTone = st === 'adopted' ? 'is-ok' : st === 'excluded' ? 'is-neutral' : 'is-warn';
          return (
            <tr key={item.id ?? idx}>
              <td className="report-deck-obj-col report-deck-mono">{item.object || t('blocks.unknown')}</td>
              <td className="report-deck-status-col">
                <span className="report-deck-status-cell">
                  <span aria-hidden className={cx('report-deck-status-dot', dotTone)} />
                  <span>{t(`ranking.${st}`)}</span>
                </span>
              </td>
              <td>{item.reason || '—'}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

function DeckActionListTable({ data }: { data: ActionListBlockData }) {
  const { t } = useTranslation('reports');
  const items = data.items ?? [];
  if (items.length === 0) {
    return <p className="report-deck-muted">{t('blocks.missingData')}</p>;
  }

  return (
    <div className="report-deck-actions-table-wrap">
      <table className="report-deck-table">
        <thead>
          <tr>
            <th className="report-deck-id-col">{t('deck.actionColIndex')}</th>
            <th className="report-deck-status-col">{t('deck.actionColKind')}</th>
            <th>{t('deck.actionColText')}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((item, idx) => {
            const kind = item.kind === 'read_only' || item.kind === 'approval' ? item.kind : 'manual';
            const dotTone = kind === 'read_only' ? 'is-ok' : kind === 'approval' ? 'is-warn' : 'is-neutral';
            return (
              <tr key={idx}>
                <td className="report-deck-id-col">{idx + 1}</td>
                <td className="report-deck-status-col">
                  <span className="report-deck-status-cell">
                    <span aria-hidden className={cx('report-deck-status-dot', dotTone)} />
                    <span>{t(`actions.kind.${kind}`)}</span>
                  </span>
                </td>
                <td>
                  <div className="report-deck-action-cell-title">{item.title}</div>
                  {item.command && <code className="report-deck-query">{item.command}</code>}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      <p className="report-deck-advisory-note">{t('actions.advisoryNotice')}</p>
    </div>
  );
}

function DeckBlockBody({
  block,
  allowHorizontalTimeline = false,
  rowLimit,
}: {
  block: ResolvedBlock;
  allowHorizontalTimeline?: boolean;
  /** Rows the deck budgeted for a phased timeline, which keeps all events to draw its phase strip. */
  rowLimit?: number;
}) {
  const data = block.data ?? {};

  if (block.type === 'table') {
    return <TableBlock data={data as TableBlockData} blockKey={block.key} />;
  }
  if (block.type === 'comparison') {
    return <ComparisonBlock data={data as ComparisonBlockData} />;
  }
  if (block.type === 'ranking') {
    const rankData = data as RankingBlockData;
    const isRca =
      rankData.verdict !== undefined ||
      (rankData.items ?? []).some(item => 'ranks' in item || 'object' in item);
    return isRca ? <DeckRcaRankingTable data={rankData} /> : <RankingBlock data={rankData} />;
  }
  if (block.type === 'timeline') {
    return <DeckTimelineBlock data={data as TimelineBlockData} allowHorizontal={allowHorizontalTimeline} rowLimit={rowLimit} />;
  }
  if (block.type === 'waterfall') {
    return <DeckWaterfallTable data={data as WaterfallBlockData} />;
  }
  if (block.type === 'checklist') {
    return <ChecklistBlock data={data as ChecklistBlockData} interpolations={block.interpolations} />;
  }
  if (block.type === 'action_list') {
    return <DeckActionListTable data={data as ActionListBlockData} />;
  }
  if (block.type === 'kv') {
    return <KvBlock data={data as KvBlockData} interpolations={block.interpolations} />;
  }
  if (block.type === 'log_excerpt') {
    return <LogExcerptBlock data={data as LogExcerptBlockData} />;
  }
  if (block.type === 'text') {
    return <TextBlock data={data as TextBlockData} refs={block.refs} interpolations={block.interpolations} />;
  }
  if (block.type === 'callout') {
    return (
      <CalloutBlock
        title={block.title}
        data={data as CalloutBlockData}
        refs={block.refs}
        interpolations={block.interpolations}
      />
    );
  }
  if (block.type === 'scorecard') {
    return <ScorecardBlock data={data as ScorecardBlockData} />;
  }
  if (block.type === 'stats') {
    return <StatsBlock data={data as StatsBlockData} variant="strip" />;
  }
  return null;
}

/** One appendix as a table. Columns no row fills (window, query) are left out. */
function DeckAppendixTable({ appendix, items }: { appendix: ReportAppendix; items: ReportAppendix['items'] }) {
  const { t } = useTranslation('reports');
  if (appendix.letter === 'A') {
    const showWindow = items.some(item => Boolean(item.window));
    const showQuery = items.some(item => Boolean(item.query));
    return (
      <table className="report-deck-table report-deck-appendix-table">
        <thead>
          <tr>
            <th className="report-deck-id-col">{t('doc.appendix.colId')}</th>
            <th>{t('doc.appendix.colSource')}</th>
            {showWindow && <th className="report-deck-window-col">{t('doc.appendix.colWindow')}</th>}
            {showQuery && <th>{t('doc.appendix.colQuery')}</th>}
          </tr>
        </thead>
        <tbody>
          {items.map(item => (
            <tr key={item.id}>
              <td className="report-deck-id-col">{item.id}</td>
              <td>
                <span className="report-deck-app-item-title">{item.title}</span>
                {item.body && !item.title.endsWith(item.body) && (
                  <span className="report-deck-app-item-sub">{item.body}</span>
                )}
              </td>
              {showWindow && <td className="report-deck-window-col">{item.window || '—'}</td>}
              {showQuery && (
                <td>
                  {item.query ? (
                    <code className="report-deck-query">{item.query}</code>
                  ) : (
                    <span className="report-deck-muted">—</span>
                  )}
                </td>
              )}
            </tr>
          ))}
        </tbody>
      </table>
    );
  }
  return (
    <table className="report-deck-table report-deck-appendix-table">
      <thead>
        <tr>
          <th className="report-deck-id-col">{t('doc.appendix.colId')}</th>
          <th className="report-deck-status-col">
            {appendix.letter === 'B' ? t('doc.appendix.colStatus') : t('doc.appendix.colItem')}
          </th>
          <th>{appendix.letter === 'B' ? t('doc.appendix.colFinding') : t('doc.appendix.colDetail')}</th>
        </tr>
      </thead>
      <tbody>
        {items.map(item => (
          <tr key={item.id}>
            <td className="report-deck-id-col">{item.id}</td>
            <td className="report-deck-status-col">{item.title}</td>
            <td>{item.body}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/**
 * Renders a Deck as fixed 1280 × 720 pages following report_core coordinates & rhythm.
 */
export function ReportDeckView({ deck }: { deck: Deck }) {
  const { t } = useTranslation('reports');
  const parentCtx = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveExportTimezone(parentCtx.timezone, deck.timezone, siteTz);

  const staticCtx = useMemo(
    () => ({
      ...parentCtx,
      timezone: effectiveTz,
      staticMode: true,
      exportTheme: 'light' as const,
      onInspectRef: undefined,
    }),
    [effectiveTz, parentCtx],
  );

  const totalPages = deck.pages.length;
  const deckHeaderLabel = deck.pages[0]?.kind === 'cover' ? deck.pages[0].cover.kind : 'PICUS';

  return (
    <PageRenderContext.Provider value={staticCtx}>
      <div className="report-deck report-static report-theme-light">
        <style>{DECK_PAGE_CSS}</style>

        {deck.pages.map((page, idx) => {
          const pageNumber = idx + 1;

          if (page.kind === 'cover') {
            const { cover } = page;
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-cover report-deck-slide-dark"
                data-slide-kind="cover"
                data-slide-rhythm={page.rhythm}
                data-slide-number={pageNumber}
              >
                <div className="report-deck-cover-top">
                  <span className="report-deck-brand-name">PICUS</span>
                  <span className="report-deck-cover-status">
                    {`${cover.classification} · ${cover.status}`}
                  </span>
                </div>

                <div className="report-deck-cover-hero">
                  <div className="report-deck-accent-bar" aria-hidden />
                  <h1 className={cx('report-deck-cover-title', cover.title.length > 26 && 'is-compact')}>
                    {cover.title}
                  </h1>
                  <div className="report-deck-cover-subtitle">
                    {cover.kind !== cover.title && <span>{cover.kind}</span>}
                    {cover.object && cover.object !== '—' && (
                      <span className="report-deck-cover-object">
                        {cover.kind !== cover.title ? ` · ${cover.object}` : cover.object}
                      </span>
                    )}
                  </div>
                  {(deck.footer.unconfirmed || deck.footer.notice) && (
                    <div className="report-deck-ai-banner is-dark">
                      {deck.footer.notice || t('doc.cover.aiUnconfirmed')}
                    </div>
                  )}
                </div>

                <dl className="report-deck-cover-meta">
                  <div className="report-deck-cover-meta-item">
                    <dt>{t('doc.cover.reportNo')}</dt>
                    <dd>{`${cover.reportNo} · ${cover.version}`}</dd>
                  </div>
                  {cover.period && (
                    <div className="report-deck-cover-meta-item">
                      <dt>{t('doc.cover.period')}</dt>
                      <dd>{`${cover.period.start}–${cover.period.end}`}</dd>
                    </div>
                  )}
                  <div className="report-deck-cover-meta-item">
                    <dt>{t(cover.timestamp.kind === 'published' ? 'doc.cover.publishedAt' : 'doc.cover.generatedAt')}</dt>
                    <dd>{cover.timestamp.value}</dd>
                  </div>
                  <div className="report-deck-cover-meta-item">
                    {cover.review === 'draft' ? (
                      <>
                        <dt>{t('doc.cover.status')}</dt>
                        <dd>{cover.reviewLabel || t('doc.cover.review.draft')}</dd>
                      </>
                    ) : cover.review === 'confirmed' ? (
                      <>
                        <dt>{t('doc.cover.confirmedBy')}</dt>
                        <dd>
                          {[cover.reviewLabel || t('doc.cover.review.confirmed'), cover.confirmedBy, cover.confirmedAt]
                            .filter(Boolean)
                            .join(' · ')}
                        </dd>
                      </>
                    ) : (
                      <>
                        <dt>{t(cover.confirmedBy ? 'doc.cover.confirmedBy' : 'doc.cover.generatedBy')}</dt>
                        <dd>
                          {cover.confirmedBy
                            ? cover.confirmedAt
                              ? `${cover.confirmedBy} · ${cover.confirmedAt}`
                              : cover.confirmedBy
                            : cover.generatedBy}
                        </dd>
                      </>
                    )}
                  </div>
                </dl>
              </section>
            );
          }

          if (page.kind === 'section') {
            const numDisplay = /^\d+$/.test(page.number.trim())
              ? page.number.trim().padStart(2, '0')
              : page.number;
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-section report-deck-slide-dark"
                data-slide-kind="section"
                data-slide-rhythm={page.rhythm}
                data-slide-number={pageNumber}
              >
                <div className="report-deck-section-num">{numDisplay}</div>
                <div className="report-deck-section-rule" aria-hidden />
                <h2 className="report-deck-section-title">{page.title}</h2>
                {page.description && (
                  <p className="report-deck-section-desc">{page.description}</p>
                )}
              </section>
            );
          }

          if (page.kind === 'closing') {
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-closing report-deck-slide-dark"
                data-slide-kind="closing"
                data-slide-rhythm={page.rhythm}
                data-slide-number={pageNumber}
              >
                <div className="report-deck-closing-hero">
                  <div className="report-deck-accent-bar" aria-hidden />
                  <h2 className={cx('report-deck-closing-title', page.title.length > 44 && 'is-compact')}>
                    {page.title}
                  </h2>
                  {page.nextStep && (
                    <div className="report-deck-closing-next">
                      <span className="report-deck-closing-label">
                        {page.nextStepKind === 'impact' ? t('doc.summary.impact') : t('deck.closingNextSteps')}
                      </span>
                      <span className="report-deck-closing-text">{page.nextStep}</span>
                    </div>
                  )}
                </div>

                <div className="report-deck-closing-footer">
                  <span>{page.meta}</span>
                  {page.notice && <span className="report-deck-closing-notice">{page.notice}</span>}
                </div>
              </section>
            );
          }

          if (page.kind === 'summary') {
            const hasKpis = page.kpis.length > 0;
            const hasLeadChart = Boolean(page.leadFigure);
            return (
              <DeckContentShell
                kind="summary"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={t('doc.summary.title')}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <div className={cx('report-deck-summary-stack', hasKpis && 'has-kpis')}>
                  {hasKpis && (
                    <div
                      className="report-deck-kpi-row"
                      style={{ gridTemplateColumns: `repeat(${Math.min(4, page.kpis.length)}, minmax(0, 1fr))` }}
                    >
                      {page.kpis.map((kpi, kIdx) => (
                        <DeckKpiCard key={kIdx} kpi={kpi} />
                      ))}
                    </div>
                  )}

                  <div className={cx('report-deck-summary-evidence', hasLeadChart && 'has-lead-chart')}>
                    <div className="report-deck-summary-narrative">
                      {page.conclusion && (
                        <div className="report-deck-callout-strip">
                          <h3
                            className={cx(
                              'report-deck-conclusion',
                              page.conclusion.length > 96 ? 'is-long' : page.conclusion.length > 44 && 'is-medium',
                            )}
                          >
                            {page.conclusion}
                          </h3>
                        </div>
                      )}

                      {page.points.length > 0 && (
                        <ul className="report-deck-points">
                          {page.points.map((pt, pIdx) => (
                            <li key={pIdx}>
                              <span>{pt.text}</span>
                              {pt.ref && <sup className="report-deck-ref">{pt.ref}</sup>}
                            </li>
                          ))}
                        </ul>
                      )}

                      <div className="report-deck-summary-rows">
                        <div className="report-deck-summary-row">
                          <span className="report-deck-row-label">{t('doc.summary.impact')}</span>
                          <span className="report-deck-row-val">{page.impact}</span>
                        </div>
                        {!page.hasClosingActions && (
                          <div className="report-deck-summary-row">
                            <span className="report-deck-row-label">{t('doc.summary.recommendations')}</span>
                            <div className="report-deck-row-val">
                              {page.recommendations.length > 0 ? (
                                <ol className="report-deck-recommendations">
                                  {page.recommendations.map((rec, rIdx) => (
                                    <li key={rIdx}>{rec}</li>
                                  ))}
                                </ol>
                              ) : (
                                <span>{t('doc.summary.noActionNeeded')}</span>
                              )}
                            </div>
                          </div>
                        )}
                      </div>
                    </div>

                    {page.leadFigure && (
                      <div className="report-deck-summary-chart">
                        <div className="report-deck-summary-chart-cap">
                          <span className="report-deck-fig-num">
                            {t('doc.figure.prefix', { number: page.leadFigure.number })}
                          </span>
                          <span>{page.leadFigure.caption}</span>
                        </div>
                        <DeckFigureCanvas
                          fig={page.leadFigure}
                          compact
                          overrideKey={`summary-lead:${page.leadFigure.block.key}`}
                          hideLegend
                        />
                        <div className="report-deck-source">{page.leadFigure.source}</div>
                      </div>
                    )}
                  </div>
                </div>
              </DeckContentShell>
            );
          }

          if (page.kind === 'agenda') {
            const isTwoCol = page.items.length > 6;
            const rowsPerCol = isTwoCol ? Math.ceil(page.items.length / 2) : page.items.length;
            return (
              <DeckContentShell
                kind="agenda"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={t('deck.agendaTitle')}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <ol
                  className={cx('report-deck-agenda-list', isTwoCol && 'is-two-col')}
                  style={{ gridTemplateRows: `repeat(${rowsPerCol}, minmax(0, 1fr))` }}
                >
                  {page.items.map(item => (
                    <li key={`${item.number}-${item.page}`} className="report-deck-agenda-item">
                      <span className="report-deck-agenda-num">{item.number}</span>
                      <span className="report-deck-agenda-title">{item.title}</span>
                      <span className="report-deck-agenda-leader" aria-hidden />
                      <span className="report-deck-agenda-page">{`${item.page} / ${totalPages}`}</span>
                    </li>
                  ))}
                </ol>
              </DeckContentShell>
            );
          }

          if (page.kind === 'figure') {
            const single = page.figures[0];
            return (
              <DeckContentShell
                kind="figure"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={page.title}
                sectionTag={page.section}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <div className={cx('report-deck-figure-stage', `is-${page.layout}`)} data-figure-layout={page.layout}>
                  {page.layout === 'pair' ? (
                    page.figures.map(fig => (
                      <figure key={fig.number} className="report-deck-panel report-deck-figure is-pair" data-figure-number={fig.number}>
                        <figcaption className="report-deck-fig-cap">
                          <div className="report-deck-fig-cap-title">
                            <span className="report-deck-fig-num">{t('doc.figure.prefix', { number: fig.number })}</span>
                            {fig.caption.trim() !== page.title.trim() && <span>{fig.caption}</span>}
                          </div>
                          {fig.subcaption && <div className="report-deck-fig-sub">{fig.subcaption}</div>}
                        </figcaption>
                        <DeckFigureCanvas fig={fig} compact />
                        <div className="report-deck-source">{fig.source}</div>
                      </figure>
                    ))
                  ) : single && page.layout === 'split' ? (
                    <>
                      <figure className="report-deck-panel report-deck-figure is-split-main" data-figure-number={single.number}>
                        <div className="report-deck-fig-cap">
                          <div className="report-deck-fig-cap-title">
                            <span className="report-deck-fig-num">{t('doc.figure.prefix', { number: single.number })}</span>
                            {single.caption.trim() !== page.title.trim() && <span>{single.caption}</span>}
                            {single.subcaption && <span className="report-deck-fig-sub-inline">{single.subcaption}</span>}
                          </div>
                        </div>
                        <DeckFigureCanvas fig={single} />
                      </figure>

                      <aside className="report-deck-panel report-deck-notes" aria-label={t('deck.readingNotes')}>
                        <h3 className="report-deck-notes-title">{t('deck.readingNotes')}</h3>
                        <p className="report-deck-insight-lead">{page.notes[0]}</p>
                        {page.notes.length > 1 && (
                          <ul className="report-deck-notes-list">
                            {page.notes.slice(1).map((note, nIdx) => (
                              <li key={nIdx}>{note}</li>
                            ))}
                          </ul>
                        )}
                        <div className="report-deck-source report-deck-insight-source">{single.source}</div>
                      </aside>
                    </>
                  ) : single && page.layout === 'bottom-strip' ? (
                    <>
                      <figure className="report-deck-panel report-deck-figure is-strip-main" data-figure-number={single.number}>
                        <div className="report-deck-fig-cap">
                          <div className="report-deck-fig-cap-title">
                            <span className="report-deck-fig-num">{t('doc.figure.prefix', { number: single.number })}</span>
                            {single.caption.trim() !== page.title.trim() && <span>{single.caption}</span>}
                            {single.subcaption && <span className="report-deck-fig-sub-inline">{single.subcaption}</span>}
                          </div>
                          <div className="report-deck-source">{single.source}</div>
                        </div>
                        <DeckFigureCanvas fig={single} />
                      </figure>

                      <div className="report-deck-bottom-strip">
                        <span className="report-deck-strip-label">{t('deck.readingNotes')}</span>
                        <span className="report-deck-strip-text">{page.notes.join(' · ')}</span>
                      </div>
                    </>
                  ) : single ? (
                    <figure className="report-deck-panel report-deck-figure is-full" data-figure-number={single.number}>
                      <div className="report-deck-fig-cap">
                        <div className="report-deck-fig-cap-title">
                          <span className="report-deck-fig-num">{t('doc.figure.prefix', { number: single.number })}</span>
                          {single.caption.trim() !== page.title.trim() && <span>{single.caption}</span>}
                          {single.subcaption && <span className="report-deck-fig-sub-inline">{single.subcaption}</span>}
                        </div>
                      </div>
                      <DeckFigureCanvas fig={single} />
                      <div className="report-deck-source">{single.source}</div>
                    </figure>
                  ) : null}
                </div>
              </DeckContentShell>
            );
          }

          if (page.kind === 'table') {
            const hasMore = page.totalRows > page.shownRows;
            const tableData = (page.table.block.data ?? {}) as TableBlockData;
            const nowrapCols = page.table.block.type === 'table' ? nowrapTableColumns(tableData.columns, tableData.rows) : '';

            const renderOverflow = (shown: number, total: number, ref?: string) => (
              <span className="report-deck-overflow-note">
                {ref
                  ? t('deck.fullListInAppendix', { shown, total, appendix: ref })
                  : t('deck.fullListInAppendixGeneric', { shown, total })}
              </span>
            );

            const allowHorizontalTimeline = page.table.block.type === 'timeline';

            return (
              <DeckContentShell
                kind="table"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={page.title}
                sectionTag={page.section}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <div
                  className={cx('report-deck-table-stage', `is-${page.layout}`)}
                  data-table-layout={page.layout}
                >
                  <div className={cx('report-deck-panel report-deck-table-main', page.kpis && page.kpis.length > 0 && 'is-hero')}>
                    {page.table.number > 0 && (
                      <div className="report-deck-table-caption">
                        <span className="report-deck-fig-num">{t('doc.table.prefix', { number: page.table.number })}</span>
                        {page.table.caption.trim() !== page.title.trim() && <span>{page.table.caption}</span>}
                      </div>
                    )}

                    {page.kpis && page.kpis.length > 0 ? (
                      <div
                        className="report-deck-kpi-row report-deck-hero-kpis"
                        data-deck-block={page.table.block.type}
                        style={{ gridTemplateColumns: `repeat(${page.kpis.length}, minmax(0, 1fr))` }}
                      >
                        {page.kpis.map((kpi, kIdx) => (
                          <DeckKpiCard key={kIdx} kpi={kpi} />
                        ))}
                      </div>
                    ) : (
                    <div
                      className="report-deck-table-body"
                      data-deck-block={page.table.block.type}
                      style={deckRowRhythm(page.shownRows, page.rowSpace)}
                      data-nowrap-cols={nowrapCols || undefined}
                      data-deck-dense={
                        page.table.block.type === 'text' &&
                        (((page.table.block.data ?? {}) as TextBlockData).body ?? '').length > 700
                          ? ''
                          : undefined
                      }
                      data-deck-statement={
                        page.table.block.type === 'text' &&
                        labelVisualLength(((page.table.block.data ?? {}) as TextBlockData).body ?? '') <= DECK_STATEMENT_MAX
                          ? ''
                          : undefined
                      }
                    >
                      <DeckBlockBody
                        block={page.table.block}
                        allowHorizontalTimeline={allowHorizontalTimeline}
                        rowLimit={page.shownRows}
                      />
                    </div>
                    )}

                    {page.layout !== 'summary' && (hasMore || page.table.source) && (
                      <div className="report-deck-table-meta">
                        {hasMore && renderOverflow(page.shownRows, page.totalRows, page.appendixRef)}
                        {page.table.source && <span className="report-deck-source">{page.table.source}</span>}
                      </div>
                    )}
                  </div>

                  {page.layout === 'summary' && (
                    <aside className="report-deck-panel report-deck-summary-panel" aria-label={t('deck.summaryPanelTitle')}>
                      <h3 className="report-deck-notes-title">{t('deck.summaryPanelTitle')}</h3>
                      {page.summaryNotes && page.summaryNotes.length > 0 && (
                        <>
                          <p className="report-deck-insight-lead">{page.summaryNotes[0]}</p>
                          {page.summaryNotes.length > 1 && (
                            <ul className="report-deck-notes-list">
                              {page.summaryNotes.slice(1).map((note, nIdx) => (
                                <li key={nIdx}>{note}</li>
                              ))}
                            </ul>
                          )}
                        </>
                      )}
                      {(hasMore || page.table.source) && (
                        <div className="report-deck-insight-footer">
                          {hasMore && renderOverflow(page.shownRows, page.totalRows, page.appendixRef)}
                          {page.table.source && <div className="report-deck-source">{page.table.source}</div>}
                        </div>
                      )}
                    </aside>
                  )}
                </div>
              </DeckContentShell>
            );
          }

          if (page.kind === 'board') {
            const rows = Math.max(...page.cells.map(cell => cell.row + cell.rowSpan - 1));
            return (
              <DeckContentShell
                kind="board"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={page.title}
                sectionTag={page.section}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <div
                  className="report-deck-board"
                  style={{ gridTemplateRows: `repeat(${rows}, auto)` }}
                >
                  {page.cells.map(cell => {
                    const number = cell.figure?.number ?? cell.table?.number ?? 0;
                    const prefix = cell.figure ? 'doc.figure.prefix' : 'doc.table.prefix';
                    const source = cell.figure?.source ?? cell.table?.source ?? cell.source;
                    return (
                      <section
                        key={cell.block.key}
                        className="report-deck-panel report-deck-board-cell"
                        data-deck-block={cell.block.type}
                        style={{
                          gridColumn: `${cell.col} / span ${cell.span}`,
                          gridRow: `${cell.row} / span ${cell.rowSpan}`,
                        }}
                      >
                        {(number > 0 || cell.title) && (
                          <div className="report-deck-table-caption">
                            {number > 0 && <span className="report-deck-fig-num">{t(prefix, { number })}</span>}
                            {cell.title && <span>{cell.title}</span>}
                          </div>
                        )}
                        {cell.figure ? (
                          <DeckFigureCanvas fig={cell.figure} compact />
                        ) : (
                          <div className="report-deck-table-body" data-deck-block={cell.block.type}>
                            <DeckBlockBody block={cell.block} />
                          </div>
                        )}
                        {source && <div className="report-deck-source">{source}</div>}
                      </section>
                    );
                  })}
                </div>
              </DeckContentShell>
            );
          }

          if (page.kind === 'log') {
            const sectionLabel = page.part && page.part.total > 1
              ? `${page.section} · ${page.part.index} / ${page.part.total}`
              : page.section;
            return (
              <DeckContentShell
                kind="log"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={page.title}
                sectionTag={sectionLabel}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <div className="report-deck-log-panel">
                  <div
                    className="report-deck-log-body"
                    data-deck-block="log_excerpt"
                    style={deckRowRhythm((((page.block.data ?? {}) as LogExcerptBlockData).lines ?? []).length)}
                  >
                    <LogExcerptBlock data={(page.block.data ?? {}) as LogExcerptBlockData} />
                  </div>
                  {page.source && <div className="report-deck-source">{page.source}</div>}
                </div>
              </DeckContentShell>
            );
          }

          if (page.kind === 'actions') {
            return (
              <DeckContentShell
                kind="actions"
                rhythm={page.rhythm}
                pageNumber={pageNumber}
                totalPages={totalPages}
                title={page.title}
                leftMeta={deckHeaderLabel}
                footer={deck.footer}
              >
                <div className="report-deck-panel report-deck-actions-panel">
                  <table className="report-deck-table report-deck-actions-table">
                    <thead>
                      <tr>
                        <th className="report-deck-id-col">{t('deck.actionColIndex')}</th>
                        <th>{t('deck.actionColText')}</th>
                        <th className="report-deck-status-col">{t('deck.actionColKind')}</th>
                        <th className="report-deck-owner-col">{t('deck.actionColOwner')}</th>
                        <th className="report-deck-due-col">{t('deck.actionColDue')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {page.items.map((rec, aIdx) => (
                        <tr key={aIdx}>
                          <td className="report-deck-id-col">{aIdx + 1}</td>
                          <td className="report-deck-action-cell-title">{rec.text}</td>
                          <td className="report-deck-status-col">
                            <span className="report-deck-status-cell">
                              <span aria-hidden className={cx('report-deck-status-dot', riskToneClass(rec.risk))} />
                              <span>{t(`doc.summary.risk.${rec.risk}`)}</span>
                            </span>
                          </td>
                          <td className="report-deck-owner-col">{rec.owner || '—'}</td>
                          <td className="report-deck-due-col report-deck-mono">{rec.due || '—'}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </DeckContentShell>
            );
          }

          // Appendix slide
          const sameAppPages = deck.pages.filter(
            (p): p is Extract<DeckPage, { kind: 'appendix' }> =>
              p.kind === 'appendix' &&
              p.appendix.letter === page.appendix.letter &&
              p.appendix.title === page.appendix.title,
          );
          const partIndex = sameAppPages.indexOf(page) + 1;
          const totalParts = sameAppPages.length;

          return (
            <DeckContentShell
              kind="appendix"
              rhythm={page.rhythm}
              pageNumber={pageNumber}
              totalPages={totalPages}
              title={
                <>
                  <span className="report-deck-appendix-prefix">
                    {t('doc.appendix.prefix', { letter: page.appendix.letter })}
                  </span>
                  <span>{page.appendix.title}</span>
                </>
              }
              sectionTag={totalParts > 1 ? `${partIndex} / ${totalParts}` : undefined}
              leftMeta={deckHeaderLabel}
              footer={deck.footer}
            >
              <div className="report-deck-appendix-body">
                {page.appendix.letter === 'A' && page.items.some(item => item.query) && page.items.some(item => !item.query) && (
                  <p className="report-deck-appendix-note">{t('doc.appendix.noQueryNote')}</p>
                )}
                <DeckAppendixTable appendix={page.appendix} items={page.items} />
                {(page.more ?? []).map(part => (
                  <section key={part.appendix.letter} className="report-deck-appendix-part">
                    <h3 className="report-deck-appendix-part-title">
                      <span className="report-deck-appendix-prefix">
                        {t('doc.appendix.prefix', { letter: part.appendix.letter })}
                      </span>
                      <span>{part.appendix.title}</span>
                    </h3>
                    <DeckAppendixTable appendix={part.appendix} items={part.items} />
                  </section>
                ))}
              </div>
            </DeckContentShell>
          );
        })}
      </div>
    </PageRenderContext.Provider>
  );
}
