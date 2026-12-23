import { createContext, Suspense, useContext, type ComponentType, type ReactNode } from 'react';
import type { chartRanges, Snapshot } from './evidence';

import capabilities from './components.json';
import type { ChartPoint, ChartSankeyLink } from '../ui/chart/chartData';

// Minimal immutable input. No conversation store or report dependency.
export interface Step {
  id: number;
  seq: number;
  kind: string;
  name: string;
  status: string;
  arguments: unknown;
}

/** The host can position a verified panel next to its evidence, without interpreting its arguments. */
export interface AnswerPanel {
  key: string;
  refs: string[];
  content: ReactNode;
}

export type PanelComposer = (panels: AnswerPanel[]) => ReactNode;

type ChartKind = keyof typeof capabilities.charts;
export const chartKinds = Object.keys(capabilities.charts) as [ChartKind, ...ChartKind[]];

export interface ChartItem {
  label: string;
  value: number;
  series?: string;
}

export interface ChartProps {
  kind: (typeof chartKinds)[number];
  title?: string;
  unit?: string;
  query?: string;
  range?: keyof typeof chartRanges;
  legend?: string;
  items?: ChartItem[];
  value?: number;
  points?: ChartPoint[];
  links?: ChartSankeyLink[];
}

export interface TopologyProps {
  componentId?: string;
  focus?: string;
  depth?: number;
  title?: string;
}

export interface DiagramProps {
  componentId?: string;
  title?: string;
  direction?: 'LR' | 'TB';
  nodes: { id: string; label: string; kind?: string; sub?: string; group?: string; status?: 'ok' | 'warn' | 'bad' | 'unknown' }[];
  edges: { from: string; to: string; label?: string; dashed?: boolean; status?: 'ok' | 'warn' | 'bad' | 'unknown' }[];
}

export type TimelineTone = 'good' | 'warn' | 'bad' | 'neutral' | 'info';

export interface TimelineItem {
  time: string;
  title: string;
  detail?: string;
  tone?: TimelineTone;
}

export interface TimelineProps {
  componentId?: string;
  title?: string;
  incident?: number;
  limit?: number;
  items?: TimelineItem[];
}

export interface SurfaceViews {
  Trace: ComponentType<{ traceId: string; at: string }>;
  Chart: ComponentType<ChartProps & { componentId?: string; evidence?: Snapshot }>;
  Topology: ComponentType<TopologyProps>;
  Diagram: ComponentType<DiagramProps>;
  Timeline: ComponentType<TimelineProps>;
  IncidentCard: ComponentType<{ componentId?: string; incident: number }>;
}

export const SurfaceHost = createContext<SurfaceViews | null>(null);

export function hostView<K extends keyof SurfaceViews>(name: K) {
  return function HostView(props: React.ComponentProps<SurfaceViews[K]> & React.Attributes) {
    const View = useContext(SurfaceHost)?.[name] as ComponentType<typeof props> | undefined;
    if (!View) throw new Error('Missing surface adapter: ' + name);
    // A late adapter must never suspend the already visible surface above it.
    return <Suspense fallback={<div aria-busy className="min-h-24 rounded-xl bg-bg/45" />}><View {...props} /></Suspense>;
  };
}
