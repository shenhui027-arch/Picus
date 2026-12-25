import type {
  BlockType,
  BlockWidth,
  ChartKind,
  CustomTemplate,
  CustomTemplateLayoutSpec,
  PageTemplate,
  SlotSource,
  TemplateBlock,
  TemplateCategory,
  TemplateScope,
  TemplateSection,
  TemplateSlot,
  TemplateTheme,
} from './types';
import { customTemplateToPageTemplate } from './templatePreview';

export const MAX_STUDIO_BLOCKS = 24;
export const MAX_STUDIO_COVER = 12;
export const MAX_STUDIO_SECTIONS = 12;

export interface PaletteItem {
  id: string;
  type: BlockType;
  kind?: ChartKind;
  defaultWidth: BlockWidth;
  labelKey: string;
  defaultTitleKey: string;
  keyPrefix: string;
  category: 'metric' | 'visual' | 'narrative' | 'genui';
}

export const STUDIO_PALETTE: readonly PaletteItem[] = [
  {
    id: 'stats',
    type: 'stats',
    defaultWidth: 'half',
    labelKey: 'studio.palette.stats',
    defaultTitleKey: 'blocks.defaultTitle.stats',
    keyPrefix: 'kpi',
    category: 'metric',
  },
  {
    id: 'chart-line',
    type: 'chart',
    kind: 'line',
    defaultWidth: 'two-thirds',
    labelKey: 'studio.palette.timeSeries',
    defaultTitleKey: 'studio.palette.timeSeries',
    keyPrefix: 'trend',
    category: 'visual',
  },
  {
    id: 'chart-bar',
    type: 'chart',
    kind: 'bar',
    defaultWidth: 'half',
    labelKey: 'studio.palette.comparisonChart',
    defaultTitleKey: 'studio.palette.comparisonChart',
    keyPrefix: 'compare_chart',
    category: 'visual',
  },
  {
    id: 'topology',
    type: 'topology',
    defaultWidth: 'half',
    labelKey: 'studio.palette.topology',
    defaultTitleKey: 'blocks.defaultTitle.topology',
    keyPrefix: 'topology',
    category: 'visual',
  },
  {
    id: 'evidence',
    type: 'evidence',
    defaultWidth: 'full',
    labelKey: 'studio.palette.evidence',
    defaultTitleKey: 'blocks.defaultTitle.evidence',
    keyPrefix: 'evidence',
    category: 'metric',
  },
  {
    id: 'checklist',
    type: 'checklist',
    defaultWidth: 'half',
    labelKey: 'studio.palette.checklist',
    defaultTitleKey: 'blocks.defaultTitle.checklist',
    keyPrefix: 'checklist',
    category: 'narrative',
  },
  {
    id: 'timeline',
    type: 'timeline',
    defaultWidth: 'full',
    labelKey: 'studio.palette.timeline',
    defaultTitleKey: 'blocks.defaultTitle.timeline',
    keyPrefix: 'timeline',
    category: 'narrative',
  },
  {
    id: 'callout',
    type: 'callout',
    defaultWidth: 'full',
    labelKey: 'studio.palette.callout',
    defaultTitleKey: 'blocks.defaultTitle.callout',
    keyPrefix: 'callout',
    category: 'narrative',
  },
  {
    id: 'text',
    type: 'text',
    defaultWidth: 'half',
    labelKey: 'studio.palette.markdownNote',
    defaultTitleKey: 'blocks.defaultTitle.text',
    keyPrefix: 'note',
    category: 'narrative',
  },
  {
    id: 'visual_canvas',
    type: 'visual_canvas',
    defaultWidth: 'full',
    labelKey: 'studio.palette.visualCanvas',
    defaultTitleKey: 'blocks.defaultTitle.visual_canvas',
    keyPrefix: 'canvas',
    category: 'genui',
  },
  {
    id: 'compare_card',
    type: 'compare_card',
    defaultWidth: 'half',
    labelKey: 'studio.palette.compareCard',
    defaultTitleKey: 'blocks.defaultTitle.compare_card',
    keyPrefix: 'compare',
    category: 'genui',
  },
  {
    id: 'what_if',
    type: 'what_if',
    defaultWidth: 'half',
    labelKey: 'studio.palette.whatIf',
    defaultTitleKey: 'blocks.defaultTitle.what_if',
    keyPrefix: 'whatif',
    category: 'genui',
  },
];

