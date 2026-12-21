import { formatPercentLiteral } from '../lib/format';
import { createComponentImplementation, type ReactCatalogComponent } from '@a2ui/react';
import { Catalog } from '@a2ui/web_core';
import { BASIC_FUNCTIONS } from '@a2ui/web_core/catalogs/basic/v1';
import { CommonSchemas } from '@a2ui/web_core/v1_0';
import { Info } from 'lucide-react';
import { z } from 'zod';
import { Badge as UiBadge, type Tone as UiTone } from '../ui/Badge';
import { useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { TextMarkdown } from './markdown';
import { figureTarget, useFigureRows } from './figureTarget';
import { useFigureSelection } from './useFigureSelection';
import { OperationView } from './OperationView';
import { operationKinds } from './OperationFigure';
import { TableView } from './TableView';
import { Tooltip } from '../ui/Tooltip';
import { chartRanges, EvidenceContext, SnapshotSlot } from './evidence';
import { chartKinds, hostView } from './host';
import { BarList as BarListView, Sparkline as SparklineView } from './figures';
import { CalloutView, CodeView, GridView, SectionView, StepsView, SummaryView } from './layout';
import { LayoutContext } from './context';
import { IconView } from './icons';
import { catalogId, statReading } from './format';

/**
 * The console's A2UI catalog: all of the basic catalog's components (styled through their CSS variables,
 * see `.picus-a2ui` in styles.css), with Icon drawn from the console's own icons, and Picus's own for what
 * operations answers are made of: Table, Stat, Badge, KeyValue, Chart, Sparkline and BarList for figures,
 * Grid, Section, Callout, Summary, CodeBlock and Steps for layout, Topology (live) and Diagram (drawn) for
 * pictures of a system, and Timeline and IncidentCard for incidents. Media must come from the
 * console's own site (checked before rendering, see format.ts), and the openUrl function is left out: a
 * button only reports an event.
 */

const ChartView = hostView('Chart');
const DiagramView = hostView('Diagram');
const TopologyView = hostView('Topology');
const TimelineView = hostView('Timeline');
const IncidentCardView = hostView('IncidentCard');

const tones = z.enum(['good', 'warn', 'bad', 'neutral']).optional();
type Tone = z.infer<typeof tones>;

const uiTone = (tone: Tone): UiTone => (tone === 'good' ? 'ok' : tone === 'warn' ? 'warn' : tone === 'bad' ? 'bad' : 'neutral');

const toneDot: Record<NonNullable<Tone>, string> = { good: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', neutral: 'bg-line-strong' };

const display = (value: unknown): string => {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value).trim();
};

const cell = z.union([z.string(), z.number(), z.boolean(), z.null()]);

// Repeated templates share a component id. That id alone cannot identify a resolved instance.
function referenceId(context: { componentModel: { id: string }; dataContext: { path: string; explicitIndex?: number } }) {
  const { path, explicitIndex } = context.dataContext;
  return explicitIndex != null || (path && path !== '/') ? '' : context.componentModel.id;
}

const TextApi = {
  name: 'Text',
  schema: z.object({ text: CommonSchemas.DynamicString, variant: z.enum(['caption', 'body']).optional() }),
};

const Text = createComponentImplementation(TextApi, ({ props, context }) => {
  const id = referenceId(context);
  const actionLabel = Array.from(context.surfaceComponents.values).some(c => c.type === 'Button' && c.properties.child === id);
  const choice = useFigureSelection(actionLabel ? '' : id, props.text?.slice(0, 64) ?? '');
  return (
    <div {...figureTarget(choice)} className={props.variant === 'caption' ? 'text-xs text-dim' : 'text-[13px] leading-5 text-fg'}>
      <TextMarkdown markdown={props.text ?? ''} />
    </div>
  );
});

const TableApi = {
  name: 'Table',
  schema: z.object({
    columns: z.array(z.string()).min(1),
    rows: z.array(z.array(cell)),
    caption: CommonSchemas.DynamicString.optional(),
  }),
};

const Table = createComponentImplementation(TableApi, ({ props, context }) => (
  <TableView {...props} componentId={referenceId(context)} />
));

const StatApi = {
  name: 'Stat',
  schema: z.object({
    label: CommonSchemas.DynamicString,
    value: CommonSchemas.DynamicValue,
    unit: CommonSchemas.DynamicString.optional(),
    hint: CommonSchemas.DynamicString.optional(),
    tone: tones,
  }),
};

// The figure itself stays in the text color; its tone is a dot by the label, so a row of figures reads calmly.
const Stat = createComponentImplementation(StatApi, ({ props, context }) => {
  const choice = useFigureSelection(referenceId(context), props.label);
  const hint = props.hint?.trim();
  const { reading, suffix } = statReading(display(props.value), props.unit);
  const tile = (
    <div data-tile tabIndex={hint ? 0 : undefined} {...figureTarget(choice)}
      className="flex min-w-[min(7.5rem,100%)] flex-none [a2ui-basic-row>*>&]:flex-[1_1_8rem] flex-col gap-1 picus-a2ui-card px-3 py-2.5 focus-visible:-outline-offset-2">
      <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
        {props.tone && props.tone !== 'neutral' && <span className={`size-1.5 shrink-0 rounded-full ${toneDot[props.tone]}`} aria-hidden />}
        <span className="min-w-0 [overflow-wrap:anywhere]">{props.label}</span>
        {hint && <Info size={13} aria-hidden className="ml-auto shrink-0 text-dim" />}
      </span>
      <span className="text-[22px] font-semibold leading-7 tracking-tight tabular-nums text-fg [overflow-wrap:anywhere]">
        {reading}
        {suffix && <span className="ml-1 text-[13px] font-normal tracking-normal text-muted">{suffix}</span>}
      </span>
    </div>
  );
  return hint ? (
    <Tooltip content={<span className="whitespace-pre-wrap [overflow-wrap:anywhere]">{hint}</span>}>{tile}</Tooltip>
  ) : tile;
});

const BadgeApi = {
  name: 'Badge',
  schema: z.object({ text: CommonSchemas.DynamicString, tone: tones }),
};

const Badge = createComponentImplementation(BadgeApi, ({ props, context }) => {
  const choice = useFigureSelection(referenceId(context), props.text);
  return <UiBadge {...figureTarget(choice)} className="self-start justify-self-start" tone={uiTone(props.tone)}>{props.text}</UiBadge>;
});

const KeyValueApi = {
  name: 'KeyValue',
  schema: z.object({
    items: z.array(z.object({ label: z.string(), value: cell })),
  }),
};

const KeyValue = createComponentImplementation(KeyValueApi, ({ props, context }) => {
  const { t } = useTranslation('assistant');
  const target = useFigureRows(referenceId(context), t('a2ui.figure.keyValue'), 'items', props.items.map((_, i) => i));
  return (
    <dl {...target.frame} className="m-0 grid grid-cols-[minmax(0,30%)_minmax(0,1fr)] gap-x-4 divide-y divide-line picus-a2ui-card px-3 text-[13px] leading-5 [overflow-wrap:anywhere]">
      {props.items.map((item, index) => (
        <div key={index} {...target.row(index)} className="col-span-full grid grid-cols-subgrid items-baseline py-2">
          <dt className="text-muted">{item.label}</dt>
          <dd className="m-0 text-fg tabular-nums">{formatPercentLiteral(display(item.value)) || '—'}</dd>
        </div>
      ))}
    </dl>
  );
});

const IconApi = {
  name: 'Icon',
  schema: z.object({ name: z.union([z.string(), z.object({ svgPath: z.string() })]) }),
};

const Icon = createComponentImplementation(IconApi, ({ props }) => <IconView name={props.name} />);

const range = z.enum(Object.keys(chartRanges) as [keyof typeof chartRanges, ...(keyof typeof chartRanges)[]]).optional();
const xy = z.union([z.string(), z.number()]);

/** The children a child list resolved to, drawn. */
type Kid = string | { id: string; basePath?: string };
const drawKids = (kids: unknown, buildChild: (id: string, basePath?: string) => ReactNode): ReactNode[] =>
  (Array.isArray(kids) ? (kids as Kid[]) : []).map(kid => (typeof kid === 'string' ? buildChild(kid) : buildChild(kid.id, kid.basePath)));

const ChartApi = {
  name: 'Chart',
  schema: z.object({
    kind: z.enum(chartKinds),
    title: CommonSchemas.DynamicString.optional(),
    unit: z.string().optional(),
    query: z.string().optional(),
    range,
    legend: z.string().optional(),
    items: z.array(z.object({ label: z.string(), value: z.number(), series: z.string().optional() })).optional(),
    value: z.number().optional(),
    points: z.array(z.object({ x: xy, y: xy, value: z.number().optional(), series: z.string().optional(), label: z.string().optional() })).optional(),
    links: z.array(z.object({ from: z.string(), to: z.string(), value: z.number() })).optional(),
  }),
};

const Chart = createComponentImplementation(ChartApi, ({ props, context }) => (
  <SnapshotSlot id={context.componentModel.id} title={props.title}>
    <ChartView {...props} componentId={referenceId(context)} evidence={useContext(EvidenceContext).get(context.componentModel.id)} />
  </SnapshotSlot>
));

const SparklineApi = {
  name: 'Sparkline',
  schema: z.object({
    label: CommonSchemas.DynamicString.optional(),
    query: z.string().optional(),
    range,
    values: z.array(z.number()).optional(),
    unit: z.string().optional(),
    tone: tones,
  }),
};

const Sparkline = createComponentImplementation(SparklineApi, ({ props, context }) => (
  <SnapshotSlot id={context.componentModel.id} title={props.label}>
    <SparklineView {...props} componentId={referenceId(context)} evidence={useContext(EvidenceContext).get(context.componentModel.id)} />
  </SnapshotSlot>
));

const BarListApi = {
  name: 'BarList',
  schema: z.object({
    title: CommonSchemas.DynamicString.optional(),
    unit: z.string().optional(),
    items: z.array(z.object({ label: z.string(), value: z.number(), hint: z.string().optional(), tone: tones })).optional(),
    query: z.string().optional(),
    legend: z.string().optional(),
    range,
    limit: z.number().int().min(1).max(20).optional(),
    max: z.number().positive().optional(),
    tone: tones,
  }),
};

const BarList = createComponentImplementation(BarListApi, ({ props, context }) => (
  <SnapshotSlot id={context.componentModel.id} title={props.title}>
    <BarListView {...props} componentId={referenceId(context)} evidence={useContext(EvidenceContext).get(context.componentModel.id)} />
  </SnapshotSlot>
));

const layoutTones = z.enum(['info', 'good', 'warn', 'bad', 'neutral']).optional();

const GridApi = {
  name: 'Grid',
  schema: z.object({ children: CommonSchemas.ChildList, columns: z.number().int().min(1).max(4).optional() }),
};

const Grid = createComponentImplementation(GridApi, ({ props, buildChild, context }) => {
  const modes = useContext(LayoutContext);
  const mode = modes.get(context.componentModel.id);
  const cells = mode === 'stack' && Array.isArray(props.children)
    ? (props.children as Kid[]).map(child => modes.get(typeof child === 'string' ? child : child.id)) : undefined;
  return <GridView mode={mode} cells={cells} columns={props.columns} kids={drawKids(props.children, buildChild)} />;
});

const SectionApi = {
  name: 'Section',
  schema: z.object({
    title: CommonSchemas.DynamicString,
    subtitle: CommonSchemas.DynamicString.optional(),
    icon: z.string().optional(),
    children: CommonSchemas.ChildList,
  }),
};

const Section = createComponentImplementation(SectionApi, ({ props, buildChild, context }) => (
  <SectionView componentId={referenceId(context)} title={props.title} subtitle={props.subtitle} icon={props.icon} kids={drawKids(props.children, buildChild)} />
));

const CalloutApi = {
  name: 'Callout',
  schema: z.object({ text: CommonSchemas.DynamicString, title: CommonSchemas.DynamicString.optional(), tone: layoutTones }),
};

const Callout = createComponentImplementation(CalloutApi, ({ props, context }) => <CalloutView componentId={referenceId(context)} text={props.text} title={props.title} tone={props.tone} />);

const SummaryApi = {
  name: 'Summary',
  schema: z.object({
    title: CommonSchemas.DynamicString,
    text: CommonSchemas.DynamicString.optional(),
    status: CommonSchemas.DynamicString.optional(),
    tone: layoutTones,
    children: CommonSchemas.ChildList.optional(),
  }),
};

const Summary = createComponentImplementation(SummaryApi, ({ props, buildChild, context }) => (
  <SummaryView componentId={referenceId(context)} compact={useContext(LayoutContext).get(context.componentModel.id) === 'compact'} title={props.title} text={props.text} status={props.status} tone={props.tone} kids={drawKids(props.children, buildChild)} />
));

const CodeBlockApi = {
  name: 'CodeBlock',
  schema: z.object({ code: CommonSchemas.DynamicString, language: z.string().optional(), title: CommonSchemas.DynamicString.optional() }),
};

const CodeBlock = createComponentImplementation(CodeBlockApi, ({ props, context }) => <CodeView componentId={referenceId(context)} code={props.code} language={props.language} title={props.title} />);

const StepsApi = {
  name: 'Steps',
  schema: z.object({
    items: z.array(z.object({ title: z.string(), detail: z.string().optional(), state: z.enum(['done', 'current', 'pending', 'failed']).optional() })),
  }),
};

const Steps = createComponentImplementation(StepsApi, ({ props, context }) => <StepsView componentId={referenceId(context)} items={props.items} />);

const graphStatus = z.enum(['ok', 'warn', 'bad', 'unknown']).optional();

/** Live cards are the only A2UI panels that fetch data while reading a reply. */
function WhenVisible({ children }: { children: ReactNode }) {
  const frame = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === 'undefined');
  useEffect(() => {
    if (visible || !frame.current) return;
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) setVisible(true);
    });
    observer.observe(frame.current);
    return () => observer.disconnect();
  }, [visible]);
  return visible ? children : <div ref={frame} aria-busy className="min-h-24 rounded-xl bg-bg/45" />;
}

