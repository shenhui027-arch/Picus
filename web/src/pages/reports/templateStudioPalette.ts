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

export const MAX_STUDIO_BLOCKS = 15;
const MAX_STUDIO_TEXT_BLOCKS = 2;
export const MAX_STUDIO_SLOTS = 24;
export const MAX_STUDIO_COVER = 12;
export const MAX_STUDIO_SECTIONS = 12;

export interface PaletteDefaultSlot {
  required: boolean;
  sources: readonly SlotSource[];
}

export interface PaletteItem {
  id: string;
  type: BlockType;
  kind?: ChartKind;
  defaultWidth: BlockWidth;
  labelKey: string;
  defaultTitleKey: string;
  keyPrefix: string;
  category: 'metric' | 'visual' | 'narrative' | 'genui';
  defaultSlot: PaletteDefaultSlot;
}

const WILDCARD_SOURCES: readonly SlotSource[] = [{ kind: '*', pick: '' }];
const SERIES_SOURCES: readonly SlotSource[] = [
  { kind: 'query_promql', pick: 'series' },
  { kind: 'log_stats', pick: 'series' },
];
const SCALAR_SOURCES: readonly SlotSource[] = [
  { kind: 'query_promql', pick: 'value' },
  { kind: 'query_promql', pick: 'series.last' },
  { kind: 'query_logql', pick: 'count' },
  { kind: 'log_stats', pick: 'count' },
];
const FROZEN_GENUI_SOURCES: readonly SlotSource[] = [{ kind: 'show_ui', pick: 'frozen' }];

