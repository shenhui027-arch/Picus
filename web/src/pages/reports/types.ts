import type { ChartKind, ChartPalette, ResolvedField } from '../../ui/chart/chartData';
import type { EvidenceScope } from '../investigate/RcaEvidence';
export type { ChartKind, ChartPalette, ResolvedComparison, ResolvedField, ChartSeries, ChartCategory, ChartThresholdLine, ChartSlice, ChartPoint, ChartSankeyLink, ChartHighlight, ChartBlockData } from '../../ui/chart/chartData';
export type PageKind = 'investigation' | 'inspection' | 'brief' | 'conversation' | 'postmortem';
export type PageTab = 'all' | PageKind;
export type PageVisibility = 'private' | 'platform';
export type BlockWidth = 'full' | 'half' | 'two-thirds' | 'one-third';
export type TemplateCategory = 'incident' | 'analysis' | 'periodic' | 'chart';
export type TemplateScope = 'personal' | 'platform';
export type TemplateTheme = 'auto' | 'editorial' | 'executive' | 'compact' | 'technical';

export interface TemplateSection {
  number: string;
  title?: string;
  title_key?: string;
  block_keys: string[];
}

export type BlockType =
  | 'stats'
  | 'ranking'
  | 'timeline'
  | 'sparkline'
  | 'topology'
  | 'evidence'
  | 'checklist'
  | 'kv'
  | 'table'
  | 'text'
  | 'callout'
  | 'scorecard'
  | 'comparison'
  | 'action_list'
  | 'waterfall'
  | 'log_excerpt'
  | 'chart'
  | 'visual_canvas'
  | 'compare_card'
  | 'what_if';

export interface Interpolation {
  at?: string;
  ref: string;
  pick: string;
  value: number;
  unit?: string;
  format: string;
  text: string;
  /** UTF-8 byte offsets in the resolved string. */
  start: number;
  end: number;
}

export interface SnapshotSource {
  ref: string;
  kind: string;
  min_role: string;
  meta?: {
    kind?: 'historical' | 'reference' | 'show_ui';
    provenance?: {
      origin: 'model' | 'scenario' | 'query' | 'source' | 'derived' | 'operation' | 'ranking' | 'unknown';
      verification: 'unverified' | 'verified' | 'unknown';
      evidence_ref?: string;
      original_count: number;
      displayed_count: number;
      unit_unverified?: boolean;
    };
    captured_at?: string;
    title?: string;
    datasource?: string;
    query?: string;
    window_start?: string;
    window_end?: string;
    step_seconds?: number;
    samples?: number;
    fetched_at?: string;
  };
  source_type?: string;
  source_id?: number;
  step_id?: number;
  owner_id?: number | null;
}

export interface SnapshotWarning {
  at: string;
  code: string;
  hint?: string;
}

export interface RelatedPage {
  kind: 'investigation' | 'postmortem' | string;
  page_id: number;
}

export interface ResolvedHeader {
  title: string;
  title_key?: string;
  summary?: string;
  summary_key?: string;
  verdict?: 'root_cause' | 'no_fault' | 'inconclusive';
  gap_count?: number;
  points?: string[];
  tone?: 'ok' | 'warn' | 'bad' | 'info' | string;
  refs?: string[];
  badges?: ResolvedField[];
  interpolations?: Interpolation[];
  impact?: string;
  recommendations?: { text: string; kind?: string; owner?: string; due?: string }[];
  period?: { start: string; end: string };
  report_no?: string;
  generated_at?: string;
  generated_by?: string;
  confirmed_by?: string;
  confirmed_at?: string;
  classification?: string;
  review?: 'draft' | 'confirmed' | string;
  footer_key?: string;
  related?: RelatedPage[];
}

export interface ResolvedBlock {
  type: BlockType;
  key: string;
  title?: string;
  title_key?: string;
  title_params?: Record<string, string>;
  width: BlockWidth;
  fold?: boolean;
  cover?: boolean;
  hidden?: boolean;
  section?: string;
  refs?: string[];
  data?: unknown;
  state: string;
  truncated?: boolean;
  interpolations?: Interpolation[];
  takeaway?: string;
  subject?: { object?: string; metric?: string; window?: string };
}

export interface PageSnapshot {
  timezone?: string;
  theme?: TemplateTheme;
  layout_preset?: string;
  header: ResolvedHeader;
  blocks: ResolvedBlock[];
  sources: SnapshotSource[];
  warnings?: SnapshotWarning[];
}

export interface CoverBlock {
  key: string;
  type: BlockType;
  kind?: ChartKind | string;
  title?: string;
  title_key?: string;
  title_params?: Record<string, string>;
  state: string;
  data?: unknown;
  truncated?: boolean;
}