export const STUDIO_THEMES: { value: TemplateTheme; labelKey: string; swatchClass: string }[] = [
  { value: 'auto', labelKey: 'studio.themes.auto', swatchClass: 'bg-panel-2 border-line-strong' },
  { value: 'editorial', labelKey: 'studio.themes.editorial', swatchClass: 'bg-panel border-accent/60' },
  { value: 'executive', labelKey: 'studio.themes.executive', swatchClass: 'bg-accent-soft border-accent-fg' },
  { value: 'compact', labelKey: 'studio.themes.compact', swatchClass: 'bg-field border-line-strong' },
  { value: 'technical', labelKey: 'studio.themes.technical', swatchClass: 'bg-code-bg border-info/60' },
];

export const STUDIO_CATEGORIES: TemplateCategory[] = ['incident', 'analysis', 'periodic', 'chart'];

export const STUDIO_WIDTHS: { value: BlockWidth; labelKey: string; colSpanClass: string }[] = [
  { value: 'one-third', labelKey: 'canvasEdit.widthOneThird', colSpanClass: 'col-span-12 md:col-span-4' },
  { value: 'half', labelKey: 'canvasEdit.widthHalf', colSpanClass: 'col-span-12 md:col-span-6' },
  { value: 'two-thirds', labelKey: 'canvasEdit.widthTwoThirds', colSpanClass: 'col-span-12 md:col-span-8' },
  { value: 'full', labelKey: 'canvasEdit.widthFull', colSpanClass: 'col-span-12' },
];

export const STUDIO_CHART_KINDS: ChartKind[] = [
  'line',
  'area',
  'bar',
  'stacked_bar',
  'pie',
  'donut',
  'gauge',
  'progress',
  'heatmap',
];

export interface StudioSectionDraft {
  id: string;
  title: string;
  titleKey?: string;
}

export interface StudioBlockDraft extends TemplateBlock {
  sectionId?: string;
}

export interface StudioDraft {
  editingId: number | null;
  name: string;
  description: string;
  category: TemplateCategory;
  scope: TemplateScope;
  theme: TemplateTheme;
  layoutPreset: string;
  baseTemplateKey?: string;
  blocks: StudioBlockDraft[];
  sections: StudioSectionDraft[];
  cover: string[];
  slots: TemplateSlot[];
  bindings: Record<string, SlotSource>;
}

export function generateUniqueBlockKey(prefix: string, existing: Iterable<string>): string {
  const clean = prefix.toLowerCase().replace(/[^a-z0-9_-]/g, '_').replace(/^[^a-z0-9]+/, '') || 'block';
  const used = new Set(existing);
  if (!used.has(clean)) return clean;
  let seq = 2;
  while (used.has(`${clean}_${seq}`)) seq += 1;
  return `${clean}_${seq}`;
}

export function createBlankStudioDraft(defaultTitles: {
  callout: string;
  stats: string;
  trend: string;
}): StudioDraft {
  return {
    editingId: null,
    name: '',
    description: '',
    category: 'analysis',
    scope: 'personal',
    theme: 'auto',
    layoutPreset: 'standard',
    blocks: [
      {
        key: 'summary',
        type: 'callout',
        title: defaultTitles.callout,
        width: 'full',
        slots: [],
      },
      {
        key: 'kpi',
        type: 'stats',
        title: defaultTitles.stats,
        width: 'half',
        slots: [],
      },
      {
        key: 'trend',
        type: 'chart',
        kind: 'line',
        title: defaultTitles.trend,
        width: 'half',
        slots: [],
      },
    ],
    sections: [],
    cover: ['kpi', 'trend'],
    slots: [],
    bindings: {},
  };
}

export function draftFromCustomTemplate(
  ct: CustomTemplate,
  presets: PageTemplate[],
  resolveSectionTitle: (sec: TemplateSection, idx: number) => string,
): StudioDraft {
  const projected = customTemplateToPageTemplate(ct, presets);
  const spec = ct.layout_spec;
  const rawSections = spec?.sections ?? projected?.sections ?? [];
  const blockToSection = new Map<string, string>();
  const sections: StudioSectionDraft[] = rawSections.map((sec, idx) => {
    const id = sec.number || String(idx + 1);
    for (const bk of sec.block_keys ?? []) blockToSection.set(bk, id);
    return {
      id,
      title: sec.title || resolveSectionTitle(sec, idx),
      titleKey: sec.title ? undefined : sec.title_key,
    };
  });

  const rawBlocks = spec?.blocks ?? projected?.blocks ?? [];
  const blocks: StudioBlockDraft[] = rawBlocks.map(blk => ({
    ...blk,
    slots: blk.slots ?? [],
    optional_slots: blk.optional_slots ? [...blk.optional_slots] : undefined,
    columns: blk.columns ? [...blk.columns] : undefined,
    sectionId: blockToSection.get(blk.key),
  }));

  const category = (STUDIO_CATEGORIES as readonly string[]).includes(ct.category)
    ? (ct.category as TemplateCategory)
    : 'analysis';

  return {
    editingId: ct.id,
    name: ct.name,
    description: ct.description ?? '',
    category,
    scope: ct.scope === 'platform' ? 'platform' : 'personal',
    theme: ct.theme ?? 'auto',
    layoutPreset: spec?.layout_preset ?? projected?.layout_preset ?? 'standard',
    baseTemplateKey: ct.base_template_key || ct.template_key,
    blocks,
    sections,
    cover: [...(spec?.cover ?? projected?.cover ?? [])],
    slots: [...(spec?.slots ?? projected?.slots ?? [])],
    bindings: { ...(ct.bindings ?? {}) },
  };
}

