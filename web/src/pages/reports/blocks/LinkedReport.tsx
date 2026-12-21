import { createContext, useContext, useMemo, type ReactNode } from 'react';
import type { ChartItem } from '../../../../packages/ui/src/chartSelection';
import { boundFigure, timeFigure } from '../../../genui/linkedData';
import { LinkedSession, useLinkedProjection } from '../../../genui/linkedSession';
import type { ChartBlockData, PageSnapshot, ResolvedBlock, TableBlockData } from '../types';
import { PageRenderContext, type PageRenderContextValue } from './RichText';

type Report = { scope: string; id: number; version: number; blocks: Map<string, { block: ResolvedBlock; source?: string }> };
const ReportContext = createContext<Report | undefined>(undefined);

export function LinkedReport({ snapshot, value, preview, children }: {
  snapshot: PageSnapshot;
  value: PageRenderContextValue;
  preview?: boolean;
  children: ReactNode;
}) {
  const meta = value.staticMode || preview ? undefined : value.exportMeta;
  const id = meta?.reportId, version = meta?.version;
  const report = useMemo(() => {
    if (!id || !version) return;
    const blocks: Report['blocks'] = new Map();
    const sources = new Map(snapshot.sources?.map(source => [source.ref, source]));
    for (const block of snapshot.blocks ?? []) {
      if (block.state !== 'ok' || !block.data || block.refs?.length !== 1) continue;
      const source = sources.get(block.refs[0]);
      if (source?.kind !== 'show_ui') continue;
      blocks.set(block.key, { block, source: source.meta?.datasource });
    }
    return { scope: 'report:' + id + ':' + version, id, version, blocks };
  }, [snapshot, id, version]);
  return (
    <LinkedSession scope={report?.scope}>
      <ReportContext.Provider value={report}>
        <PageRenderContext.Provider value={value}>{children}</PageRenderContext.Provider>
      </ReportContext.Provider>
    </LinkedSession>
  );
}

export function reportFigure(report: Report, key: string, items: readonly ChartItem[]) {
  const entry = report.blocks.get(key);
  if (!entry) return;
  const { block, source } = entry;
  const id = report.scope + ':' + key;
  const selected = items.filter(item => item.origin?.id === report.id && item.origin.version === report.version && item.origin.key === key);
  if (block.type === 'chart') {
    const data = block.data as ChartBlockData;
    if ((data.kind === 'line' || data.kind === 'area') && data.time_x !== false && data.series?.length) {
      const periods = selected.flatMap(item => item.range && item.slice?.field === 'series' &&
        item.slice.rows.length === data.series!.length && item.slice.rows.every((index, i) => index === i)
        ? [[...item.range] as [number, number]] : []);
      return timeFigure(report.scope, id, source, data.series, periods);
    }
  }
  const data = block.data as (TableBlockData & ChartBlockData & { binding?: unknown });
  const table = block.type === 'table';
  const rows = table ? data.rows : data.categories ?? data.slices ?? data.points ?? data.links;
  const indices = selected.flatMap(item => item.slice?.field === (table ? 'rows' : 'marks') ? item.slice.rows : []);
  return boundFigure(report.scope, id, data.binding, rows?.length ?? 0, indices);
}

/** Only visible blocks of the active, authorized snapshot can publish to their peers. */
export function useReportLinks(key: string | undefined, items: readonly ChartItem[]) {
  const report = useContext(ReportContext);
  const figure = useMemo(() => report && key ? reportFigure(report, key, items) : undefined, [report, key, items]);
  return useLinkedProjection(figure);
}
