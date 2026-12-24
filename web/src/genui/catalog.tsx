import { createComponentImplementation, type ReactCatalogComponent } from '@a2ui/react';
import { Catalog } from '@a2ui/web_core';
import { BASIC_FUNCTIONS, ColumnApi, ListApi, RowApi } from '@a2ui/web_core/catalogs/basic/v1';
import { CommonSchemas } from '@a2ui/web_core/v1_0';
import { z } from 'zod';
import { Badge as UiBadge, type Tone as UiTone } from '../ui/Badge';
import { useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { TextMarkdown } from './markdown';
import { figureTarget } from './figureTarget';
import { useFigureSelection } from './useFigureSelection';
import { OperationView } from './OperationView';
import { operationKinds } from './OperationFigure';
import { TableView } from './TableView';
import { FlowRow } from './FlowRow';
import { chartRanges, EvidenceContext, SnapshotSlot, SourceNote } from './evidence';
import { chartKinds, hostView } from './host';
import { BarList as BarListView, Sparkline as SparklineView } from './figures';
import { CalloutView, CodeView, ReadingFlow, SectionView, StepsView, SummaryView } from './layout';
import { IconView } from './icons';
import { actionIntents, catalogId } from './format';
import { KeyValueView, StatView } from './ScalarViews';
import { diagramSchema } from './diagramData';
import { ActionBarView, CompareCardView, ViewSwitchView, WhatIfView } from './InteractiveViews';
import { VisualCanvasView } from './VisualCanvasView';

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
    title: CommonSchemas.DynamicString.optional(),
    caption: CommonSchemas.DynamicString.optional(),
  }),
};

const Table = createComponentImplementation(TableApi, ({ props, context }) => {
  const componentId = referenceId(context);
  return <div className="flex min-w-0 flex-col gap-1">
    <TableView {...props} componentId={componentId} />
    <SourceNote componentId={componentId} />
  </div>;
});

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

const Stat = createComponentImplementation(StatApi, ({ props, context }) => {
  const componentId = referenceId(context);
  return <StatView componentId={componentId} label={props.label ?? ''} value={props.value} unit={props.unit}
    hint={props.hint} tone={props.tone} source={<SourceNote componentId={componentId} />} />;
});

const BadgeApi = {
  name: 'Badge',
  schema: z.object({ text: CommonSchemas.DynamicString, tone: tones }),
};

const Badge = createComponentImplementation(BadgeApi, ({ props, context }) => {
  const choice = useFigureSelection(referenceId(context), props.text);
  return <UiBadge data-draw-note {...figureTarget(choice)} className="self-start justify-self-start" tone={uiTone(props.tone)}>{props.text}</UiBadge>;
});

const KeyValueApi = {
  name: 'KeyValue',
  schema: z.object({
    items: z.array(z.object({ label: z.string(), value: cell })),
  }),
};

const KeyValue = createComponentImplementation(KeyValueApi, ({ props, context }) => {
  const componentId = referenceId(context);
  return <div className="flex min-w-0 flex-col gap-1">
    <KeyValueView {...props} componentId={componentId} />
    <SourceNote componentId={componentId} />
  </div>;
});

const IconApi = {
  name: 'Icon',
  schema: z.object({ name: z.union([z.string(), z.object({ svgPath: z.string() })]) }),
};

const Icon = createComponentImplementation(IconApi, ({ props }) => <span data-draw-note className="inline-flex"><IconView name={props.name} /></span>);

const range = z.enum(Object.keys(chartRanges) as [keyof typeof chartRanges, ...(keyof typeof chartRanges)[]]).optional();
const xy = z.union([z.string(), z.number()]);

/** The children a child list resolved to, drawn. */
type Kid = string | { id: string; basePath?: string };
const drawKids = (kids: unknown, buildChild: (id: string, basePath?: string) => ReactNode): ReactNode[] =>
  (Array.isArray(kids) ? (kids as Kid[]) : []).map(kid => (typeof kid === 'string' ? buildChild(kid) : buildChild(kid.id, kid.basePath)));

