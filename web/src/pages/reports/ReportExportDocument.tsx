import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { Badge, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { SeriesMetricCard, StatsBlock, isSeriesRollupItems } from './blocks/CoreBlocks';
import { localizeSnapshotBlocks, PageBlockCard, PageView } from './blocks/PageView';
import { InterpolatedText, PageRenderContext, type RefSourceMeta } from './blocks/RichText';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { formatMetricValue } from './format';
import { cleanReportConclusion, useEvidenceToolLabel, usePageLabels } from './labels';
import { paginateSlides } from './paginateSlides';
import type { EvidenceBlockData, ResolvedBlock, StatsBlockData, VersionExport } from './types';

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

const coverPointDot: Record<string, string> = {
  ok: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
  info: 'bg-accent-fg',
};

function SlideKpiStrip({ blocks }: { blocks: ResolvedBlock[] }) {
  const { t } = useTranslation('reports');
  if (blocks.length === 0) return null;

  if (blocks.length === 1 && blocks[0].type === 'stats') {
    const data = (blocks[0].data ?? {}) as StatsBlockData;
    return <StatsBlock data={data} variant="strip" />;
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
            return <SeriesMetricCard key={block.key} title={title} items={items} />;
          }
          return <PageBlockCard key={block.key} block={block} staticMode spanCols={12} />;
        })}
      </div>
    );
  }

  return (
    <div className="grid grid-cols-12 items-stretch gap-4">
      {blocks.map(block => (
        <PageBlockCard key={block.key} block={block} staticMode spanCols={12} />
      ))}
    </div>
  );
}

