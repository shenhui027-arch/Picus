import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { cx } from '../../ui/cx';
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
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import {
  ChartBlock,
  LogExcerptBlock,
  RankingBlock,
  SparklineBlock,
} from './blocks/VisualBlocks';
import { TopologyBlock } from './blocks/TopologyBlock';
import { PhaseTimeline } from './blocks/PhaseTimeline';
import {
  FrozenCompareCardBlock,
  FrozenVisualCanvasBlock,
  FrozenWhatIfBlock,
} from './blocks/FrozenGenuiBlocks';
import { hasPhaseTimeline } from './blocks/phaseModel';
import { formatMetricValue, formatUnitLabel, resolveExportTimezone } from './format';
import { nowrapTableColumns, usePageLabels } from './labels';
import { A4_LAYOUT, REPORT_PALETTE } from './layoutTokens';
import {
  prepareDocTimelineEvents,
  reportConfirmation,
  type ReportDoc,
  type ReportFigure,
  type ReportSection,
  type ReportSectionItem,
  type ReportTable,
} from './reportDoc';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  KvBlockData,
  LogExcerptBlockData,
  RankingBlockData,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  WaterfallBlockData,
} from './types';

function escapeCssString(raw: string): string {
  return raw
    .replaceAll('\\', '\\\\')
    .replaceAll('"', '\\"')
    .replace(/[\r\n\f]/g, ' ')
    .replaceAll('<', '\\3c ');
}

function buildDynamicPageCss(doc: ReportDoc, isEn: boolean, isTraditional = false): string {
  const shortTitle = escapeCssString(doc.meta.header.split(' · ')[0] || doc.cover.title);
  const headerRight = escapeCssString(`${doc.cover.classification} · ${doc.cover.status}`);
  const footerLeft = escapeCssString(`Picus · ${doc.cover.reportNo} · ${doc.cover.version}`);
  // Labelled time only; the AI notice already sits on the cover.
  const footerMid = escapeCssString(doc.meta.footer.split(' · ')[3] ?? doc.cover.timestamp.value);
  const pageExpr = isEn
    ? '"Page " counter(page) " / " counter(pages)'
    : isTraditional
      ? '"第 " counter(page) " / " counter(pages) " 頁"'
      : '"第 " counter(page) " / " counter(pages) " 页"';

  return `
@page {
  size: A4 portrait;
  margin: ${A4_LAYOUT.marginTopMm}mm ${A4_LAYOUT.marginXMm}mm ${A4_LAYOUT.marginBottomMm}mm ${A4_LAYOUT.marginXMm}mm;
  background: #ffffff;
  color-scheme: light;
  @top-left {
    content: "${shortTitle}";
    font-family: var(--font-sans);
    font-size: ${A4_LAYOUT.runningPt}pt;
    color: ${REPORT_PALETTE.dim};
    border-bottom: 0.5pt solid ${REPORT_PALETTE.line};
    padding-bottom: 4pt;
    margin-bottom: 6pt;
    vertical-align: bottom;
  }
  @top-center {
    content: "";
    border-bottom: 0.5pt solid ${REPORT_PALETTE.line};
    padding-bottom: 4pt;
    margin-bottom: 6pt;
    vertical-align: bottom;
  }
  @top-right {
    content: "${headerRight}";
    font-family: var(--font-sans);
    font-size: ${A4_LAYOUT.runningPt}pt;
    color: ${REPORT_PALETTE.dim};
    border-bottom: 0.5pt solid ${REPORT_PALETTE.line};
    padding-bottom: 4pt;
    margin-bottom: 6pt;
    vertical-align: bottom;
  }
  @bottom-left {
    content: "${footerLeft}";
    font-family: var(--font-sans);
    font-size: ${A4_LAYOUT.runningPt}pt;
    color: ${REPORT_PALETTE.dim};
    border-top: 0.5pt solid ${REPORT_PALETTE.line};
    padding-top: 4pt;
    vertical-align: top;
  }
  @bottom-center {
    content: "${footerMid}";
    font-family: var(--font-sans);
    font-size: ${A4_LAYOUT.runningPt}pt;
    color: ${REPORT_PALETTE.dim};
    border-top: 0.5pt solid ${REPORT_PALETTE.line};
    padding-top: 4pt;
    vertical-align: top;
  }
  @bottom-right {
    content: ${pageExpr};
    font-family: var(--font-sans);
    font-size: ${A4_LAYOUT.runningPt}pt;
    color: ${REPORT_PALETTE.dim};
    border-top: 0.5pt solid ${REPORT_PALETTE.line};
    padding-top: 4pt;
    vertical-align: top;
  }
}

@page :first {
  margin: ${A4_LAYOUT.coverMarginTopMm}mm ${A4_LAYOUT.marginXMm}mm ${A4_LAYOUT.marginBottomMm}mm ${A4_LAYOUT.marginXMm}mm;
  background: #ffffff;
  color-scheme: light;
  @top-left { content: none; border: none; }
  @top-center { content: none; border: none; }
  @top-right { content: none; border: none; }
}

@page cover {
  margin: ${A4_LAYOUT.coverMarginTopMm}mm ${A4_LAYOUT.marginXMm}mm ${A4_LAYOUT.marginBottomMm}mm ${A4_LAYOUT.marginXMm}mm;
  background: #ffffff;
  color-scheme: light;
  @top-left { content: none; border: none; }
  @top-center { content: none; border: none; }
  @top-right { content: none; border: none; }
}
`;
}

