import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { cx } from '../../ui/cx';
import { rcaVerdictText } from '../investigate/rcaVerdict';
import {
  ActionListBlock,
  CalloutBlock,
  ChecklistBlock,
  ComparisonBlock,
  KvBlock,
  ScorecardBlock,
  StatsBlock,
  TableBlock,
  TextBlock,
} from './blocks/CoreBlocks';
import { PageRenderContext, usePageRenderContext } from './blocks/RichText';
import { labelVisualLength } from './blocks/chart/buildOption';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { ChartBlock, RankingBlock, SparklineBlock, TopologyBlock, LogExcerptBlock } from './blocks/VisualBlocks';
import { PhaseTimeline } from './blocks/PhaseTimeline';
import { hasPhaseTimeline } from './blocks/phaseModel';
import { kpiToneClass } from './ReportDocumentView';
import { formatMetricValue, formatUnitLabel } from './format';
import { usePageLabels } from './labels';
import { DECK_HEIGHT, DECK_WIDTH, type Deck, type DeckPage } from './reportDeck';
import { prepareDocTimelineEvents, resolveExportTimezone, type ReportAppendix, type ReportFigure } from './reportDoc';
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
  WaterfallBlockData,
} from './types';

const DECK_PAGE_CSS = `
@page {
  size: ${DECK_WIDTH}px ${DECK_HEIGHT}px;
  margin: 0;
  background: #ffffff;
  color-scheme: light;
}
`;

const DECK_NOWRAP_COLS = new Set([
  'at',
  'finished_at',
  'due',
  'kind',
  'type',
  'status',
  'previous_status',
  'change',
  'owner',
  'object',
  'severity',
  'level',
  'postmortem',
]);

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
        {tagText && (
          <span className="report-deck-ai-tag">{tagText}</span>
        )}
      </div>
      <div className="report-deck-footer-right">
        <span className="report-deck-page-meta">{`${reportNo} · ${pageNumber} / ${totalPages}`}</span>
      </div>
    </footer>
  );
}