export function validateStudioDraft(draft: StudioDraft): string | null {
  const name = draft.name.trim();
  if (!name) return 'studio.validation.nameRequired';
  if (name.length > 80) return 'studio.validation.nameTooLong';
  if (/[<>]/.test(name)) return 'studio.validation.invalidChars';
  const desc = draft.description.trim();
  if (desc.length > 400) return 'studio.validation.descriptionTooLong';
  if (/[<>]/.test(desc)) return 'studio.validation.invalidChars';
  if (draft.blocks.length === 0 || draft.blocks.length > MAX_STUDIO_BLOCKS) {
    return 'studio.validation.blocksRange';
  }
  for (const blk of draft.blocks) {
    if (blk.title && (blk.title.trim().length > 48 || /[<>]/.test(blk.title))) {
      return 'studio.validation.blockTitleInvalid';
    }
  }
  if (draft.cover.length > MAX_STUDIO_COVER) {
    return 'studio.validation.coverLimit';
  }
  return null;
}

export function buildLayoutSpecFromDraft(draft: StudioDraft): CustomTemplateLayoutSpec {
  const blockKeys = new Set(draft.blocks.map(b => b.key));
  const blocks: TemplateBlock[] = draft.blocks.map(({ sectionId: _sec, ...rest }) => ({
    key: rest.key,
    type: rest.type,
    ...(rest.type === 'chart' && rest.kind ? { kind: rest.kind } : {}),
    ...(rest.title?.trim() ? { title: rest.title.trim() } : {}),
    ...(!rest.title?.trim() && rest.title_key ? { title_key: rest.title_key } : {}),
    ...(rest.type === 'chart' && rest.palette ? { palette: rest.palette } : {}),
    ...(rest.type === 'chart' && rest.orientation ? { orientation: rest.orientation } : {}),
    width: rest.width || 'full',
    ...(rest.fold ? { fold: true } : {}),
    ...(rest.columns?.length ? { columns: rest.columns } : {}),
    ...(rest.unit ? { unit: rest.unit } : {}),
    slots: rest.slots ?? [],
    ...(rest.optional_slots?.length ? { optional_slots: rest.optional_slots } : {}),
  }));

  const sections: TemplateSection[] = [];
  draft.sections.forEach((sec, idx) => {
    const assigned = draft.blocks.filter(b => b.sectionId === sec.id).map(b => b.key);
    if (!sec.title.trim() && !sec.titleKey) return;
    sections.push({
      number: String(idx + 1),
      ...(sec.title.trim() ? { title: sec.title.trim() } : {}),
      ...(!sec.title.trim() && sec.titleKey ? { title_key: sec.titleKey } : {}),
      block_keys: assigned,
    });
  });

  const cover = draft.cover.filter(k => blockKeys.has(k)).slice(0, MAX_STUDIO_COVER);

  return {
    layout_preset: draft.layoutPreset || 'standard',
    blocks,
    ...(sections.length > 0 ? { sections } : {}),
    ...(cover.length > 0 ? { cover } : {}),
    ...(draft.slots.length > 0 ? { slots: draft.slots } : {}),
  };
}

export function draftToPreviewTemplate(draft: StudioDraft, fallbackTitle: string): PageTemplate {
  const spec = buildLayoutSpecFromDraft(draft);
  return {
    key: draft.editingId ? `custom:${draft.editingId}` : 'custom:draft',
    version: 1,
    title: draft.name.trim() || fallbackTitle,
    purpose: draft.description.trim() || undefined,
    category: draft.category,
    theme: draft.theme,
    layout_preset: spec.layout_preset,
    entrypoints: ['assistant', 'manual_workflow'],
    skills: [],
    slots: spec.slots ?? [],
    blocks: spec.blocks,
    sections: spec.sections,
    cover: spec.cover ?? [],
    example: true,
    assistant_eligible: true,
  };
}
