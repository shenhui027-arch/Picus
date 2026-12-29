import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { I18nextProvider } from 'react-i18next';
import { TooltipProvider } from '../../ui';
import { fetchVersionExport } from './api';
import { readFrozenFigure } from './blocks/frozenFigureData';
import { BlockBody } from './blocks/PageBlockCard';
import { PageRenderContext } from './blocks/RichText';
import { chartSliceLabel } from './deckChartData';
import { loadReportI18n } from './documentI18n';
import { projectExportBlock, versionExportTimezone } from './exportPlan';
import { visibleSnapshot } from './reportDoc';
import { createTranslator, localizeBlocksPure } from './reportDocLocalization';
import { frozenSourceNote } from './reportSources';
import type { ResolvedBlock, TableBlockData } from './types';

// The interactive snapshot can contain log lines, drill-down targets and
// evidence no longer available to this reader. Only carry its coordinates.
export async function loadVersionPanel(
  id: number, version: number, key: string, type: ResolvedBlock['type'],
  mode?: 'chart' | 'table', groupKeys?: string[],
) {
  if (!key || (groupKeys && (type !== 'stats' || groupKeys[0] !== key))) return;
  const data = await fetchVersionExport(id, version);
  if (data.id !== id || data.version !== version) return;
  const { snapshot, headerVisible } = visibleSnapshot(data.snapshot, data.partial);
  const selected: ResolvedBlock[] = [];
  for (const k of groupKeys ?? [key]) {
    const matches = snapshot.blocks.filter(b => b.key === k);
    if (matches.length !== 1 || matches[0].type !== type || matches[0].state === 'missing') return;
    selected.push(projectExportBlock(matches[0]));
  }
  const timezone = versionExportTimezone(data);
  const t = createTranslator(data.language, timezone);
  const blocks = localizeBlocksPure(selected, snapshot, t);
  const block = blocks[0];
  // Older endpoints could return the reader's display unchanged. Never
  // serialize an unmasked log column, even if the figure has fallen back to a table.
  if (type === 'table' && block.refs?.some(ref => ref.startsWith('display:'))) {
    const table = block.data as TableBlockData | undefined;
    if (table?.columns?.some(c => c.label === 'line' && table.rows?.some(row => row[c.key] != null))) return;
  }
  const title = groupKeys ? t.tr('blocks.defaultTitle.stats') : block.title || t.tr('blocks.defaultTitle.' + type);
  const refs = new Set(blocks.flatMap(b => b.refs ?? []));
  const sources = (snapshot.sources ?? []).filter(s => refs.has(s.ref));
  const meta = {
    reportId: id, version, timezone, object: headerVisible ? data.object : undefined,
    reportTitle: t.resolveLabel(snapshot.header.title_key, snapshot.header.title),
    sourceSummary: [...new Set(sources.map(s => s.kind === 'show_ui' ? frozenSourceNote(s.meta, t.tr) : t.toolLabel(s.kind)))].join(' · '),
  };
  if (type === 'chart') {
    if (!block.data) return;
    return { block, title, meta, chart: {
      language: data.language,
      resolveSliceLabel: (key?: string, label?: string) => chartSliceLabel(t.resolveLabel, key, label),
      legendLabels: { series: t.tr('chart.legend.series'), peak: t.tr('chart.legend.peak'),
        last: t.tr('chart.legend.last'), avg: t.tr('chart.legend.avg') },
    } };
  }

  const i18n = await loadReportI18n(data.language);
  const client = new QueryClient({ defaultOptions: { queries: { enabled: false, gcTime: 0 } } });
  const body = (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>
          <PageRenderContext.Provider value={{ staticMode: true, exportTheme: 'light', timezone,
            period: snapshot.header.period, sources: new Map(sources.map(s => [s.ref, { kind: s.kind, meta: s.meta }])) }}>
            {blocks.map(b => (
              <div key={b.key} className="min-w-0 p-3">
                {groupKeys && b.title && <h3>{b.title}</h3>}
                {b.takeaway && b.takeaway !== b.title && <p className="mb-2 text-[13px] leading-5 text-muted">{b.takeaway}</p>}
                <BlockBody block={b} staticMode chartMode={mode}
                  figure={b.type === 'table' ? readFrozenFigure(b.data as TableBlockData) : undefined} />
              </div>
            ))}
          </PageRenderContext.Provider>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>
  );
  return { block, title, meta, body };
}

export function renderPanelBody(body: React.ReactElement) {
  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    flushSync(() => root.render(body));
    return host.firstElementChild ? host.cloneNode(true) as HTMLElement : null;
  } finally {
    root.unmount();
  }
}
