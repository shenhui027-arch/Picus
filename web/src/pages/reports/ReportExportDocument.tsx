import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { Badge, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { SeriesMetricCard, StatsBlock, isSeriesRollupItems } from './blocks/CoreBlocks';
import { localizeSnapshotBlocks, PageBlockCard } from './blocks/PageView';
import { InterpolatedText, PageRenderContext, usePageRenderContext, type RefSourceMeta } from './blocks/RichText';
import { SparklineBlock, TopologyBlock } from './blocks/VisualBlocks';
import { PreviewChartSvg } from './blocks/chart/PreviewChartSvg';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { formatMetricValue } from './format';
import { cleanReportConclusion, usePageLabels } from './labels';
import { coverPreviewKey, paginateSlides } from './paginateSlides';
import { buildReportDoc } from './reportDoc';
import { ReportDocumentView } from './ReportDocumentView';
import type { ChartBlockData, EvidenceBlockData, PageSnapshot, ResolvedBlock, StatsBlockData, TopologyBlockData, VersionExport } from './types';

function exportStatusTone(status: string): Tone {
  switch (status) {
    case 'confirmed':
    case 'done':
    case 'passed':
    case 'ok':
      return 'ok';
    case 'awaiting_review':
    case 'inconclusive':
    case 'partial':
    case 'warn':
      return 'warn';
    case 'failed':
    case 'bad':
      return 'bad';
    default:
      return 'neutral';
  }
}

export function inferReportTemplateKey(snapshot: PageSnapshot): string {
  const keys = new Set((snapshot.blocks ?? []).map(b => b.key));
  if (keys.has('disposal') || keys.has('lessons') || keys.has('root_cause')) return 'incident-postmortem';
  if (keys.has('candidates') || keys.has('verification') || snapshot.header.verdict !== undefined) {
    return 'rca-investigation';
  }
  if (keys.has('error_groups') || (keys.has('error_rate') && keys.has('trace'))) return 'service-error-spike';
  if (keys.has('quantiles') || keys.has('distribution')) return 'latency-degradation';
  if (keys.has('signals')) return 'error-latency-dual-axis';
  if (keys.has('comparison') && keys.has('p99')) return 'post-release-verify';
  if (keys.has('comparison')) return 'before-after';
  if (keys.has('memory') && keys.has('identity')) return 'pod-oom-restart';
  if (keys.has('levels') && keys.has('patterns')) return 'log-surge-analysis';
  if (keys.has('incidents') && keys.has('waterline')) return 'daily-health-brief';
  if (keys.has('score') && keys.has('checks')) return 'scheduled-inspection';
  if (keys.has('hosts') && keys.has('forecast')) return 'capacity-forecast';
  if (keys.has('waterline') && keys.has('trend')) return 'capacity-waterline';
  if (keys.has('progress') && keys.has('findings')) return 'security-posture';
  if (keys.has('workloads') && keys.has('nodes')) return 'k8s-cluster-audit';
  if (keys.has('instance') && keys.has('connections')) return 'middleware-health';
  if (keys.has('expiry') && keys.has('dependencies')) return 'cert-and-dep-expiry';
  if (keys.has('trend') && (snapshot.blocks?.length ?? 0) <= 2) return 'trend-comparison';
  if (keys.has('ranking') && (snapshot.blocks?.length ?? 0) <= 2) return 'top-n-ranking';
  if (keys.has('heatmap') && (snapshot.blocks?.length ?? 0) <= 2) return 'distribution-heatmap';
  return 'general-analysis';
}

const slideSpanClass: Record<number, string> = {
  12: 'col-span-12',
  8: 'col-span-8',
  6: 'col-span-6',
  4: 'col-span-4',
};

const coverStripeTone: Record<string, string> = {
  ok: 'border-l-ok bg-ok-soft/40 border-ok-line',
  warn: 'border-l-warn bg-warn-soft/50 border-warn/35',
  bad: 'border-l-bad bg-bad-soft/50 border-bad-line',
  info: 'border-l-accent-fg bg-panel-2/60 border-line',
};

const coverSlideTopTone: Record<string, string> = {
  ok: 'ppt-cover-tone-ok',
  warn: 'ppt-cover-tone-warn',
  bad: 'ppt-cover-tone-bad',
  info: 'ppt-cover-tone-info',
};

const coverPointDot: Record<string, string> = {
  ok: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
  info: 'bg-accent-fg',
};

function SlideCoverPreview({ block }: { block: ResolvedBlock }) {
  const { prerenderedCharts } = usePageRenderContext();
  if (block.type === 'chart') {
    const pre = prerenderedCharts?.get(coverPreviewKey(block.key));
    const chartData = (block.data ?? {}) as ChartBlockData;
    if (pre) {
      const isTimeSeries = pre.kind === 'line' || pre.kind === 'area';
      return (
        <div className="flex min-h-0 flex-1 flex-col justify-between gap-2">
          <div
            className="ppt-cover-svg flex min-h-0 flex-1 items-center justify-center"
            dangerouslySetInnerHTML={{ __html: pre.svg }}
          />
          {isTimeSeries && pre.visuals.length > 0 && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-panel-2/80 pt-2 text-[11px]">
              {pre.visuals.slice(0, 3).map(vis => (
                <span key={vis.name} className="inline-flex min-w-0 items-center gap-1.5">
                  <span
                    aria-hidden
                    className="inline-block h-0.5 w-3 shrink-0 rounded-full"
                    style={{
                      backgroundColor: vis.dash === 'solid' ? vis.color : 'transparent',
                      borderTop: vis.dash !== 'solid' ? `2px ${vis.dash} ${vis.color}` : undefined,
                    }}
                  />
                  <span className="max-w-[140px] truncate text-muted">{vis.name}</span>
                  {vis.lastValue !== null && (
                    <span className="font-mono font-semibold tabular-nums text-fg">
                      {formatMetricValue(vis.lastValue, vis.unit)}
                    </span>
                  )}
                </span>
              ))}
            </div>
          )}
        </div>
      );
    }
    return <PreviewChartSvg data={chartData} compact staticMode />;
  }
  if (block.type === 'sparkline') {
    return <SparklineBlock data={(block.data ?? {}) as ChartBlockData} compact />;
  }
  if (block.type === 'topology') {
    return <TopologyBlock data={(block.data ?? {}) as TopologyBlockData} />;
  }
  return null;
}