// Keep the SDK's schemas, child resolution and per-instance data paths.
// Explicitly aligned containers and expanded templates need the same turns
// as the automatic grid, even when they arrive in a single update.
function lane(api: typeof RowApi | typeof ColumnApi | typeof ListApi) {
  return createComponentImplementation(api, ({ props, context, buildChild }) => {
    const entries = Array.isArray(props.children) ? props.children as Kid[] : [];
    const weights = entries.map(kid => {
      const id = typeof kid === 'string' ? kid : kid.id;
      const weight = context.surfaceComponents.get(id)?.properties.weight;
      return typeof weight === 'number' ? weight : undefined;
    });
    const list = api.name === 'List';
    const horizontal = api.name === 'Row' || ('direction' in props && props.direction === 'horizontal');
    const justify = 'justify' in props ? props.justify : undefined;
    return <FlowRow className="picus-a2ui-lane" role={list ? 'list' : undefined}
      data-horizontal={horizontal || undefined} weights={weights} kids={drawKids(entries, buildChild)}
      style={{ alignItems: props.align, justifyContent: justify?.replace(/[A-Z]/g, c => '-' + c.toLowerCase()) }} />;
  });
}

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

const Grid = createComponentImplementation(GridApi, ({ props, buildChild, context }) => (
  <ReadingFlow grid columns={props.columns} componentId={context.componentModel.id}
    definitions={context.componentModel.properties.children} kids={drawKids(props.children, buildChild)} />
));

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
  <SectionView componentId={referenceId(context)} title={props.title} subtitle={props.subtitle} icon={props.icon}
    kids={<ReadingFlow componentId={context.componentModel.id} definitions={context.componentModel.properties.children} kids={drawKids(props.children, buildChild)} />} />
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
  <SummaryView componentId={referenceId(context)} title={props.title} text={props.text} status={props.status} tone={props.tone}
    kids={<ReadingFlow componentId={context.componentModel.id} definitions={context.componentModel.properties.children} kids={drawKids(props.children, buildChild)} />} />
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

const DiagramApi = {
  name: 'Diagram',
  schema: diagramSchema,
};

const TopologyApi = {
  name: 'Topology',
  schema: DiagramApi.schema.partial().extend({ focus: z.string().optional(), depth: z.number().int().min(1).max(3).optional() }),
};

const Topology = createComponentImplementation(TopologyApi, ({ props, context }) => props.nodes && props.edges
  ? <DiagramView componentId={referenceId(context)} nodes={props.nodes} edges={props.edges} direction={props.direction} title={props.title} />
  : <WhenVisible><TopologyView componentId={referenceId(context)} {...props} /></WhenVisible>);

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

const ViewSwitchApi = {
  name: 'ViewSwitch',
  schema: z.object({
    title: CommonSchemas.DynamicString.optional(),
    variant: z.enum(['segmented', 'pills']).optional(),
    defaultValue: z.string().min(1).optional(),
    options: z.array(z.object({
      label: CommonSchemas.DynamicString,
      value: z.string().min(1),
      badge: z.string().optional(),
      child: z.string().min(1),
    })).min(2).max(8),
  }),
};

const ViewSwitch = createComponentImplementation(ViewSwitchApi, ({ props, context, buildChild }) => (
  <ViewSwitchView
    componentId={referenceId(context)}
    title={props.title}
    variant={props.variant}
    defaultValue={props.defaultValue}
    options={props.options.map(opt => ({
      ...opt,
      label: typeof opt.label === 'string' ? opt.label : String(opt.label ?? ''),
    }))}
    renderChild={id => buildChild(id)}
  />
));

const CompareCardApi = {
  name: 'CompareCard',
  schema: z.object({
    title: CommonSchemas.DynamicString,
    subtitle: CommonSchemas.DynamicString.optional(),
    leftLabel: z.string().min(1),
    rightLabel: z.string().min(1),
    items: z.array(z.object({
      label: z.string().min(1),
      left: cell,
      right: cell,
      delta: z.string().optional(),
      unit: z.string().optional(),
      tone: tones,
    })).min(1).max(20),
    summary: z.string().optional(),
  }),
};

const CompareCard = createComponentImplementation(CompareCardApi, ({ props, context }) => (
  <CompareCardView
    componentId={referenceId(context)}
    title={props.title ?? ''}
    subtitle={props.subtitle}
    leftLabel={props.leftLabel}
    rightLabel={props.rightLabel}
    items={props.items}
    summary={props.summary}
  />
));

const ActionBarApi = {
  name: 'ActionBar',
  schema: z.object({
    title: CommonSchemas.DynamicString.optional(),
    items: z.array(z.object({
      label: z.string().min(1),
      detail: z.string().optional(),
      icon: z.string().optional(),
      variant: z.enum(['primary', 'default']).optional(),
      action: z.object({
        event: z.object({
          name: z.string().min(1),
          userMessage: CommonSchemas.DynamicString.optional(),
          context: z.record(z.unknown()).optional(),
        }),
      }).optional(),
      intent: z.enum(actionIntents).optional(),
      target: z.string().min(1).optional(),
    })).min(1).max(6),
  }),
};