export function defaultSourcesForChartKind(kind: ChartKind): SlotSource[] {
  switch (kind) {
    case 'line':
    case 'area':
      return SERIES_SOURCES.map(s => ({ ...s }));
    case 'heatmap':
      return [{ kind: 'query_promql', pick: 'histogram' }];
    case 'gauge':
    case 'progress':
      return [
        { kind: 'query_promql', pick: 'value' },
        { kind: 'query_promql', pick: 'series.last' },
      ];
    default: {
      // Workflow scaffolding takes the first compatible pick. Stacked bars group logs by level.
      const picks = kind === 'stacked_bar' ? ['categories', 'services'] : ['services', 'categories'];
      return [{ kind: 'query_promql', pick: 'vector.topk' }, ...picks.map(pick => ({ kind: 'log_stats', pick }))];
    }
  }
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
    defaultSlot: { required: false, sources: SCALAR_SOURCES },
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
    defaultSlot: { required: true, sources: SERIES_SOURCES },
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
    defaultSlot: { required: true, sources: defaultSourcesForChartKind('bar') },
  },
  {
    id: 'topology',
    type: 'topology',
    defaultWidth: 'half',
    labelKey: 'studio.palette.topology',
    defaultTitleKey: 'blocks.defaultTitle.topology',
    keyPrefix: 'topology',
    category: 'visual',
    defaultSlot: { required: false, sources: [{ kind: 'get_topology', pick: 'topology' }] },
  },
  {
    id: 'evidence',
    type: 'evidence',
    defaultWidth: 'full',
    labelKey: 'studio.palette.evidence',
    defaultTitleKey: 'blocks.defaultTitle.evidence',
    keyPrefix: 'evidence',
    category: 'metric',
    defaultSlot: { required: false, sources: WILDCARD_SOURCES },
  },
  {
    id: 'checklist',
    type: 'checklist',
    defaultWidth: 'half',
    labelKey: 'studio.palette.checklist',
    defaultTitleKey: 'blocks.defaultTitle.checklist',
    keyPrefix: 'checklist',
    category: 'narrative',
    defaultSlot: { required: false, sources: WILDCARD_SOURCES },
  },
  {
    id: 'timeline',
    type: 'timeline',
    defaultWidth: 'full',
    labelKey: 'studio.palette.timeline',
    defaultTitleKey: 'blocks.defaultTitle.timeline',
    keyPrefix: 'timeline',
    category: 'narrative',
    defaultSlot: {
      required: false,
      sources: [
        { kind: 'get_restarts', pick: 'events' },
        { kind: 'incident', pick: 'events' },
      ],
    },
  },
  {
    id: 'callout',
    type: 'callout',
    defaultWidth: 'full',
    labelKey: 'studio.palette.callout',
    defaultTitleKey: 'blocks.defaultTitle.callout',
    keyPrefix: 'callout',
    category: 'narrative',
    defaultSlot: { required: false, sources: WILDCARD_SOURCES },
  },
  {
    id: 'text',
    type: 'text',
    defaultWidth: 'half',
    labelKey: 'studio.palette.markdownNote',
    defaultTitleKey: 'blocks.defaultTitle.text',
    keyPrefix: 'note',
    category: 'narrative',
    defaultSlot: { required: false, sources: WILDCARD_SOURCES },
  },
  {
    id: 'visual_canvas',
    type: 'visual_canvas',
    defaultWidth: 'full',
    labelKey: 'studio.palette.visualCanvas',
    defaultTitleKey: 'blocks.defaultTitle.visual_canvas',
    keyPrefix: 'canvas',
    category: 'genui',
    defaultSlot: { required: false, sources: FROZEN_GENUI_SOURCES },
  },
  {
    id: 'compare_card',
    type: 'compare_card',
    defaultWidth: 'half',
    labelKey: 'studio.palette.compareCard',
    defaultTitleKey: 'blocks.defaultTitle.compare_card',
    keyPrefix: 'compare',
    category: 'genui',
    defaultSlot: { required: false, sources: FROZEN_GENUI_SOURCES },
  },
  {
    id: 'what_if',
    type: 'what_if',
    defaultWidth: 'half',
    labelKey: 'studio.palette.whatIf',
    defaultTitleKey: 'blocks.defaultTitle.what_if',
    keyPrefix: 'whatif',
    category: 'genui',
    defaultSlot: { required: false, sources: FROZEN_GENUI_SOURCES },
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

export function sanitizeSlotLabel(label: string, fallback: string): string {
  const clean = label.replace(/[<>]/g, '').trim().slice(0, 64);
  return clean || fallback.replace(/[<>]/g, '').trim().slice(0, 64) || 'data';
}

export function createDefaultSlotForPaletteItem(
  blockKey: string,
  item: PaletteItem,
  label: string,
  existingSlotKeys: Iterable<string>,
): TemplateSlot | null {
  const existing = [...existingSlotKeys];
  if (existing.length >= MAX_STUDIO_SLOTS) return null;
  const key = generateUniqueBlockKey(blockKey, existing);
  return {
    key,
    label: sanitizeSlotLabel(label, key),
    required: item.defaultSlot.required,
    sources: item.defaultSlot.sources.map(src => ({ ...src })),
  };
}

export function appendStudioSection(draft: StudioDraft, title: string): StudioDraft {
  const id = generateUniqueBlockKey(String(draft.sections.length + 1), draft.sections.map(section => section.id));
  return { ...draft, sections: [...draft.sections, { id, title }] };
}

function isStudioKpi(block: StudioBlockDraft, slots: TemplateSlot[]): boolean {
  if (
    block.type !== 'stats' || !/^kpi(?:_\d+)?$/.test(block.key) ||
    !block.slots || block.slots[0] !== block.key || block.optional_slots?.length
  ) return false;
  return block.slots.every(key => {
    const slot = slots.find(s => s.key === key);
    return slot && !slot.label_key && slot.sources?.length === SCALAR_SOURCES.length &&
      SCALAR_SOURCES.every(src => slot.sources.some(s => s.kind === src.kind && s.pick === src.pick));
  });
}

function kpiLabel(title: string, number: number): string {
  // A rendered metric label has room for 32 characters, including its ordinal.
  return `${Array.from(title.trim()).slice(0, 30).join('').trimEnd()} ${number}`;
}

// Stats need two scalar values. Keep the original slot key and any saved binding
// when reopening a one-slot Studio template. Preset and observation layouts use other shapes.
function completeStudioKpis(draft: StudioDraft): StudioDraft {
  const slots = [...draft.slots];
  const blocks = draft.blocks.map(block => {
    if (block.slots?.length !== 1 || slots.length >= MAX_STUDIO_SLOTS || !isStudioKpi(block, slots)) return block;
    const index = slots.findIndex(slot => slot.key === block.key);
    const first = slots[index];
    const title = first.label || block.title || block.key;
    const key = generateUniqueBlockKey(block.key, slots.map(slot => slot.key));
    slots.splice(index, 1,
      { ...first, label: kpiLabel(title, 1) },
      { key, label: kpiLabel(title, 2), required: false, sources: SCALAR_SOURCES.map(s => ({ ...s })) },
    );
    return { ...block, slots: [first.key, key] };
  });
  return { ...draft, blocks, slots };
}

export function studioBlockLimitError(blocks: StudioBlockDraft[], adding?: BlockType): string | null {
  const count = blocks.length + (adding ? 1 : 0);
  if (count < 1 || count > MAX_STUDIO_BLOCKS) return 'studio.validation.blocksRange';
  const notes = blocks.filter(block => block.type === 'text').length + (adding === 'text' ? 1 : 0);
  return notes > MAX_STUDIO_TEXT_BLOCKS ? 'studio.validation.textLimit' : null;
}

export function appendStudioBlock(draft: StudioDraft, item: PaletteItem, title: string): StudioDraft {
  if (studioBlockLimitError(draft.blocks, item.type)) return draft;
  const key = generateUniqueBlockKey(item.keyPrefix, [...draft.blocks, ...draft.slots].map(entry => entry.key));
  const defaultSlot = createDefaultSlotForPaletteItem(
    key,
    item,
    title,
    draft.slots.map(s => s.key),
  );
  if (!defaultSlot || (item.type === 'stats' && draft.slots.length + 2 > MAX_STUDIO_SLOTS)) return draft;
  const nextBlock: StudioBlockDraft = {
    key,
    type: item.type,
    ...(item.kind ? { kind: item.kind } : {}),
    title,
    width: item.defaultWidth,
    slots: [defaultSlot.key],
  };
  return completeStudioKpis({
    ...draft,
    blocks: [...draft.blocks, nextBlock],
    slots: [...draft.slots, defaultSlot],
  });
}

export function updateStudioBlock(
  draft: StudioDraft,
  key: string,
  patch: Partial<StudioBlockDraft>,
): StudioDraft {
  const blocks = draft.blocks.map(b => (b.key === key ? { ...b, ...patch } : b));
  let slots = draft.slots;
  const target = blocks.find(b => b.key === key);
  if (target && (patch.kind !== undefined || patch.title !== undefined)) {
    if (target.slots && target.slots[0] === key) {
      const ownKeys = isStudioKpi(target, draft.slots) ? target.slots : [key];
      slots = draft.slots.map(slot => {
        const index = ownKeys.indexOf(slot.key);
        if (index < 0) return slot;
        const nextSources =
          target.type === 'chart' && patch.kind
            ? defaultSourcesForChartKind(patch.kind as ChartKind)
            : slot.sources;
        let nextLabel = slot.label;
        if (patch.title?.trim() && !slot.label_key && !/[<>]/.test(patch.title)) {
          nextLabel = ownKeys.length > 1 ? kpiLabel(patch.title, index + 1) : sanitizeSlotLabel(patch.title, slot.key);
        }
        return { ...slot, label: nextLabel, sources: nextSources };
      });
    }
  }
  return { ...draft, blocks, slots };
}

export function removeStudioBlock(draft: StudioDraft, key: string): StudioDraft {
  if (draft.blocks.length <= 1) return draft;
  const removed = draft.blocks.find(b => b.key === key);
  const remaining = draft.blocks.filter(b => b.key !== key);
  const removedSlotKeys = new Set([...(removed?.slots ?? []), ...(removed?.optional_slots ?? [])]);
  const stillUsed = new Set(remaining.flatMap(b => [...(b.slots ?? []), ...(b.optional_slots ?? [])]));
  const nextSlots = draft.slots.filter(s => !removedSlotKeys.has(s.key) || stillUsed.has(s.key));
  const droppedKeys = new Set(
    draft.slots.filter(s => removedSlotKeys.has(s.key) && !stillUsed.has(s.key)).map(s => s.key),
  );
  const nextBindings = { ...draft.bindings };
  for (const dk of droppedKeys) delete nextBindings[dk];
  return completeStudioKpis({
    ...draft,
    blocks: remaining,
    cover: draft.cover.filter(k => k !== key),
    slots: nextSlots,
    bindings: nextBindings,
  });
}

export function createBlankStudioDraft(defaultTitles: {
  callout: string;
  stats: string;
  trend: string;
}): StudioDraft {
  const slots: TemplateSlot[] = [
    {
      key: 'summary',
      label: sanitizeSlotLabel(defaultTitles.callout, 'summary'),
      required: false,
      sources: WILDCARD_SOURCES.map(s => ({ ...s })),
    },
    {
      key: 'kpi',
      label: sanitizeSlotLabel(defaultTitles.stats, 'kpi'),
      required: false,
      sources: SCALAR_SOURCES.map(s => ({ ...s })),
    },
    {
      key: 'trend',
      label: sanitizeSlotLabel(defaultTitles.trend, 'trend'),
      required: true,
      sources: SERIES_SOURCES.map(s => ({ ...s })),
    },
  ];
  return completeStudioKpis({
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
        slots: ['summary'],
      },
      {
        key: 'kpi',
        type: 'stats',
        title: defaultTitles.stats,
        width: 'half',
        slots: ['kpi'],
      },
      {
        key: 'trend',
        type: 'chart',
        kind: 'line',
        title: defaultTitles.trend,
        width: 'half',
        slots: ['trend'],
      },
    ],
    sections: [],
    cover: ['kpi', 'trend'],
    slots,
    bindings: {},
  });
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

  return completeStudioKpis({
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
  });
}

