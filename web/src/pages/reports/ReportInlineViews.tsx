import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { FileText, Presentation, Printer } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { Badge, buttonClass, Spinner } from '../../ui';
import { cx } from '../../ui/cx';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { PageRenderContext, type RefSourceMeta } from './blocks/RichText';
import { DeckTemplatePicker } from './DeckTemplatePicker';
import { themeToDeckChoice, type TemplateChoice } from './deckTemplates';
import { usePageLabels } from './labels';
import { DECK_LAYOUT, resolveA4ChartSize } from './layoutTokens';
import { chartPlacements, planPptx } from './pptxPlan';
import './print.css';
import { DECK_HEIGHT, DECK_WIDTH } from './reportDeck';
import { buildReportDoc } from './reportDoc';
import { ReportDeckView } from './ReportDeckView';
import { a4PairedFigureKeys, ReportDocumentView } from './ReportDocumentView';
import type { EvidenceBlockData, PageDetail, PageSnapshot, TemplateTheme } from './types';

function useSnapshotRenderContext(
  snapshot: PageSnapshot,
  timezone: string,
  prerenderedCharts?: Map<string, PrerenderedChart>,
) {
  return useMemo(() => {
    const sources = new Map<string, RefSourceMeta>();
    for (const src of snapshot.sources ?? []) {
      sources.set(src.ref, { kind: src.kind, meta: src.meta });
    }
    for (const block of snapshot.blocks ?? []) {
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
      timezone,
      staticMode: true,
      exportTheme: 'light' as const,
      prerenderedCharts,
    };
  }, [snapshot.blocks, snapshot.sources, timezone, prerenderedCharts]);
}

export function ReportInlineDocumentView({
  snapshot,
  templateKey,
  language,
  publishedAt,
  page,
  compact = false,
}: {
  snapshot: PageSnapshot;
  templateKey?: string;
  language?: string;
  publishedAt?: string;
  page?: PageDetail;
  compact?: boolean;
}) {
  const { t, i18n } = useTranslation('reports');
  const siteTz = useTimezone();
  const { resolveSliceLabel } = usePageLabels();
  const lang = language || page?.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
  const effectiveTz = snapshot.timezone || siteTz || 'UTC';

  const doc = useMemo(
    () => buildReportDoc(snapshot, templateKey || page?.template_key || 'general-analysis', lang, effectiveTz, publishedAt ?? page?.published_at),
    [snapshot, templateKey, page?.template_key, lang, effectiveTz, publishedAt, page?.published_at],
  );

  const [charts, setCharts] = useState<Map<string, PrerenderedChart>>();
  const [rendering, setRendering] = useState(false);

  useEffect(() => {
    let cancelled = false;
    const figures = doc.sections.flatMap(sec => sec.figures.map(f => f.block));
    if (figures.length === 0) {
      setCharts(new Map());
      setRendering(false);
      return;
    }
    setRendering(true);
    const paired = a4PairedFigureKeys(doc);
    void import('./blocks/chart/ssrChart')
      .then(({ prerenderSnapshotCharts }) =>
        prerenderSnapshotCharts(figures, {
          theme: 'light',
          mode: 'print-a4',
          timezone: effectiveTz,
          language: lang,
          resolveSliceLabel,
          sizeForBlock: blk => resolveA4ChartSize(blk, paired),
        }),
      )
      .then(map => {
        if (!cancelled) setCharts(map);
      })
      .catch(() => {
        if (!cancelled) setCharts(new Map());
      })
      .finally(() => {
        if (!cancelled) setRendering(false);
      });
    return () => {
      cancelled = true;
    };
  }, [doc, effectiveTz, lang, resolveSliceLabel]);

  const ctx = useSnapshotRenderContext(snapshot, effectiveTz, charts);

  return (
    <div className="flex min-w-0 flex-col gap-3" data-inline-view="document">
      {!compact && page && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel px-3.5 py-2 text-xs">
          <div className="flex items-center gap-2 text-muted">
            <FileText size={14} aria-hidden className="text-accent-fg" />
            <span className="font-medium text-fg">{t('viewModes.documentTitle')}</span>
            {rendering && <Spinner size={12} />}
          </div>
          <Link
            to={`/reports/${page.id}/v/${page.version}?print=1&layout=document`}
            className={buttonClass({ variant: 'secondary', size: 'sm' })}
          >
            <Printer size={13} aria-hidden />
            <span>{t('export.printAction')}</span>
          </Link>
        </div>
      )}
      <div
        className={cx(
          'report-theme-light mx-auto w-full rounded-lg border border-line bg-bg shadow-float',
          compact ? 'max-w-[780px] px-6 py-6' : 'max-w-[210mm] px-[12mm] py-[13mm]',
        )}
        style={{ colorScheme: 'light' }}
      >
        <PageRenderContext.Provider value={ctx}>
          <ReportDocumentView doc={doc} />
        </PageRenderContext.Provider>
      </div>
    </div>
  );
}