export interface PageSummary {
  id: number;
  kind: PageKind;
  source_type: string;
  source_id: number;
  owner_id: number | null;
  visibility: PageVisibility;
  language: string;
  title: string;
  title_key?: string;
  summary: string;
  summary_key?: string;
  object: string;
  status: string;
  current_version: number;
  mode?: 'algorithm_only';
  updated_at: string;
  path: string;
  open_path: string;
  cover: CoverBlock[] | null;
  partial: boolean;
  can_manage_visibility: boolean;
  can_delete: boolean;
  template_key?: string;
  template_title?: string;
  template_title_key?: string;
  related?: RelatedPage[];
}

export interface GalleryResult {
  items: PageSummary[];
  counts: Record<PageTab, number>;
  total: number;
  page: number;
  page_size: number;
}

export interface PageDetail extends PageSummary {
  display_title?: string;
  brief_series?: boolean;
  version: number;
  version_path: string;
  template_key?: string;
  template_title?: string;
  template_title_key?: string;
  template_version?: number;
  published_at: string;
  snapshot: PageSnapshot;
}

export interface SlotSource {
  kind: string;
  pick: string;
}

export interface TemplateSlot {
  key: string;
  label?: string;
  label_key?: string;
  required: boolean;
  sources: SlotSource[];
}

export interface TemplateBlock {
  key: string;
  type: BlockType;
  kind?: ChartKind | string;
  title?: string;
  title_key?: string;
  palette?: ChartPalette;
  orientation?: 'horizontal' | 'vertical';
  width: BlockWidth;
  fold?: boolean;
  columns?: string[];
  unit?: string;
  slots: string[] | null;
  optional_slots?: string[];
}

export interface PageTemplate {
  key: string;
  version: number;
  title: string;
  purpose?: string;
  notes?: string;
  theme?: TemplateTheme;
  layout_preset?: string;
  entrypoints: string[];
  skills: string[];
  slots: TemplateSlot[];
  blocks: TemplateBlock[];
  cover: string[];
  example: boolean;
  assistant_eligible?: boolean;
  category?: TemplateCategory | string;
  sections?: TemplateSection[];
  hidden?: boolean;
}

export interface PersonalTemplate {
  key: string;
  name: string;
  template_key: string;
  template_version: number;
  bindings: Record<string, SlotSource>;
  created_at: string;
}

export interface CustomTemplateLayoutSpec {
  layout_preset?: string;
  blocks: TemplateBlock[];
  sections?: TemplateSection[];
  cover?: string[];
  slots?: TemplateSlot[];
}

export interface CustomTemplate {
  id: number;
  key: string;
  name: string;
  description: string;
  category: TemplateCategory | string;
  scope: TemplateScope;
  theme: TemplateTheme;
  base_template_key?: string;
  template_key: string;
  template_version: number;
  layout_spec?: CustomTemplateLayoutSpec;
  bindings: Record<string, SlotSource>;
  owner_id: number;
  assistant_eligible: boolean;
  can_edit: boolean;
  can_delete: boolean;
  created_at: string;
  updated_at: string;
}

export interface BlockEditWindow {
  from_ms: number;
  to_ms: number;
}

export interface BlockEditSort {
  field: string;
  desc: boolean;
}

export interface BlockEdit {
  key: string;
  title?: string;
  takeaway?: string;
  width?: BlockWidth;
  kind?: ChartKind | string;
  series?: number[];
  window?: BlockEditWindow;
  sort?: BlockEditSort;
  before?: string;
  after?: string;
  hidden?: boolean;
  section?: string;
}

export interface RevisePageBlocksInput {
  version: number;
  edits?: BlockEdit[];
  order?: string[];
}

/* ---------- Native Frozen GenUI block payloads (v0.1.6 / #836) ---------- */

export interface VisualCanvasBlockData {
  kind?: 'visual_canvas';
  title?: string;
  subtitle?: string;
  caption?: string;
  html?: string;
  css?: string;
  svg?: string;
  script?: string;
  height?: number;
  aspect_ratio?: string;
  data_binding?: Record<string, string>;
  summary_notes?: { field: string; value: string }[];
  columns?: TableColumn[];
  rows?: Record<string, unknown>[];
  total?: number;
  figure?: Record<string, unknown>;
}

export interface CompareCardItem {
  label: string;
  left?: unknown;
  right?: unknown;
  left_display?: unknown;
  right_display?: unknown;
  delta?: string | number | null;
  unit?: string;
  tone?: 'ok' | 'warn' | 'bad' | 'info' | 'neutral' | string;
}

