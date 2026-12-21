import { useMemo, type CSSProperties } from 'react';
import type { i18n as i18nInstance } from 'i18next';
import type { ReactNode } from 'react';
import { I18nextProvider, useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { PageRenderContext, type RefSourceMeta } from './blocks/RichText';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import type { TemplateChoice } from './deckTemplates';
import { planPptx, type PresentationPlan } from './pptxPlan';
import { DECK_HEIGHT, DECK_WIDTH } from './reportDeck';
import { DECK_LAYOUT } from './layoutTokens';
import { ReportDeckView } from './ReportDeckView';
import { versionExportTimezone, type ExportFormat } from './exportPlan';
import { buildVersionExportDoc } from './reportDoc';
import { ReportDocumentView } from './ReportDocumentView';
import type { EvidenceBlockData, VersionExport } from './types';

export function ReportExportDocument({
  data,
  layout = 'document',
  format = 'pdf',
  theme = 'light',
  templateKey,
  choice,
  presentation,
  prerenderedCharts,
  slideScale,
  i18n: documentI18n,
}: {
  /** The report's own translator: the document renders in the report's language, not the console's. */
  i18n?: i18nInstance;
  data: VersionExport;
  format?: ExportFormat;
  layout?: 'slides' | 'document';
  theme?: 'light' | 'dark';
  templateKey?: string;
  choice?: TemplateChoice;
  presentation?: PresentationPlan;
  prerenderedCharts?: Map<string, PrerenderedChart>;
  slideScale?: number;
}) {
  void theme;
  const { i18n } = useTranslation('reports');
  const siteTz = useTimezone();

  const lang = data.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';
  const effectiveTz = versionExportTimezone(data, siteTz);

  const renderContextValue = useMemo(() => {
    const sources = new Map<string, RefSourceMeta>();
    for (const src of data.snapshot.sources ?? []) {
      sources.set(src.ref, { kind: src.kind });
    }
    for (const block of data.snapshot.blocks ?? []) {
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
      timezone: effectiveTz,
      staticMode: true,
      exportTheme: 'light' as const,
      prerenderedCharts,
    };
  }, [data.snapshot.blocks, data.snapshot.sources, effectiveTz, prerenderedCharts]);

  const reportDoc = useMemo(
    () => buildVersionExportDoc(data, lang, templateKey, siteTz, format),
    [data, lang, siteTz, templateKey, format],
  );

  const deck = useMemo(
    () => (layout === 'slides' ? presentation ?? planPptx(reportDoc, lang, effectiveTz, choice) : null),
    [effectiveTz, lang, layout, reportDoc, presentation, choice],
  );

  const inLanguage = (node: ReactNode) =>
    documentI18n ? <I18nextProvider i18n={documentI18n}>{node}</I18nextProvider> : node;

  if (layout === 'slides' && deck) {
    const scale = slideScale ?? 1;
    const isScaled = scale < 0.999;
    const slideGap = DECK_LAYOUT.slideGap;
    const slideCount = deck.pages.length;
    const unscaledHeight = slideCount * DECK_HEIGHT + Math.max(0, slideCount - 1) * slideGap;
    return inLanguage(
      <PageRenderContext.Provider value={renderContextValue}>
        {isScaled ? (
          <div
            className="report-deck-scale-wrap is-scaled"
            style={{
              '--deck-scale': scale,
              width: `${Math.round(DECK_WIDTH * scale)}px`,
              height: `${Math.ceil(unscaledHeight * scale)}px`,
            } as CSSProperties}
          >
            <ReportDeckView plan={deck} />
          </div>
        ) : (
          <ReportDeckView plan={deck} />
        )}
      </PageRenderContext.Provider>
    );
  }

  return inLanguage(
    <PageRenderContext.Provider value={renderContextValue}>
      <ReportDocumentView doc={reportDoc} />
    </PageRenderContext.Provider>,
  );
}