export function ReportInlineDeckView({
  snapshot,
  templateKey,
  language,
  publishedAt,
  theme,
  page,
  compact = false,
}: {
  snapshot: PageSnapshot;
  templateKey?: string;
  language?: string;
  publishedAt?: string;
  theme?: TemplateTheme;
  page?: PageDetail;
  compact?: boolean;
}) {
  const { t, i18n } = useTranslation('reports');
  const siteTz = useTimezone();
  const { resolveSliceLabel } = usePageLabels();
  const lang = language || page?.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
  const effectiveTz = snapshot.timezone || siteTz || 'UTC';
  const defaultChoice = themeToDeckChoice(theme ?? snapshot.theme);
  const [choice, setChoice] = useState<TemplateChoice>(defaultChoice);

  useEffect(() => {
    setChoice(themeToDeckChoice(theme ?? snapshot.theme));
  }, [theme, snapshot.theme]);

  const doc = useMemo(
    () => buildReportDoc(snapshot, templateKey || page?.template_key || 'general-analysis', lang, effectiveTz, publishedAt ?? page?.published_at),
    [snapshot, templateKey, page?.template_key, lang, effectiveTz, publishedAt, page?.published_at],
  );

  const plan = useMemo(
    () => planPptx(doc, lang, effectiveTz, choice),
    [doc, lang, effectiveTz, choice],
  );

  const [charts, setCharts] = useState<Map<string, PrerenderedChart>>();
  const [rendering, setRendering] = useState(false);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [scale, setScale] = useState(1);

  useLayoutEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const update = () => {
      const avail = el.clientWidth;
      if (avail > 0) setScale(Math.min(1, avail / DECK_LAYOUT.width));
    };
    update();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [plan.pages.length]);

  useEffect(() => {
    let cancelled = false;
    const placements = chartPlacements(plan);
    if (placements.length === 0) {
      setCharts(new Map());
      setRendering(false);
      return;
    }
    setRendering(true);
    void import('./blocks/chart/ssrChart')
      .then(({ prerenderSnapshotCharts }) =>
        prerenderSnapshotCharts([], {
          theme: 'light',
          mode: 'slide-16x9',
          timezone: effectiveTz,
          language: lang,
          resolveSliceLabel,
          extraCharts: placements,
        }),
      )
      .then(map => {
        if (!cancelled) setCharts(map);
      })
      .catch(() => {
        if (!cancelled) setCharts(new Map());
      })
      .finally(() => {
        if (!cancelled) setRendering(false);
      });
    return () => {
      cancelled = true;
    };
  }, [plan, effectiveTz, lang, resolveSliceLabel]);

  const ctx = useSnapshotRenderContext(snapshot, effectiveTz, charts);
  const slideCount = plan.pages.length;
  const unscaledHeight = slideCount * DECK_HEIGHT + Math.max(0, slideCount - 1) * DECK_LAYOUT.slideGap;
  const isScaled = scale < 0.999;

  return (
    <div className="flex min-w-0 flex-col gap-3" data-inline-view="deck">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel px-3.5 py-2 text-xs">
        <div className="flex items-center gap-2 text-muted">
          <Presentation size={14} aria-hidden className="text-accent-fg" />
          <span className="font-medium text-fg">{t('viewModes.deckTitle')}</span>
          <Badge tone="neutral" className="tabular-nums">
            {t('viewModes.slideCount', { count: slideCount })}
          </Badge>
          {rendering && <Spinner size={12} />}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <DeckTemplatePicker
            choice={choice}
            purpose={doc.meta.purpose}
            disabled={false}
            onChange={setChoice}
          />
          {!compact && page && (
            <Link
              to={`/reports/${page.id}/v/${page.version}?print=1&layout=slides`}
              className={buttonClass({ variant: 'secondary', size: 'sm' })}
            >
              <Printer size={13} aria-hidden />
              <span>{t('export.pdfSlides')}</span>
            </Link>
          )}
        </div>
      </div>

      <div ref={stageRef} className="w-full overflow-hidden">
        <PageRenderContext.Provider value={ctx}>
          {isScaled ? (
            <div
              className="report-deck-scale-wrap is-scaled mx-auto"
              style={{
                '--deck-scale': scale,
                width: `${Math.round(DECK_WIDTH * scale)}px`,
                height: `${Math.ceil(unscaledHeight * scale)}px`,
              } as CSSProperties}
            >
              <ReportDeckView plan={plan} />
            </div>
          ) : (
            <div className="mx-auto max-w-[1280px]">
              <ReportDeckView plan={plan} />
            </div>
          )}
        </PageRenderContext.Provider>
      </div>
    </div>
  );
}