const ActionBar = createComponentImplementation(ActionBarApi, ({ props, context }) => {
  const rawItems = Array.isArray(context.componentModel.properties.items)
    ? context.componentModel.properties.items
    : [];
  const items = props.items.map((item, index) => {
    const raw = rawItems[index];
    const rawEvent =
      raw && typeof raw === 'object' && 'action' in raw && raw.action && typeof raw.action === 'object' && 'event' in raw.action
        ? (raw.action as { event?: Record<string, unknown> }).event
        : undefined;
    const resolvedMsg = rawEvent?.userMessage !== undefined
      ? context.dataContext.resolveDynamicValue<unknown>(rawEvent.userMessage)
      : undefined;
    const resolvedCtx = rawEvent?.context !== undefined
      ? context.dataContext.resolveDynamicValue<unknown>(rawEvent.context)
      : undefined;
    return {
      label: item.label,
      detail: item.detail,
      icon: item.icon,
      variant: item.variant,
      intent: item.intent,
      target: item.target,
      ...(rawEvent ? {
        action: {
          event: {
            name: typeof rawEvent.name === 'string' ? rawEvent.name : item.label,
            userMessage: typeof resolvedMsg === 'string' ? resolvedMsg : undefined,
            context: resolvedCtx && typeof resolvedCtx === 'object' && !Array.isArray(resolvedCtx)
              ? (resolvedCtx as Record<string, unknown>)
              : undefined,
          },
        },
      } : {}),
    };
  });
  return <ActionBarView componentId={referenceId(context)} title={props.title} items={items} />;
});

const controlKeyPattern = /^[a-zA-Z_][a-zA-Z0-9_]{0,31}$/;

const WhatIfApi = {
  name: 'WhatIf',
  schema: z.object({
    title: CommonSchemas.DynamicString,
    subtitle: CommonSchemas.DynamicString.optional(),
    controls: z.array(z.object({
      key: z.string().regex(controlKeyPattern),
      label: z.string().min(1),
      min: z.number().finite(),
      max: z.number().finite(),
      step: z.number().finite().positive().optional(),
      value: z.number().finite(),
      unit: z.string().optional(),
    })).min(1).max(6),
    metrics: z.array(z.object({
      label: z.string().min(1),
      expr: z.string().min(1).max(256),
      unit: z.string().optional(),
      max: z.number().finite().positive().optional(),
      warnAt: z.number().finite().optional(),
      badAt: z.number().finite().optional(),
      invertTone: z.boolean().optional(),
    })).min(1).max(6),
    note: z.string().optional(),
  }),
};

const WhatIf = createComponentImplementation(WhatIfApi, ({ props, context }) => (
  <WhatIfView
    componentId={referenceId(context)}
    title={props.title ?? ''}
    subtitle={props.subtitle}
    controls={props.controls}
    metrics={props.metrics}
    note={props.note}
  />
));

const VisualCanvasApi = {
  name: 'VisualCanvas',
  schema: z.object({
    title: CommonSchemas.DynamicString,
    subtitle: CommonSchemas.DynamicString.optional(),
    height: z.number().int().min(120).max(640).optional(),
    html: z.string().min(1).max(12000),
    css: z.string().max(6000).optional(),
    script: z.string().max(6000).optional(),
    caption: z.string().optional(),
  }),
};

const VisualCanvas = createComponentImplementation(VisualCanvasApi, ({ props, context }) => (
  <VisualCanvasView
    componentId={referenceId(context)}
    title={props.title ?? ''}
    subtitle={props.subtitle}
    height={props.height}
    html={props.html}
    css={props.css}
    script={props.script}
    caption={props.caption}
  />
));

const own: ReactCatalogComponent[] = [
  lane(ColumnApi), lane(RowApi), lane(ListApi),
  Text, Table, Stat, Badge, KeyValue, Icon, Chart, Sparkline, BarList, Grid, Section, Callout, Summary, CodeBlock, Steps, Topology, Diagram, Timeline, IncidentCard, OpsView,
  ViewSwitch, CompareCard, ActionBar, WhatIf, VisualCanvas,
];
const functions = BASIC_FUNCTIONS.filter(f => f.name !== 'openUrl');
export const assistantCatalog = new Catalog<ReactCatalogComponent>(catalogId, '1.0', own, functions);