export function ReportExportDocument({
  data,
  layout = 'document',
  theme = 'light',
  prerenderedCharts,
  slideScale,
}: {
  data: VersionExport;
  layout?: 'slides' | 'document';
  theme?: 'light' | 'dark';
  prerenderedCharts?: Map<string, PrerenderedChart>;
  slideScale?: number;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const toolLabel = useEvidenceToolLabel();

  const headerTitle =
    resolveLabel(data.snapshot.header.title_key, data.snapshot.header.title) ||
    t('detail.loadingTitle', { id: data.id });
  const hasTitleInterp = Boolean(
    data.snapshot.header.interpolations?.some(item => item.at === 'header.title'),
  );
  const hideSnapshotTitle = !hasTitleInterp;

  const exportedAtText = formatDateTime(data.exported_at, data.timezone, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });

  const sourceSummary = useMemo(() => {
    const names = [...new Set((data.snapshot.sources ?? []).map(s => toolLabel(s.kind)).filter(Boolean))];
    if (names.length === 0) return '';
    if (names.length <= 3) return names.join(' · ');
    return `${names.slice(0, 3).join(' · ')} +${names.length - 3}`;
  }, [data.snapshot.sources, toolLabel]);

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
      exportTheme: theme,
      prerenderedCharts,
    };
  }, [data.snapshot.sources, data.timezone, localizedBlocks, prerenderedCharts, theme]);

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
                className="ppt-slide shadow-xl shadow-black/15"
              >
                <header className="ppt-slide-header">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-[11px] font-bold tracking-wider text-accent-fg">
                        PICUS
                      </span>
                      {slide.kind === 'cover' && data.status && (
                        <Badge tone={exportStatusTone(data.status)}>
                          {t(`table.values.${data.status}`, { defaultValue: data.status })}
                        </Badge>
                      )}
                      {data.object && (
                        <span className="rounded border border-line bg-panel-2 px-2 py-0.5 font-mono text-[11px] font-medium text-muted">
                          {data.object}
                        </span>
                      )}
                    </div>
                    {slide.subtitle && (
                      <span className="font-mono text-xs text-dim">{slide.subtitle}</span>
                    )}
                  </div>
                  <h1
                    className={cx(
                      'm-0 break-words font-bold tracking-tight text-fg',
                      slide.kind === 'cover'
                        ? 'text-[24px] leading-[32px]'
                        : 'text-[20px] leading-[28px]',
                    )}
                  >
                    {slide.title}
                  </h1>
                </header>

                <div className="ppt-slide-body">
                  {slide.kind === 'cover' && slide.cover && (
                    <>
                      {(slide.cover.summary || slide.cover.points.length > 0 || slide.cover.badges.length > 0) && (
                        <div
                          className={cx(
                            'flex flex-col gap-2.5 rounded-xl border border-l-[4px] px-5 py-4',
                            coverStripeTone[slide.cover.tone] ?? coverStripeTone.info,
                          )}
                        >
                          {slide.cover.summary && (
                            <p className="m-0 break-words text-[15px] font-medium leading-[23px] text-fg">
                              <InterpolatedText
                                text={slide.cover.summary}
                                interpolations={
                                  slide.cover.summaryKey || slide.cover.rawSummary !== slide.cover.summary
                                    ? undefined
                                    : slide.cover.interpolations
                                }
                                at="header.summary"
                              />
                            </p>
                          )}
                          {slide.cover.points.length > 0 && (
                            <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[14px] leading-[21px] text-muted">
                              {slide.cover.points.map((pt, idx) => (
                                <li key={idx} className="flex items-start gap-2.5 break-words">
                                  <span
                                    aria-hidden
                                    className={cx(
                                      'mt-2 size-2 shrink-0 rounded-full',
                                      coverPointDot[slide.cover!.tone] ?? coverPointDot.info,
                                    )}
                                  />
                                  <span className="min-w-0 flex-1">
                                    <InterpolatedText
                                      text={pt.clean}
                                      interpolations={
                                        pt.clean === pt.raw ? slide.cover!.interpolations : undefined
                                      }
                                      at={`header.points[${idx}]`}
                                    />
                                  </span>
                                </li>
                              ))}
                            </ul>
                          )}
                          {slide.cover.badges.length > 0 && (
                            <div className="flex flex-wrap items-center gap-2 pt-1">
                              {slide.cover.badges.map((badge, idx) => (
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
                      )}
                      {slide.blocks.length > 0 && (
                        <div className="mt-auto">
                          <SlideKpiStrip blocks={slide.blocks} />
                        </div>
                      )}
                    </>
                  )}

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
    <article className={cx('report-static report-doc-sheet flex flex-col gap-5', themeClass)}>
      <header className="flex flex-col gap-2.5 border-b border-line pb-4">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="font-mono text-[11px] font-bold tracking-wider text-accent-fg">
            PICUS
          </span>
          {data.status && (
            <Badge tone={exportStatusTone(data.status)}>
              {t(`table.values.${data.status}`, { defaultValue: data.status })}
            </Badge>
          )}
          {data.object && (
            <span className="rounded border border-line bg-panel-2 px-2 py-0.5 font-mono text-[11px] text-muted">
              {data.object}
            </span>
          )}
        </div>

        <h1 className="m-0 break-words text-[22px] font-semibold leading-snug tracking-tight text-fg">
          {headerTitle}
        </h1>

        <dl className="m-0 flex flex-wrap items-center gap-x-5 gap-y-1 font-mono text-xs text-muted">
          <div className="inline-flex items-center gap-1.5">
            <dt className="text-dim">{t('export.versionLabel')}</dt>
            <dd className="m-0 font-semibold text-fg">{`v${data.version}`}</dd>
          </div>
          <div className="inline-flex items-center gap-1.5">
            <dt className="text-dim">{t('export.exportedAtLabel')}</dt>
            <dd className="m-0 tabular-nums text-fg">{exportedAtText}</dd>
          </div>
          <div className="inline-flex items-center gap-1.5">
            <dt className="text-dim">{t('export.timezoneLabel')}</dt>
            <dd className="m-0 text-fg">{data.timezone}</dd>
          </div>
        </dl>
      </header>

      <PageView
        snapshot={data.snapshot}
        showHeader
        hideTitle={hideSnapshotTitle}
        staticMode
        exportTheme={theme}
        prerenderedCharts={prerenderedCharts}
      />

      <footer className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-3 font-mono text-[11px] text-dim">
        <span>{footerLeft}</span>
        {sourceSummary && <span>{`${t('export.sourcePrefix')}: ${sourceSummary}`}</span>}
      </footer>
    </article>
  );
}