export function validateStudioDraft(draft: StudioDraft): string | null {
  const name = draft.name.trim();
  if (!name) return 'studio.validation.nameRequired';
  if (name.length > 80) return 'studio.validation.nameTooLong';
  if (/[<>]/.test(name)) return 'studio.validation.invalidChars';
  const desc = draft.description.trim();
  if (desc.length > 400) return 'studio.validation.descriptionTooLong';
  if (/[<>]/.test(desc)) return 'studio.validation.invalidChars';
  const blockError = studioBlockLimitError(draft.blocks);
  if (blockError) return blockError;
  for (const blk of draft.blocks) {
    if (blk.slots?.length === 1 && isStudioKpi(blk, draft.slots)) return 'studio.validation.slotsLimit';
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
  const slots: TemplateSlot[] = [];
  const seenSlotKeys = new Set<string>();
  for (const raw of draft.slots) {
    const key = raw.key.trim();
    if (!key || seenSlotKeys.has(key) || slots.length >= MAX_STUDIO_SLOTS) continue;
    seenSlotKeys.add(key);
    slots.push({
      key,
      ...(raw.label_key && !raw.label?.trim()
        ? { label_key: raw.label_key }
        : { label: sanitizeSlotLabel(raw.label ?? '', key) }),
      ...(raw.label_key && raw.label?.trim() ? { label_key: raw.label_key } : {}),
      required: Boolean(raw.required),
      sources: (raw.sources ?? []).slice(0, 8).map(src => ({ kind: src.kind, pick: src.pick })),
    });
  }

  const blocks: TemplateBlock[] = draft.blocks.map(({ sectionId: _sec, ...rest }) => {
    const validSlots = (rest.slots ?? []).filter(k => seenSlotKeys.has(k));
    const validOptional = (rest.optional_slots ?? []).filter(k => seenSlotKeys.has(k));
    return {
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
      slots: validSlots,
      ...(validOptional.length ? { optional_slots: validOptional } : {}),
    };
  });

  const sections: TemplateSection[] = [];
  draft.sections.forEach((sec, idx) => {
    const assigned = draft.blocks.filter(b => b.sectionId === sec.id).map(b => b.key);
    if (!sec.title.trim() && !sec.titleKey) return;
    sections.push({
      number: String(idx + 1),
      ...(sec.titleKey ? { title_key: sec.titleKey } : { title: sec.title.trim() }),
      block_keys: assigned,
    });
  });

  const cover = draft.cover.filter(k => blockKeys.has(k)).slice(0, MAX_STUDIO_COVER);

  return {
    layout_preset: draft.layoutPreset || 'standard',
    blocks,
    ...(sections.length > 0 ? { sections } : {}),
    ...(cover.length > 0 ? { cover } : {}),
    ...(slots.length > 0 ? { slots } : {}),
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
