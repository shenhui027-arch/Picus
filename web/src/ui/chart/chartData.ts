export type ChartKind =
  | 'line'
  | 'area'
  | 'bar'
  | 'stacked_bar'
  | 'pie'
  | 'donut'
  | 'heatmap'
  | 'gauge'
  | 'progress'
  | 'scatter'
  | 'sankey';

export type ChartPalette = 'trend' | 'signals' | 'rank' | 'heat' | 'capacity';

export interface ResolvedComparison {
  kind: 'threshold' | 'baseline' | 'previous' | 'target' | string;
  label_key: string;
  ref: string;
  value: number;
  unit?: string;
  delta: number;
  delta_unit?: string;
  direction: 'up' | 'down' | 'flat' | string;
  tone: 'ok' | 'bad' | 'info' | string;
}

export interface ResolvedField {
  label?: string;
  label_key?: string;
  label_params?: Record<string, string>;
  ref: string;
  pick: string;
  of_ref?: string;
  value: string | number | null;
  original_value?: string | number | null;
  unit?: string;
  original_unit?: string;
  polarity?: 'lower_better' | 'higher_better' | 'neutral' | string;
  compare?: ResolvedComparison;
  labels?: Record<string, string>;
  state: string;
}

export interface ChartSeries {
  label: string;
  label_key?: string;
  label_params?: Record<string, string>;
  labels?: Record<string, string>;
  points: [number, number | null][];
  step_ms?: number;
  sampling?: 'irregular';
  original_points?: [number, number | null][];
  unit?: string;
  original_unit?: string;
  axis?: 0 | 1;
  semantic?: 'error' | 'warn' | 'info' | string;
  polarity?: 'lower_better' | 'higher_better' | 'neutral' | string;
  coverage?: {
    queried: [number, number];
    observed: [number, number];
    partial: boolean;
    /** Inclusive source gaps in milliseconds. An empty list confirms continuous source data before thinning. */
    gaps?: [number, number][];
  };
}

export interface ChartCategory {
  label: string;
  key?: string;
  series?: string;
  at?: number;
  value: number;
  original_value?: number;
  original_unit?: string;
  unit?: string;
  semantic?: 'error' | 'warn' | 'info' | string;
}

export interface ChartThresholdLine {
  value: number;
  unit?: string;
  tone?: 'ok' | 'warn' | 'bad' | 'info' | string;
}

export interface ChartSlice {
  label?: string;
  key?: string;
  value: number;
  original_value?: number;
  original_unit?: string;
  unit?: string;
}

export interface ChartPoint {
  x: string | number;
  y: string | number;
  value?: number;
  series?: string;
  label?: string;
}

export interface ChartSankeyLink {
  from: string;
  to: string;
  value: number;
}

export interface ChartHighlight {
  ids?: string[];
  text?: string;
  start?: number;
  end?: number;
}

export interface ChartBlockData {
  window?: [number, number] | { start: string; end: string };
  annotations?: { at: number | string; kind?: string; label?: string }[];
  kind?: ChartKind;
  unit?: string;
  scale?: 'percent_fixed' | string;
  orientation?: 'horizontal' | 'vertical' | string;
  palette?: ChartPalette;
  axis_units?: [string, string];
  time_x?: boolean;
  stack?: boolean;
  threshold?: ResolvedField;
  thresholds?: ChartThresholdLine[];
  highlight?: ChartHighlight;
  coverage?: {
    observed: [number, number];
    total: number;
    partial: number;
  };
  series?: ChartSeries[];
  categories?: ChartCategory[];
  slices?: ChartSlice[];
  field?: ResolvedField;
  points?: ChartPoint[];
  links?: ChartSankeyLink[];
  nodes?: string[];
  explore_url?: string;
}