const TopologyApi = {
  name: 'Topology',
  schema: z.object({ focus: z.string().optional(), depth: z.number().int().min(1).max(3).optional(), title: z.string().optional() }),
};

const Topology = createComponentImplementation(TopologyApi, ({ props, context }) => <WhenVisible><TopologyView componentId={referenceId(context)} {...props} /></WhenVisible>);

const DiagramApi = {
  name: 'Diagram',
  schema: z.object({
    title: z.string().optional(),
    direction: z.enum(['LR', 'TB']).optional(),
    nodes: z.array(z.object({ id: z.string(), label: z.string(), kind: z.string().optional(), sub: z.string().optional(), group: z.string().optional(), status: graphStatus })),
    edges: z.array(z.object({ from: z.string(), to: z.string(), label: z.string().optional(), dashed: z.boolean().optional(), status: graphStatus })),
  }),
};

const Diagram = createComponentImplementation(DiagramApi, ({ props, context }) => <DiagramView componentId={referenceId(context)} {...props} />);

const TimelineApi = {
  name: 'Timeline',
  schema: z.object({
    title: z.string().optional(),
    incident: z.number().int().positive().optional(),
    limit: z.number().int().min(1).max(50).optional(),
    items: z.array(z.object({ time: z.string(), title: z.string(), detail: z.string().optional(), tone: layoutTones })).optional(),
  }),
};

