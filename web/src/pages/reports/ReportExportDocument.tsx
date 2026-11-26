import { useMemo, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { PageRenderContext, type RefSourceMeta } from './blocks/RichText';
import type { PrerenderedChart } from './blocks/chart/ssrChart';
import { buildDeck } from './reportDeck';
import { ReportDeckView } from './ReportDeckView';
import { buildVersionExportDoc } from './reportDoc';
import { ReportDocumentView } from './ReportDocumentView';
import type { EvidenceBlockData, VersionExport } from './types';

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
  void theme;
  const { i18n } = useTranslation('reports');

  const lang = data.language || i18n.resolvedLanguage || i18n.language || 'zh-CN';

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
      timezone: data.timezone,
      staticMode: true,
      exportTheme: 'light' as const,
      prerenderedCharts,
    };
  }, [data.snapshot.blocks, data.snapshot.sources, data.timezone, prerenderedCharts]);

  const reportDoc = useMemo(
    () => buildVersionExportDoc(data, lang, templateKey),
    [data, lang, templateKey],
  );

  const deck = useMemo(
    () => (layout === 'slides' ? buildDeck(reportDoc, lang, data.timezone) : null),
    [data.timezone, lang, layout, reportDoc],
  );

  if (layout === 'slides' && deck) {
    const scale = slideScale ?? 1;
    const isScaled = scale < 0.999;
    return (
      <PageRenderContext.Provider value={renderContextValue}>
        {isScaled ? (
          <div
            className="report-deck-scale-wrap is-scaled"
            style={{ '--deck-scale': scale } as CSSProperties}
          >
            <ReportDeckView deck={deck} />
          </div>
        ) : (
          <ReportDeckView deck={deck} />
        )}
      </PageRenderContext.Provider>
    );
  }

  return (
    <PageRenderContext.Provider value={renderContextValue}>
      <ReportDocumentView doc={reportDoc} />
    </PageRenderContext.Provider>
  );
}