function SlideKpiStrip({ blocks, compact = false }: { blocks: ResolvedBlock[]; compact?: boolean }) {
  const { t } = useTranslation('reports');
  if (blocks.length === 0) return null;

  if (blocks.length === 1 && blocks[0].type === 'stats') {
    const data = (blocks[0].data ?? {}) as StatsBlockData;
    return <StatsBlock data={data} compact={compact} variant="strip" />;
  }

  if (blocks.length >= 2 && blocks.every(b => b.type === 'stats')) {
    const colsClass =
      blocks.length === 2
        ? 'grid-cols-2'
        : blocks.length === 3
          ? 'grid-cols-3'
          : 'grid-cols-4';
    return (
      <div className={cx('grid items-stretch gap-3.5', colsClass)}>
        {blocks.map(block => {
          const data = (block.data ?? {}) as StatsBlockData;
          const items = data.items ?? [];
          const title = block.title || t('blocks.defaultTitle.stats');
          if (isSeriesRollupItems(items)) {
            return <SeriesMetricCard key={block.key} title={title} items={items} compact={compact} />;
          }
          return <PageBlockCard key={block.key} block={block} compact={compact} staticMode spanCols={12} />;
        })}
      </div>
    );
  }

  return (
    <div className="grid grid-cols-12 items-stretch gap-4">
      {blocks.map(block => (
        <PageBlockCard key={block.key} block={block} compact={compact} staticMode spanCols={12} />
      ))}
    </div>
  );
}