function StaticWaterfallList({ data }: { data: WaterfallBlockData }) {
  const { t } = useTranslation('reports');
  const rows = data.rows ?? [];
  if (rows.length === 0) {
    return <p className="report-doc-muted">{t('blocks.missingData')}</p>;
  }
  const isRanges = data.pick === 'ranges';
  const baseStart = isRanges ? Math.min(...rows.map(r => r.start ?? 0)) : 0;
  const totalDuration = isRanges
    ? Math.max(1, Math.max(...rows.map(r => r.end ?? baseStart)) - baseStart)
    : Math.max(1, data.duration_ms ?? Math.max(...rows.map(r => (r.offset_ms ?? 0) + r.duration_ms)));

  return (
    <table className="report-doc-appendix-table">
      <thead>
        <tr>
          <th>{t('waterfall.operation')}</th>
          <th className="report-doc-num-col">{t('chart.table.value')}</th>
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
                <div className="report-doc-wf-row">
                  <span className={cx('report-doc-wf-name', isBad && 'text-bad')}>{name}</span>
                  <span className="report-doc-wf-track" aria-hidden>
                    <span
                      className={cx('report-doc-wf-bar', isBad && 'is-bad')}
                      style={{ left: `${pctLeft}%`, width: `${pctWidth}%` }}
                    />
                  </span>
                </div>
              </td>
              <td className="report-doc-num-col">{formatMetricValue(row.duration_ms, 'ms')}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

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

function DocumentFigure({ fig, isPair }: { fig: ReportFigure; isPair?: boolean }) {
  const { t } = useTranslation('reports');
  const { prerenderedCharts } = usePageRenderContext();
  const { block } = fig;
  const chartData =
    block.type === 'chart'
      ? stripRedundantAxisUnits((block.data ?? {}) as ChartBlockData, prerenderedCharts?.get(block.key))
      : undefined;

  return (
    <figure id={`fig-${fig.number}`} className={cx('report-doc-figure', isPair && 'is-half')} data-figure-number={fig.number}>
      <figcaption className="report-doc-figure-caption">
        <div className="report-doc-caption-title">
          <span className="report-doc-caption-num">{t('doc.figure.prefix', { number: fig.number })}</span>
          <span>{fig.caption}</span>
        </div>
        {fig.subcaption && <div className="report-doc-caption-sub">{fig.subcaption}</div>}
      </figcaption>

      <div className="report-doc-figure-canvas">
        {fig.svg && <div className="report-ssr-chart report-frozen-figure" role="img" aria-label={fig.caption} dangerouslySetInnerHTML={{ __html: fig.svg.svg }} />}
        {block.type === 'chart' && chartData && (
          <ChartBlock
            data={chartData}
            blockKey={block.key}
            compact={isPair}
            hideToolbar
            staticMode
          />
        )}
        {block.type === 'sparkline' && (
          <SparklineBlock data={(block.data ?? {}) as ChartBlockData} compact={isPair} />
        )}
        {block.type === 'topology' && (
          <TopologyBlock data={(block.data ?? {}) as TopologyBlockData} />
        )}
      </div>

      <div className="report-doc-source-line">{fig.source}</div>
    </figure>
  );
}

function DocumentTable({ tbl }: { tbl: ReportTable }) {
  const { t } = useTranslation('reports');
  const { block } = tbl;
  const nowrapCols =
    block.type === 'table'
      ? nowrapTableColumns(((block.data ?? {}) as TableBlockData).columns, ((block.data ?? {}) as TableBlockData).rows)
      : '';

  return (
    <div className="report-doc-table-wrap" data-table-number={tbl.number} data-block-type={block.type}>
      <div className="report-doc-table-caption">
        <span className="report-doc-caption-num">{t('doc.table.prefix', { number: tbl.number })}</span>
        <span>{tbl.caption}</span>
      </div>
      <div className="report-doc-table-body" data-nowrap-cols={nowrapCols || undefined}>
        {block.type === 'table' && (
          <TableBlock data={(block.data ?? {}) as TableBlockData} blockKey={block.key} truncated={block.truncated} />
        )}
        {block.type === 'comparison' && (
          <ComparisonBlock data={(block.data ?? {}) as ComparisonBlockData} />
        )}
        {block.type === 'ranking' && (
          <RankingBlock data={(block.data ?? {}) as RankingBlockData} />
        )}
      </div>
      {tbl.source && <div className="report-doc-source-line">{tbl.source}</div>}
    </div>
  );
}

function timelineDotTone(kind: string): string {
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
    case 'investigation_started':
    case 'investigation_finished':
      return 'is-accent';
    default:
      return 'is-info';
  }
}

function DocumentTimeline({ data }: { data: TimelineBlockData }) {
  const { t } = useTranslation('reports');
  const { resolveTimelineEvent } = usePageLabels();
  const { timezone } = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveExportTimezone(timezone, siteTz);
  const events = data.events ?? [];
  if (events.length === 0) {
    return <p className="report-doc-muted">{t('blocks.missingData')}</p>;
  }
  if (hasPhaseTimeline(events)) {
    return <PhaseTimeline data={data} variant="document" />;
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
    <div className="report-doc-timeline-wrap">
      {sameDay && date && (
        <div className="report-doc-timeline-date report-doc-tabular">{date}</div>
      )}
      <ol className="report-doc-timeline">
        {rows.map((row, idx) => (
          <li key={`${row.at}-${idx}`} className="report-doc-timeline-item">
            <span aria-hidden className={cx('report-doc-timeline-dot', timelineDotTone(row.kind))} />
            <time
              dateTime={row.iso}
              className={cx('report-doc-timeline-time', !sameDay && 'is-cross-day')}
            >
              {row.time}
            </time>
            <span className="report-doc-timeline-label">
              <span>{row.label}</span>
              {row.count > 1 && (
                <span className="report-doc-timeline-count">
                  {t('doc.timeline.repeatCount', { count: row.count })}
                </span>
              )}
            </span>
          </li>
        ))}
      </ol>
      {(data.omitted ?? 0) > 0 && (
        <p className="report-doc-muted">{t('timeline.omitted', { count: data.omitted })}</p>
      )}
    </div>
  );
}

function DocumentBlock({ block }: { block: ResolvedBlock }) {
  const data = block.data ?? {};
  return (
    <div className="report-doc-block" data-block-type={block.type} data-block-key={block.key}>
      {block.title && block.type !== 'callout' && (
        <h3 className="report-doc-block-title">{block.title}</h3>
      )}
      {block.type === 'timeline' && <DocumentTimeline data={data as TimelineBlockData} />}
      {block.type === 'kv' && <KvBlock data={data as KvBlockData} interpolations={block.interpolations} />}
      {block.type === 'checklist' && <ChecklistBlock refutation={block.key === 'verification'} data={data as ChecklistBlockData} interpolations={block.interpolations} />}
      {block.type === 'text' && <TextBlock data={data as TextBlockData} refs={block.refs} interpolations={block.interpolations} />}
      {block.type === 'action_list' && <ActionListBlock data={data as ActionListBlockData} interpolations={block.interpolations} />}
      {block.type === 'scorecard' && <ScorecardBlock data={data as ScorecardBlockData} />}
      {block.type === 'waterfall' && <StaticWaterfallList data={data as WaterfallBlockData} />}
      {block.type === 'log_excerpt' && <LogExcerptBlock data={data as LogExcerptBlockData} truncated={block.truncated} />}
      {block.type === 'callout' && <CalloutBlock title={block.title} data={data as CalloutBlockData} refs={block.refs} interpolations={block.interpolations} />}
      {block.type === 'stats' && <StatsBlock data={data as StatsBlockData} variant="strip" />}
      {block.type === 'ranking' && <RankingBlock data={data as RankingBlockData} />}
      {block.type === 'visual_canvas' && <FrozenVisualCanvasBlock block={block} staticMode />}
      {block.type === 'compare_card' && <FrozenCompareCardBlock block={block} />}
      {block.type === 'what_if' && <FrozenWhatIfBlock block={block} />}
    </div>
  );
}

/** Keys of half-width figures that actually share an A4 row; a lone half figure renders full width. */
export function a4PairedFigureKeys(doc: ReportDoc): Set<string> {
  const keys = new Set<string>();
  for (const section of doc.sections) {
    if (section.items && section.items.length > 0) {
      for (const node of groupSectionItems(section.items)) {
        if (node.kind === 'figurePair') node.figures.forEach(fig => keys.add(fig.block.key));
      }
    } else {
      for (const group of groupSectionFigures(section.figures)) {
        if (group.length === 2) group.forEach(fig => keys.add(fig.block.key));
      }
    }
  }
  return keys;
}

function groupSectionFigures(figures: ReportFigure[]): ReportFigure[][] {
  const groups: ReportFigure[][] = [];
  for (let i = 0; i < figures.length; i += 1) {
    const cur = figures[i];
    const next = figures[i + 1];
    if (cur.block.width === 'half' && next && next.block.width === 'half') {
      groups.push([cur, next]);
      i += 1;
    } else {
      groups.push([cur]);
    }
  }
  return groups;
}

type SectionRenderNode =
  | { kind: 'figurePair'; figures: [ReportFigure, ReportFigure] }
  | { kind: 'figure'; figure: ReportFigure }
  | { kind: 'table'; table: ReportTable }
  | { kind: 'block'; block: ResolvedBlock };

function groupSectionItems(items: ReportSectionItem[]): SectionRenderNode[] {
  const nodes: SectionRenderNode[] = [];
  for (let i = 0; i < items.length; i += 1) {
    const cur = items[i];
    const next = items[i + 1];
    if (
      cur.kind === 'figure' &&
      next?.kind === 'figure' &&
      cur.figure.block.width === 'half' &&
      next.figure.block.width === 'half'
    ) {
      nodes.push({ kind: 'figurePair', figures: [cur.figure, next.figure] });
      i += 1;
    } else if (cur.kind === 'figure') {
      nodes.push({ kind: 'figure', figure: cur.figure });
    } else if (cur.kind === 'table') {
      nodes.push({ kind: 'table', table: cur.table });
    } else {
      nodes.push({ kind: 'block', block: cur.block });
    }
  }
  return nodes;
}

function DocumentSection({ section }: { section: ReportSection }) {
  const orderedNodes = section.items && section.items.length > 0 ? groupSectionItems(section.items) : null;
  const figGroups = orderedNodes ? null : groupSectionFigures(section.figures);
  return (
    <section id={`sec-${section.number}`} className="report-doc-section" data-section-number={section.number}>
      <h2 className="report-doc-section-title">
        <span className="report-doc-section-num">{section.number}</span>
        <span>{section.title}</span>
      </h2>

      {section.lead.length > 0 && (
        <div className="report-doc-lead">
          {section.lead.map((line, idx) => (
            <p key={idx}>{line}</p>
          ))}
        </div>
      )}

      {orderedNodes ? (
        orderedNodes.map((node, idx) => {
          if (node.kind === 'figurePair') {
            return (
              <div key={`pair-${idx}`} className="report-doc-figure-pair">
                <DocumentFigure fig={node.figures[0]} isPair />
                <DocumentFigure fig={node.figures[1]} isPair />
              </div>
            );
          }
          if (node.kind === 'figure') {
            return <DocumentFigure key={`fig-${node.figure.number}`} fig={node.figure} />;
          }
          if (node.kind === 'table') {
            return <DocumentTable key={`tbl-${node.table.number}`} tbl={node.table} />;
          }
          return <DocumentBlock key={node.block.key} block={node.block} />;
        })
      ) : (
        <>
          {figGroups!.map((pair, idx) =>
            pair.length === 2 ? (
              <div key={`pair-${idx}`} className="report-doc-figure-pair">
                <DocumentFigure fig={pair[0]} isPair />
                <DocumentFigure fig={pair[1]} isPair />
              </div>
            ) : (
              <DocumentFigure key={`fig-${pair[0].number}`} fig={pair[0]} />
            ),
          )}

          {section.tables.map(tbl => (
            <DocumentTable key={`tbl-${tbl.number}`} tbl={tbl} />
          ))}

          {section.blocks.map(block => (
            <DocumentBlock key={block.key} block={block} />
          ))}
        </>
      )}
    </section>
  );
}

export const kpiToneClass: Record<'ok' | 'warn' | 'bad' | 'neutral', string> = {
  ok: 'text-ok',
  warn: 'text-warn',
  bad: 'text-bad',
  neutral: 'text-fg',
};

/**
 * The A4 document rendering of a ReportDoc (docs/设计/报告体系重设计.md §6 A4): named cover page,
 * summary, numbered sections with figure and table captions and sources, appendices; running
 * header, footer and "第 X / Y 页" through CSS page margin boxes (print.css), a fixed-position
 * fallback without page numbers on older engines. Used by print, PDF and offline HTML.
 */
export function ReportDocumentView({ doc }: { doc: ReportDoc }) {
  const { t, i18n } = useTranslation('reports');
  const parentCtx = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveExportTimezone(doc.meta.timezone, parentCtx.timezone, siteTz);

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

  const lang = i18n.resolvedLanguage || i18n.language || '';
  const isEn =
    /^en\b/i.test(lang) ||
    !/[\u4e00-\u9fff]/.test(`${doc.cover.kind} ${doc.meta.footer}`);
  const isTraditional = !isEn && /^zh-(?:tw|hk|mo|hant)\b/i.test(lang);

  const pageCss = useMemo(() => buildDynamicPageCss(doc, isEn, isTraditional), [doc, isEn, isTraditional]);

  const isLongDoc =
    doc.sections.length + doc.meta.figures.length + doc.meta.tables.length > 8;
  // Prefer an evidence finding over its source metadata. Never link to a filtered-out row.
  const refTargets = new Map<string, string>();
  for (const app of doc.appendices) {
    app.items.forEach((item, index) => {
      for (const ref of item.refs ?? []) refTargets.set(ref, `#ref-${app.letter}-${index + 1}`);
    });
  }
  const confirmation = reportConfirmation(doc.cover);
  const noticeText = doc.meta.footerNotice || (doc.meta.aiUnconfirmed ? t('doc.cover.aiUnconfirmed') : '');
  const showAiBanner = Boolean(noticeText);
  const showConclusionInSummary =
    Boolean(doc.summary.conclusion) &&
    (doc.summary.conclusion.trim() !== doc.cover.title.trim() ||
      (doc.summary.points.length === 0 && doc.summary.kpis.length === 0));

  return (
    <PageRenderContext.Provider value={staticCtx}>
      <article className="report-doc report-static report-theme-light">
        <style>{pageCss}</style>

        {/* Fixed-position running header/footer fallback for engines without CSS page margin boxes */}
        <header className="report-doc-running-header" aria-hidden="true">
          <span>{doc.meta.header.split(' · ')[0] || doc.cover.title}</span>
          <span>{`${doc.cover.classification} · ${doc.cover.status}`}</span>
        </header>
        <footer className="report-doc-running-footer">{doc.meta.footer}</footer>

        <div className={cx('report-doc-first-page', isLongDoc && 'report-doc-cover-break')}>
          <header className="report-doc-cover">
            <div className="report-doc-cover-bar">
              <div className="report-doc-brand">
                <span className="report-doc-brand-stripe" aria-hidden />
                <span className="report-doc-brand-name">PICUS</span>
              </div>
              <div className="report-doc-cover-badges">
                <span>{`${doc.cover.classification} · ${doc.cover.status}`}</span>
              </div>
            </div>

            {doc.cover.kind !== doc.cover.title && <div className="report-doc-kind">{doc.cover.kind}</div>}
            <h1 className="report-doc-title">{doc.cover.fullTitle || doc.cover.title}</h1>

            {showAiBanner && (
              <div className="report-doc-ai-notice">{noticeText}</div>
            )}

            <dl className="report-doc-meta-grid">
              <div className="report-doc-meta-item">
                <dt>{t('doc.cover.object')}</dt>
                <dd className="report-doc-mono">{doc.cover.object}</dd>
              </div>
              {doc.cover.period && (
                <div className="report-doc-meta-item">
                  <dt>{t('doc.cover.period')}</dt>
                  <dd className="report-doc-tabular">
                    {`${doc.cover.period.start}–${doc.cover.period.end}`}
                  </dd>
                </div>
              )}
              <div className="report-doc-meta-item">
                <dt>{t('doc.cover.reportNo')}</dt>
                <dd className="report-doc-tabular">{`${doc.cover.reportNo} · ${doc.cover.version}`}</dd>
              </div>
              <div className="report-doc-meta-item">
                <dt>{t(doc.cover.timestamp.kind === 'published' ? 'doc.cover.publishedAt' : 'doc.cover.generatedAt')}</dt>
                <dd className="report-doc-tabular">{doc.cover.timestamp.value}</dd>
              </div>
              <div className="report-doc-meta-item">
                <dt>{t('doc.cover.generatedBy')}</dt>
                <dd>{doc.cover.generatedBy}</dd>
              </div>
              {doc.cover.review === 'draft' ? (
                <div className="report-doc-meta-item">
                  <dt>{t('doc.cover.status')}</dt>
                  <dd>{doc.cover.reviewLabel || t('doc.cover.review.draft')}</dd>
                </div>
              ) : confirmation ? (
                <div className="report-doc-meta-item">
                  <dt>{t('doc.cover.confirmedBy')}</dt>
                  <dd>{confirmation}</dd>
                </div>
              ) : null}
            </dl>
          </header>

          <section className="report-doc-summary" aria-label={t('doc.summary.title')}>
            <h2 className="report-doc-summary-heading">{t('doc.summary.title')}</h2>

            {showConclusionInSummary && (
              <p className="report-doc-conclusion">{doc.summary.conclusion}</p>
            )}

            {doc.summary.points.length > 0 && (
              <ul className="report-doc-points">
                {doc.summary.points.map((pt, idx) => (
                  <li key={idx}>
                    <span>{pt.text}</span>
                    {pt.refs?.map(ref => {
                      const href = pt.figureNumber ? `#fig-${pt.figureNumber}` : refTargets.get(ref);
                      return (
                        <sup key={ref} className="report-doc-ref">
                          {href ? <a href={href}>{ref}</a> : ref}
                        </sup>
                      );
                    })}
                  </li>
                ))}
              </ul>
            )}

            <div className="report-doc-summary-rows">
              <div className="report-doc-summary-row">
                <span className="report-doc-row-label">{t('doc.summary.impact')}</span>
                <span className="report-doc-row-val">{doc.summary.impact}</span>
              </div>

              {doc.summary.evidenceReview && (
                <div className="report-doc-summary-row">
                  <span className="report-doc-row-label">{t('detail.evidenceReview')}</span>
                  <span className="report-doc-row-val report-doc-tabular">{doc.summary.evidenceReview}</span>
                </div>
              )}

              {doc.summary.openGap && (
                <div className="report-doc-summary-row">
                  <span className="report-doc-row-label">{t('detail.openGaps')}</span>
                  <span className="report-doc-row-val">{doc.summary.openGap}</span>
                </div>
              )}

              <div className="report-doc-summary-row">
                <span className="report-doc-row-label">{t('doc.summary.recommendations')}</span>
                <div className="report-doc-row-val">
                  {doc.summary.recommendations.length > 0 ? (
                    <ol className="report-doc-recommendations">
                      {doc.summary.recommendations.map((rec, idx) => (
                        <li key={idx}>
                          <span>{rec.text}</span>
                          <span className="report-doc-risk-tag">
                            {t(`doc.summary.risk.${rec.risk}`)}
                          </span>
                          {(rec.owner || rec.due) && (
                            <span className="report-doc-rec-meta">
                              {[rec.owner, rec.due].filter(Boolean).join(' · ')}
                            </span>
                          )}
                        </li>
                      ))}
                    </ol>
                  ) : (
                    <span>{t('doc.summary.noRecommendations')}</span>
                  )}
                </div>
              </div>
            </div>

            {doc.summary.kpis.length > 0 && (
              <div
                className="report-doc-kpis"
                style={{ gridTemplateColumns: `repeat(${Math.min(4, doc.summary.kpis.length)}, minmax(0, 1fr))` }}
              >
                {doc.summary.kpis.map((kpi, idx) => (
                  <div key={idx} className="report-doc-kpi">
                    <div className="report-doc-kpi-label">{kpi.label}</div>
                    <div className={cx('report-doc-kpi-value', kpiToneClass[kpi.tone])}>
                      {kpi.value}
                    </div>
                    <div className="report-doc-kpi-compare">{kpi.compare}</div>
                  </div>
                ))}
              </div>
            )}

            {doc.sections.length >= 3 && (
              <nav className="report-doc-toc" aria-label={t('doc.summary.toc')}>
                <span className="report-doc-toc-label">{t('doc.summary.toc')}</span>
                <ol className="report-doc-toc-list">
                  {doc.sections.map(sec => (
                    <li key={sec.number}>
                      <a href={`#sec-${sec.number}`}>
                        <span className="report-doc-toc-num">{sec.number}</span>
                        <span>{sec.title}</span>
                      </a>
                    </li>
                  ))}
                </ol>
              </nav>
            )}
          </section>
        </div>

        <div className="report-doc-body">
          {doc.sections.map(sec => (
            <DocumentSection key={sec.number} section={sec} />
          ))}
        </div>

        {doc.appendices.length > 0 && (
          <div className="report-doc-appendices">
            {doc.appendices.map(app => (
              <section
                key={app.letter}
                className="report-doc-appendix"
                data-appendix={app.letter}
              >
                <h2 className="report-doc-appendix-title">
                  <span className="report-doc-section-num">
                    {t('doc.appendix.prefix', { letter: app.letter })}
                  </span>
                  <span>{app.title}</span>
                </h2>

                {app.letter === 'A' ? (
                  <>
                    <p className="report-doc-appendix-note">{t('export.queryOmitted')}</p>
                    <table className="report-doc-appendix-table">
                      <thead>
                        <tr>
                          <th className="report-doc-id-col">{t('doc.appendix.colId')}</th>
                          <th>{t('doc.appendix.colSource')}</th>
                          <th className="report-doc-window-col">{t('doc.appendix.colWindow')}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {app.items.map((item, index) => (
                          <tr key={item.id} id={`ref-A-${index + 1}`}>
                            <td className="report-doc-id-col report-doc-tabular">{item.id}</td>
                            <td>
                              <div className="report-doc-app-item-title">{item.title}</div>
                              <div className="report-doc-app-item-sub">{item.body}</div>
                            </td>
                            <td className="report-doc-window-col report-doc-tabular">{item.window || '—'}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </>
                ) : (
                  <table className="report-doc-appendix-table">
                    <thead>
                      <tr>
                        <th className="report-doc-id-col">{t('doc.appendix.colId')}</th>
                        <th className="report-doc-status-col">
                          {app.letter === 'B' ? t('doc.appendix.colStatus') : t('doc.appendix.colItem')}
                        </th>
                        <th>{app.letter === 'B' ? t('doc.appendix.colFinding') : t('doc.appendix.colDetail')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {app.items.map((item, index) => (
                        <tr key={index} id={`ref-${app.letter}-${index + 1}`}>
                          <td className="report-doc-id-col report-doc-tabular">{item.id}</td>
                          <td className="report-doc-status-col">{item.title}</td>
                          <td>{item.body}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </section>
            ))}
          </div>
        )}
      </article>
    </PageRenderContext.Provider>
  );
}