export interface CompareCardBlockData {
  kind?: 'compare_card';
  title?: string;
  subtitle?: string;
  summary?: string;
  left_label?: string;
  right_label?: string;
  items?: CompareCardItem[];
  columns?: TableColumn[];
  rows?: Record<string, unknown>[];
  total?: number;
  figure?: Record<string, unknown>;
}

export interface WhatIfControlItem {
  key: string;
  label: string;
  value: number | null;
  display?: string | number | null;
  unit?: string;
  min?: number;
  max?: number;
  step?: number;
  changed?: boolean;
  baseline_value?: number | null;
  baseline_display?: string | number | null;
}

export interface WhatIfMetricItem {
  label: string;
  expr?: string;
  value: number | null;
  display?: string | number | null;
  unit?: string;
  warn_at?: number;
  bad_at?: number;
  max?: number;
  invert_tone?: boolean;
  baseline_value?: number | null;
  baseline_display?: string | number | null;
}

export interface WhatIfScenario {
  controls?: WhatIfControlItem[];
  metrics?: WhatIfMetricItem[];
}

export interface WhatIfBlockData {
  kind?: 'what_if';
  title?: string;
  subtitle?: string;
  note?: string;
  assumption_source?: 'original_reply' | 'user_adjusted' | string;
  assumption_note?: string;
  assumption_note_key?: string;
  step_id?: number;
  component_id?: string;
  baseline?: WhatIfScenario;
  adjusted?: WhatIfScenario;
  columns?: TableColumn[];
  rows?: Record<string, unknown>[];
  total?: number;
  figure?: Record<string, unknown>;
}

/* ---------- Per-block resolved data payloads ---------- */

export interface StatsBlockData {
  items?: ResolvedField[];
}

export interface CalloutBlockData {
  tone?: 'ok' | 'warn' | 'bad' | 'info' | string;
  points?: string[];
}

export interface KvPair {
  key?: string;
  label_key?: string;
  text?: string;
  field?: ResolvedField;
}

export interface KvBlockData {
  pairs?: KvPair[];
}

export interface ChecklistItem {
  text?: string;
  label_key?: string;
  label_params?: Record<string, unknown>;
  result: 'pass' | 'fail' | 'unknown' | string;
  refs?: string[];
}

export interface ChecklistBlockData {
  items?: ChecklistItem[];
}

export interface TextBlockData {
  body?: string;
}

export interface ComparisonItem {
  label?: string;
  label_key?: string;
  direction: 'lower_better' | 'higher_better' | 'neutral' | string;
  before: ResolvedField;
  after: ResolvedField;
  delta?: number;
  change?: number;
  tone?: 'ok' | 'bad' | 'info' | string;
  state: string;
}

export interface ComparisonBlockData {
  items?: ComparisonItem[];
}

export interface ActionItem {
  kind: 'read_only' | 'approval' | 'manual' | string;
  title: string;
  refs?: string[];
  command?: string;
  request_id?: number;
  path?: string;
}

export interface ActionListBlockData {
  items?: ActionItem[];
}

export interface ScorecardDimension {
  key: string;
  passed: number;
  judged: number;
  unknown: number;
  score: number | null;
}

export interface ScorecardDeduction {
  key: string;
  count: number;
}

export interface ScorecardBlockData {
  score: number | null;
  dimensions?: ScorecardDimension[];
  coverage?: {
    passed?: number;
    judged?: number;
    unknown?: number;
    scanned?: number;
    devices?: number;
    covered_devices?: number;
  };
  deductions?: ScorecardDeduction[];
}

export interface EvidenceRowData {
  ref: string;
  refs?: string[];
  count?: number;
  tool: string;
  finding?: string;
  finding_key?: string;
  finding_params?: Record<string, unknown>;
  summary?: string;
  observation?: ResolvedField;
  observed_counts?: Record<string, number>;
  state: 'ok' | 'normal' | 'empty' | 'abnormal' | 'unknown' | 'error' | string;
}

export interface EvidenceBlockData {
  rows?: EvidenceRowData[];
  counts?: Record<string, number>;
  total?: number;
}

export interface TableColumn {
  key: string;
  label?: string;
}

export interface TableBlockData {
  figure?: unknown;
  columns?: TableColumn[];
  rows?: Record<string, unknown>[];
  total?: number;
}

export interface RcaSupportItem {
  signal?: string;
  text?: string;
  trace_ids?: string[];
  template_ids?: string[];
  query?: string;
}

