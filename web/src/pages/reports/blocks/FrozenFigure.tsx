import { useTranslation } from 'react-i18next';
import { DiagramView } from '../../../app/genui/diagrams';
import { TimelineView } from '../../../app/genui/incidents';
import { A2uiReplyContext } from '../../../genui/context';
import { SourceNote } from '../../../genui/evidence';
import { useFigureRows } from '../../../genui/figureTarget';
import { StepsView } from '../../../genui/layout';
import { OperationFigure, type Operation } from '../../../genui/OperationFigure';
import { KeyValueView, StatView } from '../../../genui/ScalarViews';
import { SourceContext } from '../../../genui/source';
import { VisualCanvasView } from '../../../genui/VisualCanvasView';
import { useChartPick } from '../../../ui/chart/useChartPick';
import type { ResolvedBlock } from '../types';
import type { FrozenFigure } from './frozenFigureData';
import { frozenFigureSelection } from './frozenFigureSelection';
import { useReportLinks } from './LinkedReport';
import { usePageRenderContext } from './RichText';

const originals = new Map<string, string>();

function FrozenOperation({ op, id, timezone }: { op: Operation; id: string; timezone?: string }) {
  const { t } = useTranslation('assistant');
  const targets = useFigureRows(id, t('a2ui.ops.' + op.kind), 'items', op.items.map((_, i) => i));
  const props = { ...targets, op, timezone };
  return <OperationFigure {...props} />;
}

function StaticVisualCanvasSummary({ title, subtitle, caption }: {
  title: string; subtitle?: string; caption?: string;
}) {
  const { t } = useTranslation('assistant');
  return (
    <figure className="m-0 flex min-w-0 flex-col gap-1.5 rounded-lg border border-line bg-panel-2/35 p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[13px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">{title}</span>
          {subtitle && <span className="text-xs leading-4 text-muted [overflow-wrap:anywhere]">{subtitle}</span>}
        </div>
        <span className="inline-flex shrink-0 items-center rounded-full border border-line bg-panel px-2 py-0.5 text-[11px] font-medium text-muted">
          {t('a2ui.interactive.canvasBadge')}
        </span>
      </div>
      {caption && <figcaption className="text-xs leading-5 text-muted [overflow-wrap:anywhere]">{caption}</figcaption>}
    </figure>
  );
}

function Display({ figure, id, timezone, linkedRows, staticMode }: {
  figure: FrozenFigure; id: string; timezone?: string; linkedRows?: ReadonlySet<number>; staticMode?: boolean;
}) {
  switch (figure.component) {
    case 'Topology':
    case 'Diagram':
      // A saved diagram has no live topology, catalog, incident or trace loader.
      return <DiagramView componentId={id} direction={figure.direction} nodes={figure.nodes} edges={figure.edges} />;
    case 'OpsView':
      return <FrozenOperation id={id} op={figure.operation} timezone={timezone} />;
    case 'Timeline':
      return <TimelineView componentId={id} items={figure.items} />;
    case 'Steps':
      return <StepsView componentId={id} items={figure.items} />;
    case 'KeyValue':
      return <KeyValueView componentId={id} items={figure.items} linkedRows={linkedRows} />;
    case 'Stat':
      return <StatView componentId={id} label={figure.label} value={figure.value} unit={figure.unit} tone={figure.tone} />;
    case 'VisualCanvas':
      if (staticMode) {
        return <StaticVisualCanvasSummary title={figure.title} subtitle={figure.subtitle} caption={figure.caption} />;
      }
      return (
        <VisualCanvasView
          componentId={id}
          title={figure.title}
          subtitle={figure.subtitle}
          height={figure.height}
          html={figure.html}
          css={figure.css}
          script={figure.script}
          caption={figure.caption}
          embedded
        />
      );
  }
}

export function FrozenFigureBlock({ block, figure, staticMode }: {
  block: ResolvedBlock; figure: FrozenFigure; staticMode?: boolean;
}) {
  const { t } = useTranslation('assistant');
  const page = usePageRenderContext();
  const { reportId, version } = page.exportMeta ?? {};
  const timezone = page.timezone || page.exportMeta?.timezone;
  const pick = useChartPick('report:' + reportId + ':' + block.key + ':' + version);
  const { rows: linkedRows } = useReportLinks(staticMode || page.staticMode ? undefined : block.key, pick.items);
  const nodeCount = 'nodes' in figure ? figure.nodes.length : 0;
  const label = block.title || (figure.component === 'OpsView' ? t('a2ui.ops.' + figure.operation.kind)
    : nodeCount ? t('a2ui.sketch') : figure.component === 'Stat' ? figure.label
    : figure.component === 'VisualCanvas' ? figure.title
    : t('a2ui.figure.' + (figure.component === 'KeyValue' ? 'keyValue' : figure.component.toLowerCase())));
  const effectiveStatic = Boolean(staticMode || page.staticMode);
  const selection = !effectiveStatic && pick.enabled && reportId && version && figure.component !== 'VisualCanvas'
    ? frozenFigureSelection({ id: reportId, version, key: block.key }, label, nodeCount, pick,
      count => t('a2ui.figure.selected', { count })) : undefined;
  const binding = (block.data as { binding?: unknown }).binding;
  const source = { stepId: version ?? 0, originals, bindings: binding ? { [block.key]: binding } : undefined };
  return (
    <SourceContext.Provider value={source}>
      <A2uiReplyContext.Provider value={{ ...selection, timezone, historical: true }}>
        <div className="picus-a2ui flex min-w-0 flex-col gap-1 [overflow-wrap:anywhere] [&_.picus-a2ui-card]:border-0 [&_.picus-a2ui-card]:bg-transparent [&_.picus-a2ui-card]:p-0 [&_.picus-op]:border-0 [&_.picus-op]:p-0">
          <Display figure={figure} id={block.key} timezone={timezone} linkedRows={linkedRows} staticMode={effectiveStatic} />
          {!nodeCount && figure.component !== 'OpsView' && figure.component !== 'VisualCanvas' && <SourceNote componentId={block.key} />}
        </div>
      </A2uiReplyContext.Provider>
    </SourceContext.Provider>
  );
}