export function ReportExportDocument({
  data,
  layout = 'document',
  theme = 'light',
  templateKey,
  prerenderedCharts,
  slideScale,
}: {
  data: VersionExport;
  layout?: 'slides' | 'document';
  theme?: 'light' | 'dark';
  templateKey?: string;
  prerenderedCharts?: Map<string, PrerenderedChart>;
  slideScale?: number;
}) {
  const { t, i18n } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();

  const headerTitle =
    resolveLabel(data.snapshot.header.title_key, data.snapshot.header.title) ||
    t('detail.loadingTitle', { id: data.id });

  const exportedAtText = formatDateTime(data.exported_at, data.timezone, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });

  const sourceSummary = useMemo(() => {
    const labelOf = (kind: string) =>
      t(`evidence.tools.${kind}`, { defaultValue: t('table.values.unknown') });
    const names = [...new Set((data.snapshot.sources ?? []).map(s => labelOf(s.kind)).filter(Boolean))];
    if (names.length === 0) return '';
    if (names.length <= 3) return names.join(' · ');
    return `${names.slice(0, 3).join(' · ')} +${names.length - 3}`;
  }, [data.snapshot.sources, t]);

  const localizedBlocks = useMemo(
    () => localizeSnapshotBlocks(data.snapshot.blocks ?? [], data.snapshot.warnings, resolveLabel, t),
    [data.snapshot.blocks, data.snapshot.warnings, resolveLabel, t],
  );

  const renderContextValue = useMemo(() => {
    const sources = new Map<string, RefSourceMeta>();
    for (const src of data.snapshot.sources ?? []) {
      sources.set(src.ref, { kind: src.kind });
    }
    for (const block of localizedBlocks) {
      if (block.type === 'evidence') {
        const ev = (block.data ?? {}) as EvidenceBlockData;
        for (const row of ev.rows ?? []) {
          const meta: RefSourceMeta = { kind: row.tool, evidence: row };
          sources.set(row.ref, meta);
          for (const ref of row.refs ?? []) {
            if (!sources.has(ref)) sources.set(ref, meta);
          }
        }
      }
    }
    return {
      sources,
      timezone: data.timezone,
      staticMode: true,
      exportTheme: layout === 'document' ? ('light' as const) : theme,
      prerenderedCharts,
    };
  }, [data.snapshot.sources, data.timezone, layout, localizedBlocks, prerenderedCharts, theme]);

  const slides = useMemo(() => {
    if (layout !== 'slides') return [];
    return paginateSlides(data.snapshot, localizedBlocks, {
      title: headerTitle,
      titleFallback: t('detail.loadingTitle', { id: data.id }),
      appendixTitle: t('export.appendixTitle'),
      partLabel: (part, total) => t('export.partOfTotal', { part, total }),
      cleanText: raw => cleanReportConclusion(raw, data.snapshot.warnings),
      resolveLabel,
      defaultBlockTitle: block =>
        block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type }),
    });
  }, [data.id, data.snapshot, headerTitle, layout, localizedBlocks, resolveLabel, t]);

  const reportDoc = useMemo(() => {
    if (layout !== 'document') return null;
    const resolvedTpl = templateKey || inferReportTemplateKey(data.snapshot);
    const existingReportNo = (data.snapshot.header as { report_no?: string }).report_no;
    const prefix = resolvedTpl === 'incident-postmortem' || resolvedTpl === 'rca-investigation' ? 'INC' : 'RPT';
    const enrichedSnapshot: PageSnapshot = {
      ...data.snapshot,
      timezone: data.timezone || data.snapshot.timezone,
      header: {
        ...data.snapshot.header,
        ...(existingReportNo ? {} : data.id > 0 ? { report_no: `${prefix}-${data.id}` } : {}),
        status: data.status,
        object: data.object,
        version: data.version,
        generated_at: data.exported_at,
      } as PageSnapshot['header'],
    };
    const lang = data.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
    const tz = data.timezone || data.snapshot.timezone || 'UTC';
    return buildReportDoc(enrichedSnapshot, resolvedTpl, lang, tz);
  }, [data, i18n.language, i18n.resolvedLanguage, layout, templateKey]);

  const themeClass = theme === 'dark' ? 'report-theme-dark' : 'report-theme-light';
  const footerLeftParts = ['Picus', data.object || headerTitle, `v${data.version}`, `${exportedAtText} (${data.timezone})`];
  const footerLeft = footerLeftParts.filter(Boolean).join(' · ');

  if (layout === 'slides') {
    const scale = slideScale ?? 1;
    return (
      <PageRenderContext.Provider value={renderContextValue}>
        <div className={cx('ppt-deck report-static', themeClass)}>
          {slides.map(slide => {
            const slideEl = (
              <section
                key={slide.id}
                data-slide-kind={slide.kind}
                className={cx(
                  'ppt-slide shadow-xl shadow-black/15',
                  slide.kind === 'cover' && 'ppt-slide-cover',
                  slide.kind === 'cover' && (coverSlideTopTone[slide.cover?.tone ?? 'info'] ?? 'ppt-cover-tone-info'),
                )}
              >
                <header className="ppt-slide-header">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-[11px] font-bold tracking-wider text-accent-fg">
                        PICUS
                      </span>
                      {slide.kind === 'cover' && data.status && (
                        <Badge tone={exportStatusTone(data.status)}>
                          {t(`table.values.${data.status}`, {
                            defaultValue: t(`doc.statuses.${data.status}`, { defaultValue: t('table.values.unknown') }),
                          })}
                        </Badge>
                      )}
                      {data.object && (
                        <span className="rounded border border-line bg-panel-2 px-2 py-0.5 font-mono text-[11px] font-medium text-muted">
                          {data.object}
                        </span>
                      )}
                    </div>
                    {slide.kind === 'cover' ? (
                      <span className="font-mono text-[11px] text-dim">{`v${data.version} · ${exportedAtText}`}</span>
                    ) : slide.subtitle ? (
                      <span className="font-mono text-xs text-dim">{slide.subtitle}</span>
                    ) : null}
                  </div>
                  <h1
                    className={cx(
                      'm-0 break-words font-bold tracking-tight text-fg',
                      slide.kind === 'cover'
                        ? 'line-clamp-2 text-[26px] leading-[34px]'
                        : 'text-[20px] leading-[28px]',
                    )}
                  >
                    {slide.title}
                  </h1>
                </header>

                <div className="ppt-slide-body">
                  {slide.kind === 'cover' && slide.cover && (() => {
                    const cover = slide.cover;
                    const hasNarrative = Boolean(
                      cover.summary || cover.points.length > 0 || cover.badges.length > 0,
                    );
                    const hasKpis = slide.blocks.length > 0;
                    const preview = cover.previewBlock;
                    const pointCount = cover.points.length;
                    const summaryTextClass = preview
                      ? pointCount === 0
                        ? 'text-[18px] leading-[27px]'
                        : pointCount <= 2
                          ? 'text-[16px] leading-[24px]'
                          : 'text-[15px] leading-[22px]'
                      : pointCount === 0
                        ? 'text-[19px] leading-[29px]'
                        : 'text-[17px] leading-[26px]';
                    const previewTitle = preview
                      ? preview.title || t(`blocks.defaultTitle.${preview.type}`, { defaultValue: preview.type })
                      : '';

                    const narrativeCard = hasNarrative ? (
                      <div
                        className={cx(
                          'flex min-h-0 flex-col justify-between gap-3 rounded-xl border border-l-[4px]',
                          preview
                            ? cx('px-5 py-4', hasKpis ? 'col-span-7' : 'col-span-6')
                            : 'px-6 py-5',
                          coverStripeTone[cover.tone] ?? coverStripeTone.info,
                        )}
                      >
                        <div className="flex flex-col gap-2.5">
                          <span className="text-[11px] font-semibold uppercase tracking-wider text-dim">
                            {t('export.coverSummary')}
                          </span>
                          {cover.summary && (
                            <p className={cx('m-0 break-words font-medium text-fg', summaryTextClass)}>
                              <InterpolatedText
                                text={cover.summary}
                                interpolations={
                                  cover.summaryKey || cover.rawSummary !== cover.summary
                                    ? undefined
                                    : cover.interpolations
                                }
                                at="header.summary"
                              />
                            </p>
                          )}
                          {cover.points.length > 0 && (
                            <ul
                              className={cx(
                                'm-0 flex list-none flex-col gap-1.5 p-0 text-muted',
                                preview && hasKpis ? 'text-[13.5px] leading-[21px]' : 'text-[14px] leading-[22px]',
                              )}
                            >
                              {cover.points.slice(0, 4).map((pt, idx) => (
                                <li key={idx} className="flex items-start gap-2.5 break-words">
                                  <span
                                    aria-hidden
                                    className={cx(
                                      'mt-2 size-2 shrink-0 rounded-full',
                                      coverPointDot[cover.tone] ?? coverPointDot.info,
                                    )}
                                  />
                                  <span className="min-w-0 flex-1">
                                    <InterpolatedText
                                      text={pt.clean}
                                      interpolations={
                                        pt.clean === pt.raw ? cover.interpolations : undefined
                                      }
                                      at={`header.points[${idx}]`}
                                    />
                                  </span>
                                </li>
                              ))}
                            </ul>
                          )}
                        </div>
                        {cover.badges.length > 0 && (
                          <div className="flex flex-wrap items-center gap-2 pt-1">
                            {cover.badges.map((badge, idx) => (
                              <span
                                key={`${badge.ref}-${badge.pick}-${idx}`}
                                className="inline-flex items-center gap-1.5 rounded-md border border-line bg-panel px-2.5 py-1 text-xs"
                              >
                                <span className="text-dim">
                                  {resolveLabel(badge.label_key, badge.label) || badge.pick}
                                </span>
                                <span className="font-mono font-semibold tabular-nums text-fg">
                                  {badge.state === 'missing'
                                    ? '—'
                                    : formatMetricValue(badge.value, badge.unit)}
                                </span>
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                    ) : null;

                    if (preview) {
                      return (
                        <div className="flex min-h-0 flex-1 flex-col justify-between gap-4">
                          <div className="grid min-h-0 flex-1 grid-cols-12 items-stretch gap-5">
                            {narrativeCard}
                            <div
                              className={cx(
                                'flex min-h-0 flex-col overflow-hidden rounded-xl border border-line bg-panel',
                                !hasNarrative ? 'col-span-12' : hasKpis ? 'col-span-5' : 'col-span-6',
                              )}
                            >
                              <div className="flex items-center justify-between gap-2 border-b border-panel-2 px-4 py-2.5">
                                <h2 className="m-0 min-w-0 truncate text-[13px] font-semibold text-fg">
                                  {previewTitle}
                                </h2>
                                <span className="shrink-0 rounded border border-line bg-panel-2 px-1.5 py-0.5 font-mono text-[10px] font-medium text-dim">
                                  {t('export.coverVisualTag')}
                                </span>
                              </div>
                              <div className="flex min-h-0 flex-1 flex-col p-3.5">
                                <SlideCoverPreview block={preview} />
                              </div>
                            </div>
                          </div>
                          {hasKpis && (
                            <div className="shrink-0">
                              <SlideKpiStrip blocks={slide.blocks} compact />
                            </div>
                          )}
                        </div>
                      );
                    }

                    return (
                      <div className="flex min-h-0 flex-1 flex-col justify-center gap-6">
                        {narrativeCard}
                        {hasKpis && <SlideKpiStrip blocks={slide.blocks} />}
                      </div>
                    );
                  })()}

                  {slide.kind !== 'cover' && (
                    <div className="grid min-h-0 flex-1 grid-cols-12 items-stretch gap-5">
                      {slide.blocks.map((block, idx) => {
                        const span = slide.spans[idx] ?? 12;
                        return (
                          <div
                            key={block.key}
                            className={cx('min-w-0', slideSpanClass[span] ?? 'col-span-12')}
                          >
                            <PageBlockCard block={block} staticMode spanCols={12} />
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>

                <footer className="ppt-slide-footer">
                  <span className="truncate">
                    {sourceSummary ? `${footerLeft} · ${t('export.sourcePrefix')}: ${sourceSummary}` : footerLeft}
                  </span>
                  <span className="shrink-0 font-semibold text-fg">
                    {`${slide.pageNumber} / ${slide.totalPages}`}
                  </span>
                </footer>
              </section>
            );

            if (scale >= 0.999) return slideEl;
            return (
              <div
                key={slide.id}
                className="ppt-slide-stage overflow-hidden"
                style={{ width: Math.round(1280 * scale), height: Math.round(720 * scale) }}
              >
                <div
                  className="ppt-slide-scale-inner"
                  style={{
                    width: 1280,
                    height: 720,
                    transform: `scale(${scale})`,
                    transformOrigin: 'top left',
                  }}
                >
                  {slideEl}
                </div>
              </div>
            );
          })}
        </div>
      </PageRenderContext.Provider>
    );
  }

  return (
    <PageRenderContext.Provider value={renderContextValue}>
      {reportDoc && <ReportDocumentView doc={reportDoc} />}
    </PageRenderContext.Provider>
  );
}