export interface RcaCandidateItem {
  rca_messages?: import('../investigate/rcaMessages').CandidateMessages;
  id?: string;
  object?: string;
  kind?: string;
  ranks?: Record<string, number | null | undefined>;
  neutral_signals?: string[];
  supports?: (RcaSupportItem | string)[];
  against?: (RcaSupportItem | string)[];
  onset?: { start?: string; end?: string; metric?: string };
  first_failure?: { service?: string; operation?: string; peer?: string };
  change?: { kind?: string; what?: string; at?: string; detail?: string };
  coverage?: number;
  bar?: number | null;
  status?: 'adopted' | 'excluded' | 'undecided' | string;
  reason?: string;
  refs?: string[];
}

export interface ValueRankingItem {
  label: string;
  value: number;
  unit?: string;
  labels?: Record<string, string>;
  id?: string;
  service?: string;
  level?: string;
}

export interface RankingBlockData extends EvidenceScope {
  verdict?: string;
  alert_metric?: string;
  observed_metrics?: string[];
  missing_metrics?: string[];
  baseline_minutes?: number;
  baseline_required_minutes?: number;
  tentative?: boolean;
  note?: string;
  blind_spots?: string[];
  affected?: string[];
  items?: (RcaCandidateItem | ValueRankingItem)[];
  total?: number;
}

export interface TimelineEvent {
  at: number;
  kind: string;
  phase?: 'onset' | 'detect' | 'diagnose' | 'mitigate' | 'recover' | 'review' | string;
  source?: string;
  label?: string;
  label_key?: string;
  label_params?: Record<string, unknown>;
  ref?: string;
  index?: number;
}

export interface TimelineBlockData {
  events?: TimelineEvent[];
  total?: number;
  omitted?: number;
}

export interface TopologyNodeCard {
  id: string | number;
  name: string;
  kind?: string;
  status?: string;
  presence?: unknown;
  subtype?: string;
  hops?: number;
  highlight?: boolean;
}

export interface TopologyEdgeLink {
  from: string;
  to: string;
  relation?: string;
  state?: string;
}

export interface TopologyBlockData {
  center?: string;
  nodes?: TopologyNodeCard[];
  edges?: TopologyEdgeLink[];
  path?: string;
}

export interface WaterfallSpanRow {
  span_id?: string;
  parent_id?: string;
  service?: string;
  operation?: string;
  kind?: string;
  offset_ms?: number;
  duration_ms: number;
  clock_skew_ms?: number;
  status?: string;
  status_message?: string;
  attributes?: Record<string, unknown>;
  highlight?: boolean;
  // For pick === 'ranges'
  id?: string | number;
  label?: string;
  start?: number;
  end?: number;
}

export interface WaterfallBlockData {
  pick?: 'spans' | 'ranges' | string;
  trace_id?: string;
  start?: number;
  duration_ms?: number;
  environment?: string;
  partial?: boolean;
  path?: string;
  rows?: WaterfallSpanRow[];
  total?: number;
}

export interface LogExcerptLine {
  index: number;
  line?: string;
  at?: number;
  level?: string;
  service?: string;
  host?: string;
  trace_id?: string;
  highlight?: string;
}

export interface LogExcerptBlockData {
  lines?: LogExcerptLine[];
  total?: number;
}

export interface PanelExportMeta {
  reportId?: number;
  reportTitle?: string;
  object?: string;
  version?: number;
  timezone?: string;
  sourceSummary?: string;
}

/* ---------- Batch 5: Version diff, subscription, and export ---------- */

export interface DiffHeader extends ResolvedHeader {
  object?: string;
  status: string;
}

export interface HeaderDiff {
  before: DiffHeader;
  after: DiffHeader;
}

export type BlockChangeKind = 'added' | 'removed' | 'moved' | 'changed';

export interface DiffBlock extends ResolvedBlock {
  provenance?: NonNullable<SnapshotSource['meta']>['provenance'];
}

export interface BlockChange {
  key: string;
  changes: BlockChangeKind[];
  before?: DiffBlock;
  after?: DiffBlock;
  before_index?: number;
  after_index?: number;
}

export interface VersionDiff {
  partial?: boolean;
  from: number;
  to: number;
  before_path?: string;
  after_path?: string;
  header?: HeaderDiff;
  blocks: BlockChange[];
}

export interface PageSubscription {
  subscribed: boolean;
  target_status: 'ready' | 'missing_target' | string;
}

export interface VersionExport {
  partial?: boolean;
  id: number;
  version: number;
  published_at?: string;
  exported_at: string;
  timezone: string;
  language: string;
  status: string;
  object?: string;
  /** Current (migrated) template key; absent for pages published without a template. */
  template_key?: string;
  snapshot: PageSnapshot;
}