function DeckFigureCanvas({ fig, compact }: { fig: ReportFigure; compact?: boolean }) {
  const { prerenderedCharts } = usePageRenderContext();
  const { block } = fig;
  const chartData =
    block.type === 'chart'
      ? stripRedundantAxisUnits((block.data ?? {}) as ChartBlockData, prerenderedCharts?.get(block.key))
      : undefined;

  return (
    <div className="report-deck-figure-canvas">
      {block.type === 'chart' && chartData && (
        <ChartBlock
          data={chartData}
          blockKey={block.key}
          compact={compact}
          hideToolbar
          staticMode
        />
      )}
      {block.type === 'sparkline' && (
        <SparklineBlock data={(block.data ?? {}) as ChartBlockData} compact={compact} />
      )}
      {block.type === 'topology' && (
        <TopologyBlock data={(block.data ?? {}) as TopologyBlockData} />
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
                  <span className={cx('report-deck-wf-name', isBad && 'text-bad')}>{name}</span>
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

function DeckTimelineTable({ data }: { data: TimelineBlockData }) {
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
    return <PhaseTimeline data={data} variant="deck" maxRows={8} />;
  }
  const fallback = t('table.values.unknown');
  const resolved = events.map(ev => ({
    at: ev.at,
    kind: ev.kind,
    label: resolveTimelineEvent(ev, fallback),
    ref: ev.ref,
  }));
  const { sameDay, date, rows } = prepareDocTimelineEvents(resolved, effectiveTz);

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
              <td className="report-deck-time-col">{row.time}</td>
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

function DeckBlockBody({ block }: { block: ResolvedBlock }) {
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
    return <DeckTimelineTable data={data as TimelineBlockData} />;
  }
  if (block.type === 'waterfall') {
    return <DeckWaterfallTable data={data as WaterfallBlockData} />;
  }
  if (block.type === 'checklist') {
    return <ChecklistBlock data={data as ChecklistBlockData} interpolations={block.interpolations} />;
  }
  if (block.type === 'action_list') {
    return <ActionListBlock data={data as ActionListBlockData} interpolations={block.interpolations} />;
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
 * Renders a Deck as fixed 1280 × 720 pages (§6.3 wireframes): print/PDF one page per sheet, and
 * the same markup in the offline HTML. Charts render through the existing chart blocks with the
 * slide-16x9 chart theme; no buttons or relative times.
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
                className="report-deck-slide report-deck-slide-cover"
                data-slide-kind="cover"
                data-slide-number={pageNumber}
              >
                <div className="report-deck-cover-top">
                  <div className="report-deck-brand">
                    <span className="report-deck-brand-stripe" aria-hidden />
                    <span className="report-deck-brand-name">PICUS</span>
                  </div>
                  <span className="report-deck-cover-status">
                    {`${cover.classification} · ${cover.status}`}
                  </span>
                </div>

                <div className="report-deck-cover-hero">
                  <div className="report-deck-cover-accent" aria-hidden />
                  <div className="report-deck-cover-main">
                    <div className="report-deck-cover-kind">{cover.kind}</div>
                    <h1 className="report-deck-cover-title">{cover.title}</h1>
                    {cover.object && cover.object !== '—' && (
                      <div className="report-deck-cover-object">{cover.object}</div>
                    )}
                    {(deck.footer.unconfirmed || deck.footer.notice) && (
                      <div className="report-deck-ai-banner">
                        {deck.footer.notice || t('doc.cover.aiUnconfirmed')}
                      </div>
                    )}
                  </div>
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

          if (page.kind === 'summary') {
            const hasKpis = page.kpis.length > 0;
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-summary"
                data-slide-kind="summary"
                data-slide-number={pageNumber}
              >
                <header className="report-deck-header">
                  <span className="report-deck-eyebrow">{t('doc.summary.title')}</span>
                </header>

                <div className={cx('report-deck-summary-grid', hasKpis && 'has-kpis')}>
                  <div className="report-deck-summary-narrative">
                    <h2
                      className={cx(
                        'report-deck-conclusion',
                        page.conclusion.length > 96 ? 'is-long' : page.conclusion.length > 44 && 'is-medium',
                      )}
                    >
                      {page.conclusion}
                    </h2>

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

                  {hasKpis && (
                    <div className={cx('report-deck-kpi-grid', page.kpis.length <= 2 && 'is-single-col')}>
                      {page.kpis.map((kpi, kIdx) => {
                        const visLen = labelVisualLength(kpi.value);
                        return (
                          <div key={kIdx} className="report-deck-kpi">
                            <div className="report-deck-kpi-label">{kpi.label}</div>
                            <div
                              className={cx(
                                'report-deck-kpi-value',
                                kpiToneClass[kpi.tone],
                                visLen > 13 ? 'is-xlong' : visLen > 9 && 'is-long',
                              )}
                            >
                              {kpi.value}
                            </div>
                            <div className="report-deck-kpi-compare">{kpi.compare}</div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>

                <DeckFooter
                  reportNo={deck.footer.reportNo}
                  unconfirmed={deck.footer.unconfirmed}
                  notice={deck.footer.notice}
                  pageNumber={pageNumber}
                  totalPages={totalPages}
                />
              </section>
            );
          }

          if (page.kind === 'agenda') {
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-agenda"
                data-slide-kind="agenda"
                data-slide-number={pageNumber}
              >
                <header className="report-deck-header">
                  <h2 className="report-deck-title">{t('deck.agendaTitle')}</h2>
                </header>

                <div className="report-deck-body">
                  <ol
                    className={cx('report-deck-agenda-list', page.items.length > 6 && 'is-two-col')}
                    style={{ gridTemplateRows: `repeat(${page.items.length > 6 ? Math.ceil(page.items.length / 2) : page.items.length}, auto)` }}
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
                </div>

                <DeckFooter
                  reportNo={deck.footer.reportNo}
                  unconfirmed={deck.footer.unconfirmed}
                  notice={deck.footer.notice}
                  pageNumber={pageNumber}
                  totalPages={totalPages}
                />
              </section>
            );
          }

          if (page.kind === 'figure') {
            const isPair = page.figures.length === 2;
            const single = page.figures[0];
            const hasNotes = !isPair && page.notes.length > 0;

            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-figure"
                data-slide-kind="figure"
                data-slide-number={pageNumber}
              >
                <header className="report-deck-header">
                  <h2 className="report-deck-title">{page.title}</h2>
                  <span className="report-deck-section-tag">{page.section}</span>
                </header>

                <div className="report-deck-body report-deck-figure-grid">
                  {isPair ? (
                    page.figures.map(fig => (
                      <figure key={fig.number} className="report-deck-figure is-pair" data-figure-number={fig.number}>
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
                  ) : single ? (
                    <>
                      <figure
                        className={cx('report-deck-figure', hasNotes ? 'is-main' : 'is-full')}
                        data-figure-number={single.number}
                      >
                        <div className="report-deck-fig-cap">
                          <div className="report-deck-fig-cap-title">
                            <span className="report-deck-fig-num">{t('doc.figure.prefix', { number: single.number })}</span>
                            {single.caption.trim() !== page.title.trim() && <span>{single.caption}</span>}
                            {single.subcaption && (
                              <span className="report-deck-fig-sub-inline">{single.subcaption}</span>
                            )}
                          </div>
                        </div>
                        <DeckFigureCanvas fig={single} />
                        <div className="report-deck-source">{single.source}</div>
                      </figure>

                      {hasNotes && (
                        <aside className="report-deck-notes" aria-label={t('deck.readingNotes')}>
                          <h3 className="report-deck-notes-title">{t('deck.readingNotes')}</h3>
                          <ul className="report-deck-notes-list">
                            {page.notes.map((note, nIdx) => (
                              <li key={nIdx}>{note}</li>
                            ))}
                          </ul>
                        </aside>
                      )}
                    </>
                  ) : null}
                </div>

                <DeckFooter
                  reportNo={deck.footer.reportNo}
                  unconfirmed={deck.footer.unconfirmed}
                  notice={deck.footer.notice}
                  pageNumber={pageNumber}
                  totalPages={totalPages}
                />
              </section>
            );
          }

          if (page.kind === 'table') {
            const hasMore = page.totalRows > page.shownRows;
            const nowrapCols =
              page.table.block.type === 'table'
                ? ((page.table.block.data ?? {}) as TableBlockData).columns
                    ?.map((col, cIdx) => (DECK_NOWRAP_COLS.has(col.key) ? String(cIdx + 1) : ''))
                    .filter(Boolean)
                    .join(' ')
                : '';
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-table"
                data-slide-kind="table"
                data-slide-number={pageNumber}
              >
                <header className="report-deck-header">
                  <h2 className="report-deck-title">{page.title}</h2>
                  <span className="report-deck-section-tag">{page.section}</span>
                </header>

                <div className={cx('report-deck-body report-deck-table-wrap', page.aside && 'has-aside')}>
                  {page.aside && (
                    <aside className="report-deck-aside" data-deck-block={page.aside.block.type}>
                      {page.aside.title && page.aside.title !== page.title && (
                        <h3 className="report-deck-notes-title">{page.aside.title}</h3>
                      )}
                      <DeckBlockBody block={page.aside.block} />
                    </aside>
                  )}
                  {page.table.number > 0 && (
                    <div className="report-deck-table-caption">
                      <span className="report-deck-fig-num">{t('doc.table.prefix', { number: page.table.number })}</span>
                      {page.table.caption.trim() !== page.title.trim() && <span>{page.table.caption}</span>}
                    </div>
                  )}

                  <div
                    className="report-deck-table-body"
                    data-deck-block={page.table.block.type}
                    data-nowrap-cols={nowrapCols || undefined}
                    data-deck-dense={
                      page.table.block.type === 'text' &&
                      (((page.table.block.data ?? {}) as TextBlockData).body ?? '').length > 700
                        ? ''
                        : undefined
                    }
                  >
                    <DeckBlockBody block={page.table.block} />
                  </div>

                  {(hasMore || page.table.source) && (
                    <div className="report-deck-table-meta">
                      {hasMore && (
                        <span className="report-deck-overflow-note">
                          {page.appendixRef
                            ? t('deck.fullListInAppendix', {
                                shown: page.shownRows,
                                total: page.totalRows,
                                appendix: page.appendixRef,
                              })
                            : t('deck.fullListInAppendixGeneric', {
                                shown: page.shownRows,
                                total: page.totalRows,
                              })}
                        </span>
                      )}
                      {page.table.source && (
                        <span className="report-deck-source">{page.table.source}</span>
                      )}
                    </div>
                  )}
                </div>

                <DeckFooter
                  reportNo={deck.footer.reportNo}
                  unconfirmed={deck.footer.unconfirmed}
                  notice={deck.footer.notice}
                  pageNumber={pageNumber}
                  totalPages={totalPages}
                />
              </section>
            );
          }

          if (page.kind === 'actions') {
            return (
              <section
                key={`slide-${pageNumber}`}
                className="report-deck-slide report-deck-slide-actions"
                data-slide-kind="actions"
                data-slide-number={pageNumber}
              >
                <header className="report-deck-header">
                  <h2 className="report-deck-title">{page.title}</h2>
                </header>

                <div className="report-deck-body">
                  <ol className="report-deck-actions-list">
                    {page.items.map((rec, aIdx) => (
                      <li key={aIdx} className="report-deck-action-item">
                        <span className="report-deck-action-num">{aIdx + 1}</span>
                        <div className="report-deck-action-content">
                          <div className="report-deck-action-text">{rec.text}</div>
                          <div className="report-deck-action-meta">
                            <span className="report-deck-risk-tag">{t(`doc.summary.risk.${rec.risk}`)}</span>
                            {(rec.owner || rec.due) && (
                              <span>{[rec.owner, rec.due].filter(Boolean).join(' · ')}</span>
                            )}
                          </div>
                        </div>
                      </li>
                    ))}
                  </ol>
                </div>

                <DeckFooter
                  reportNo={deck.footer.reportNo}
                  unconfirmed={deck.footer.unconfirmed}
                  notice={deck.footer.notice}
                  pageNumber={pageNumber}
                  totalPages={totalPages}
                />
              </section>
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
            <section
              key={`slide-${pageNumber}`}
              className="report-deck-slide report-deck-slide-appendix"
              data-slide-kind="appendix"
              data-slide-number={pageNumber}
            >
              <header className="report-deck-header">
                <h2 className="report-deck-title">
                  <span className="report-deck-appendix-prefix">
                    {t('doc.appendix.prefix', { letter: page.appendix.letter })}
                  </span>
                  <span>{page.appendix.title}</span>
                </h2>
                {totalParts > 1 && (
                  <span className="report-deck-section-tag">{`${partIndex} / ${totalParts}`}</span>
                )}
              </header>

              <div className="report-deck-body report-deck-appendix-body">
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

              <DeckFooter
                reportNo={deck.footer.reportNo}
                unconfirmed={deck.footer.unconfirmed}
                notice={deck.footer.notice}
                pageNumber={pageNumber}
                totalPages={totalPages}
              />
            </section>
          );
        })}
      </div>
    </PageRenderContext.Provider>
  );
}
