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

function Display({ figure, id, timezone, linkedRows }: {
  figure: FrozenFigure; id: string; timezone?: string; linkedRows?: ReadonlySet<number>;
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
    : t('a2ui.figure.' + (figure.component === 'KeyValue' ? 'keyValue' : figure.component.toLowerCase())));
  const selection = !staticMode && !page.staticMode && pick.enabled && reportId && version
    ? frozenFigureSelection({ id: reportId, version, key: block.key }, label, nodeCount, pick,
      count => t('a2ui.figure.selected', { count })) : undefined;
  const binding = (block.data as { binding?: unknown }).binding;
  const source = { stepId: version ?? 0, originals, bindings: binding ? { [block.key]: binding } : undefined };
  return (
    <SourceContext.Provider value={source}>
      <A2uiReplyContext.Provider value={{ ...selection, timezone }}>
        <div className="picus-a2ui flex min-w-0 flex-col gap-1 [overflow-wrap:anywhere] [&_.picus-a2ui-card]:border-0 [&_.picus-a2ui-card]:bg-transparent [&_.picus-a2ui-card]:p-0 [&_.picus-op]:border-0 [&_.picus-op]:p-0">
          <Display figure={figure} id={block.key} timezone={timezone} linkedRows={linkedRows} />
          {!nodeCount && figure.component !== 'OpsView' && <SourceNote componentId={block.key} />}
        </div>
      </A2uiReplyContext.Provider>
    </SourceContext.Provider>
  );
}