const Timeline = createComponentImplementation(TimelineApi, ({ props, context }) => props.incident
  ? <WhenVisible><TimelineView componentId={referenceId(context)} {...props} /></WhenVisible>
  : <TimelineView componentId={referenceId(context)} {...props} />);

const IncidentCardApi = {
  name: 'IncidentCard',
  schema: z.object({ incident: z.number().int().positive() }),
};

const IncidentCard = createComponentImplementation(IncidentCardApi, ({ props, context }) => <WhenVisible><IncidentCardView componentId={referenceId(context)} incident={props.incident} /></WhenVisible>);

const OpsView = createComponentImplementation({
  name: 'OpsView',
  schema: z.object({ kind: z.enum(operationKinds), source: z.string().regex(/^E[1-9]\d*$/), title: z.string().optional() }),
}, ({ props, context }) => <OperationView {...props} componentId={referenceId(context)} />);

const own: ReactCatalogComponent[] = [
  Text, Table, Stat, Badge, KeyValue, Icon, Chart, Sparkline, BarList, Grid, Section, Callout, Summary, CodeBlock, Steps, Topology, Diagram, Timeline, IncidentCard, OpsView,
];
const functions = BASIC_FUNCTIONS.filter(f => f.name !== 'openUrl');
export const assistantCatalog = new Catalog<ReactCatalogComponent>(catalogId, '1.0', own, functions);
