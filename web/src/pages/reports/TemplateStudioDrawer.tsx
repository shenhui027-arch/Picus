import { useEffect, useMemo, useState } from 'react';
import {
  Activity, ArrowDown, ArrowUp, BarChart3, CheckSquare, Clock, Columns2, Eye, FileText,
  GripVertical, Hash, Layers, LayoutGrid, MessageSquareText, Network, Plus, Presentation,
  Save, SlidersHorizontal, Sparkles, Star, Table as TableIcon, Trash2,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Badge, Button, Drawer, IconButton, Input, Segmented, Spinner, Textarea, Tooltip, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { describeError, useCreateCustomTemplate, useUpdateCustomTemplate } from './api';
import { PageView } from './blocks/PageView';
import { usePageLabels } from './labels';
import { ReportInlineDeckView, ReportInlineDocumentView } from './ReportInlineViews';
import { buildTemplateSnapshot } from './templatePreview';
import {
  buildLayoutSpecFromDraft,
  createBlankStudioDraft,
  draftFromCustomTemplate,
  draftToPreviewTemplate,
  generateUniqueBlockKey,
  MAX_STUDIO_BLOCKS,
  MAX_STUDIO_COVER,
  MAX_STUDIO_SECTIONS,
  STUDIO_CATEGORIES,
  STUDIO_CHART_KINDS,
  STUDIO_PALETTE,
  STUDIO_THEMES,
  STUDIO_WIDTHS,
  validateStudioDraft,
  type PaletteItem,
  type StudioBlockDraft,
  type StudioDraft,
} from './templateStudioPalette';
import type {
  BlockWidth,
  ChartKind,
  CustomTemplate,
  PageTemplate,
  TemplateCategory,
} from './types';

function paletteIcon(id: string) {
  switch (id) {
    case 'stats': return <Hash size={13} aria-hidden />;
    case 'chart-line': return <Activity size={13} aria-hidden />;
    case 'chart-bar': return <BarChart3 size={13} aria-hidden />;
    case 'topology': return <Network size={13} aria-hidden />;
    case 'evidence': return <TableIcon size={13} aria-hidden />;
    case 'checklist': return <CheckSquare size={13} aria-hidden />;
    case 'timeline': return <Clock size={13} aria-hidden />;
    case 'callout': return <MessageSquareText size={13} aria-hidden />;
    case 'text': return <FileText size={13} aria-hidden />;
    case 'visual_canvas': return <Sparkles size={13} aria-hidden />;
    case 'compare_card': return <Columns2 size={13} aria-hidden />;
    case 'what_if': return <SlidersHorizontal size={13} aria-hidden />;
    default: return <Layers size={13} aria-hidden />;
  }
}

const colSpanMap: Record<BlockWidth, string> = {
  'one-third': 'col-span-12 md:col-span-4',
  half: 'col-span-12 md:col-span-6',
  'two-thirds': 'col-span-12 md:col-span-8',
  full: 'col-span-12',
};

export function TemplateStudioDrawer({
  open,
  template,
  presets,
  onClose,
  onSaved,
}: {
  open: boolean;
  /** Pass null to create a brand-new blank template; pass a CustomTemplate to edit or refine a forked copy. */
  template: CustomTemplate | null;
  presets: PageTemplate[];
  onClose: () => void;
  onSaved?: (saved: CustomTemplate) => void;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const isAdmin = useIsAdmin();
  const timezone = useTimezone();
  const createTemplate = useCreateCustomTemplate();
  const updateTemplate = useUpdateCustomTemplate();

  const buildInitialDraft = () =>
    template
      ? draftFromCustomTemplate(template, presets, (sec, idx) =>
          sec.title_key ? resolveLabel(sec.title_key) : t('studio.defaultSectionTitle', { number: idx + 1 }),
        )
      : createBlankStudioDraft({
          callout: t('blocks.defaultTitle.callout'),
          stats: t('blocks.defaultTitle.stats'),
          trend: t('studio.palette.timeSeries'),
        });

  const [draft, setDraft] = useState<StudioDraft>(buildInitialDraft);
  const [workspaceTab, setWorkspaceTab] = useState<'editor' | 'preview'>('editor');
  const [previewDataMode, setPreviewDataMode] = useState<'example' | 'empty'>('example');
  const [previewOutputMode, setPreviewOutputMode] = useState<'canvas' | 'document' | 'deck'>('canvas');
  const [draggingKey, setDraggingKey] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [newSectionTitle, setNewSectionTitle] = useState('');

  useEffect(() => {
    if (!open) return;
    setDraft(buildInitialDraft());
    setWorkspaceTab('editor');
    setErrorMsg(null);
    setDraggingKey(null);
    setNewSectionTitle('');
  }, [open, template?.id, template?.updated_at]);

  const previewTemplate = useMemo(
    () => draftToPreviewTemplate(draft, t('studio.untitledTemplate')),
    [draft, t],
  );

  const previewSnapshot = useMemo(
    () =>
      buildTemplateSnapshot(previewTemplate, previewDataMode === 'example', t, {
        title: draft.name.trim() || t('studio.untitledTemplate'),
        summary: draft.description.trim() || undefined,
        sampleKey: draft.baseTemplateKey || 'general-analysis',
        timezone,
      }),
    [previewTemplate, previewDataMode, t, draft.name, draft.description, draft.baseTemplateKey, timezone],
  );

  const appendBlock = (item: PaletteItem) => {
    if (draft.blocks.length >= MAX_STUDIO_BLOCKS) {
      setErrorMsg(t('studio.validation.blocksRange'));
      return;
    }
    const key = generateUniqueBlockKey(item.keyPrefix, draft.blocks.map(b => b.key));
    const nextBlock: StudioBlockDraft = {
      key,
      type: item.type,
      ...(item.kind ? { kind: item.kind } : {}),
      title: t(item.defaultTitleKey),
      width: item.defaultWidth,
      slots: [],
    };
    setErrorMsg(null);
    setDraft(prev => ({ ...prev, blocks: [...prev.blocks, nextBlock] }));
  };

  const updateBlock = (key: string, patch: Partial<StudioBlockDraft>) => {
    setDraft(prev => ({
      ...prev,
      blocks: prev.blocks.map(b => (b.key === key ? { ...b, ...patch } : b)),
    }));
  };

  const removeBlock = (key: string) => {
    if (draft.blocks.length <= 1) return;
    setDraft(prev => ({
      ...prev,
      blocks: prev.blocks.filter(b => b.key !== key),
      cover: prev.cover.filter(k => k !== key),
    }));
  };

  const moveBlock = (key: string, dir: 'up' | 'down') => {
    setDraft(prev => {
      const idx = prev.blocks.findIndex(b => b.key === key);
      const nextIdx = dir === 'up' ? idx - 1 : idx + 1;
      if (idx < 0 || nextIdx < 0 || nextIdx >= prev.blocks.length) return prev;
      const blocks = [...prev.blocks];
      [blocks[idx], blocks[nextIdx]] = [blocks[nextIdx], blocks[idx]];
      return { ...prev, blocks };
    });
  };

  const reorderBlock = (sourceKey: string, targetKey: string) => {
    if (!sourceKey || !targetKey || sourceKey === targetKey) return;
    setDraft(prev => {
      const from = prev.blocks.findIndex(b => b.key === sourceKey);
      const to = prev.blocks.findIndex(b => b.key === targetKey);
      if (from < 0 || to < 0 || from === to) return prev;
      const blocks = [...prev.blocks];
      const [moved] = blocks.splice(from, 1);
      blocks.splice(to, 0, moved);
      return { ...prev, blocks };
    });
  };

  const toggleCover = (key: string) => {
    setDraft(prev => {
      const exists = prev.cover.includes(key);
      if (exists) {
        return { ...prev, cover: prev.cover.filter(k => k !== key) };
      }
      if (prev.cover.length >= MAX_STUDIO_COVER) {
        setErrorMsg(t('studio.validation.coverLimit'));
        return prev;
      }
      setErrorMsg(null);
      return { ...prev, cover: [...prev.cover, key] };
    });
  };

  const addSection = () => {
    const clean = newSectionTitle.trim();
    if (!clean || draft.sections.length >= MAX_STUDIO_SECTIONS) return;
    const id = String(draft.sections.length + 1);
    setDraft(prev => ({
      ...prev,
      sections: [...prev.sections, { id, title: clean }],
    }));
    setNewSectionTitle('');
  };

  const removeSection = (id: string) => {
    setDraft(prev => ({
      ...prev,
      sections: prev.sections.filter(s => s.id !== id),
      blocks: prev.blocks.map(b => (b.sectionId === id ? { ...b, sectionId: undefined } : b)),
    }));
  };

  const saving = createTemplate.isPending || updateTemplate.isPending;

  const handleSave = () => {
    const validationKey = validateStudioDraft(draft);
    if (validationKey) {
      setErrorMsg(t(validationKey));
      return;
    }
    setErrorMsg(null);
    const layout_spec = buildLayoutSpecFromDraft(draft);
    const common = {
      name: draft.name.trim(),
      description: draft.description.trim(),
      category: draft.category,
      scope: isAdmin ? draft.scope : ('personal' as const),
      theme: draft.theme,
      layout_spec,
      ...(Object.keys(draft.bindings).length > 0 ? { bindings: draft.bindings } : {}),
    };

    if (draft.editingId !== null) {
      updateTemplate.mutate(
        { id: draft.editingId, ...common },
        {
          onSuccess: saved => {
            toast({ title: t('studio.savedToast', { name: saved.name }), tone: 'ok' });
            onSaved?.(saved);
            onClose();
          },
          onError: err => setErrorMsg(describeError(err, t('studio.saveFailed'))),
        },
      );
    } else {
      createTemplate.mutate(
        {
          ...common,
          ...(draft.baseTemplateKey ? { base_template_key: draft.baseTemplateKey } : {}),
        },
        {
          onSuccess: saved => {
            toast({ title: t('studio.createdToast', { name: saved.name }), tone: 'ok' });
            onSaved?.(saved);
            onClose();
          },
          onError: err => setErrorMsg(describeError(err, t('studio.saveFailed'))),
        },
      );
    }
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={draft.editingId !== null ? t('studio.editTitle') : t('studio.createTitle')}
      width="w-[min(1400px,100vw)]"
      actions={
        <Segmented
          label={t('studio.workspaceMode')}
          value={workspaceTab}
          onChange={setWorkspaceTab}
          options={[
            {
              value: 'editor',
              label: (
                <span className="inline-flex items-center gap-1">
                  <LayoutGrid size={12} aria-hidden />
                  {t('studio.tabs.editor')}
                </span>
              ),
            },
            {
              value: 'preview',
              label: (
                <span className="inline-flex items-center gap-1">
                  <Eye size={12} aria-hidden />
                  {t('studio.tabs.preview')}
                </span>
              ),
            },
          ]}
        />
      }
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2 text-xs">
            <Badge tone="neutral" className="tabular-nums">
              {t('templates.blocksCount', { count: draft.blocks.length })}
            </Badge>
            {errorMsg && (
              <span role="alert" className="font-medium text-bad-text">
                {errorMsg}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="secondary" disabled={saving} onClick={onClose}>
              {t('personalTemplates.cancel')}
            </Button>
            <Button size="sm" variant="primary" disabled={saving} onClick={handleSave}>
              {saving ? <Spinner size={12} /> : <Save size={13} aria-hidden />}
              <span>{draft.editingId !== null ? t('studio.saveChanges') : t('studio.createAction')}</span>
            </Button>
          </div>
        </div>
      }
    >
      {workspaceTab === 'editor' ? (
        <div className="grid min-h-full grid-cols-1 divide-y divide-line lg:grid-cols-[320px_minmax(0,1fr)] lg:divide-x lg:divide-y-0">
          {/* Left Rail: Metadata & Component Palette */}
          <aside className="flex flex-col gap-5 bg-panel/45 p-5">
            <section className="space-y-3">
              <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-dim">
                {t('studio.metadataTitle')}
              </h3>
              <div className="space-y-1">
                <label htmlFor="studio-tpl-name" className="block text-xs font-medium text-muted">
                  {t('personalTemplates.nameLabel')} <span className="text-bad">*</span>
                </label>
                <Input
                  id="studio-tpl-name"
                  value={draft.name}
                  maxLength={80}
                  onChange={e => {
                    setErrorMsg(null);
                    setDraft(prev => ({ ...prev, name: e.target.value }));
                  }}
                  placeholder={t('studio.namePlaceholder')}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor="studio-tpl-desc" className="block text-xs font-medium text-muted">
                  {t('studio.descriptionLabel')}
                </label>
                <Textarea
                  id="studio-tpl-desc"
                  rows={2}
                  value={draft.description}
                  maxLength={400}
                  onChange={e => setDraft(prev => ({ ...prev, description: e.target.value }))}
                  placeholder={t('studio.descriptionPlaceholder')}
                />
              </div>

              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1">
                  <label htmlFor="studio-tpl-category" className="block text-xs font-medium text-muted">
                    {t('studio.categoryLabel')}
                  </label>
                  <select
                    id="studio-tpl-category"
                    value={draft.category}
                    onChange={e => setDraft(prev => ({ ...prev, category: e.target.value as TemplateCategory }))}
                    className="h-8 w-full rounded-md border border-line bg-field px-2 text-xs text-fg focus:border-accent focus:outline-none"
                  >
                    {STUDIO_CATEGORIES.map(cat => (
                      <option key={cat} value={cat}>
                        {t(`templates.categories.${cat}`)}
                      </option>
                    ))}
                  </select>
                </div>

                <div className="space-y-1">
                  <label htmlFor="studio-tpl-scope" className="block text-xs font-medium text-muted">
                    {t('studio.scopeLabel')}
                  </label>
                  <select
                    id="studio-tpl-scope"
                    value={isAdmin ? draft.scope : 'personal'}
                    disabled={!isAdmin}
                    onChange={e => setDraft(prev => ({ ...prev, scope: e.target.value as 'personal' | 'platform' }))}
                    className="h-8 w-full rounded-md border border-line bg-field px-2 text-xs text-fg focus:border-accent focus:outline-none disabled:opacity-65"
                  >
                    <option value="personal">{t('studio.scopes.personal')}</option>
                    {isAdmin && <option value="platform">{t('studio.scopes.platform')}</option>}
                  </select>
                </div>
              </div>

              <div className="space-y-1.5">
                <span className="block text-xs font-medium text-muted">{t('studio.themeLabel')}</span>
                <div className="grid grid-cols-2 gap-1.5" role="radiogroup" aria-label={t('studio.themeLabel')}>
                  {STUDIO_THEMES.map(item => {
                    const active = draft.theme === item.value;
                    return (
                      <button
                        key={item.value}
                        type="button"
                        role="radio"
                        aria-checked={active}
                        onClick={() => setDraft(prev => ({ ...prev, theme: item.value }))}
                        className={cx(
                          'motion-fast flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-left text-xs font-medium transition-colors',
                          active
                            ? 'border-accent bg-accent-soft text-accent-text'
                            : 'border-line bg-panel text-muted hover:border-line-strong hover:text-fg',
                        )}
                      >
                        <span aria-hidden className={cx('size-3 shrink-0 rounded-full border', item.swatchClass)} />
                        <span className="truncate">{t(item.labelKey)}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            </section>

            {/* Section Grouping */}
            <section className="space-y-2 border-t border-line pt-4">
              <div className="flex items-center justify-between">
                <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-dim">
                  {t('studio.sectionsTitle')}
                </h3>
                <span className="text-[11px] tabular-nums text-dim">{draft.sections.length}/{MAX_STUDIO_SECTIONS}</span>
              </div>
              <div className="flex gap-1.5">
                <Input
                  value={newSectionTitle}
                  maxLength={64}
                  onChange={e => setNewSectionTitle(e.target.value)}
                  onKeyDown={e => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      addSection();
                    }
                  }}
                  placeholder={t('studio.addSectionPlaceholder')}
                  className="h-7 flex-1 text-xs"
                />
                <Button size="sm" variant="secondary" disabled={!newSectionTitle.trim()} onClick={addSection}>
                  <Plus size={12} aria-hidden />
                </Button>
              </div>
              {draft.sections.length > 0 && (
                <div className="flex flex-wrap gap-1.5">
                  {draft.sections.map((sec, idx) => (
                    <span
                      key={sec.id}
                      className="inline-flex items-center gap-1 rounded-md border border-line bg-panel px-2 py-0.5 text-[11px] text-fg"
                    >
                      <span className="font-mono text-dim">{idx + 1}.</span>
                      <span className="max-w-[140px] truncate">{sec.title}</span>
                      <button
                        type="button"
                        aria-label={t('studio.removeSection')}
                        onClick={() => removeSection(sec.id)}
                        className="text-dim hover:text-bad"
                      >
                        ×
                      </button>
                    </span>
                  ))}
                </div>
              )}
            </section>

            {/* Component Palette */}
            <section className="space-y-2.5 border-t border-line pt-4">
              <div className="flex items-center justify-between">
                <h3 className="m-0 text-xs font-semibold uppercase tracking-wide text-dim">
                  {t('studio.paletteTitle')}
                </h3>
                <span className="text-[11px] tabular-nums text-dim">
                  {draft.blocks.length}/{MAX_STUDIO_BLOCKS}
                </span>
              </div>
              <div className="grid grid-cols-2 gap-1.5" data-studio-palette="">
                {STUDIO_PALETTE.map(item => (
                  <button
                    key={item.id}
                    type="button"
                    disabled={draft.blocks.length >= MAX_STUDIO_BLOCKS}
                    onClick={() => appendBlock(item)}
                    className="motion-fast flex items-center gap-1.5 rounded-md border border-line bg-panel px-2.5 py-2 text-left text-xs font-medium text-fg transition-colors hover:border-accent/60 hover:bg-accent-soft/40 disabled:opacity-45"
                  >
                    <span className="shrink-0 text-accent-fg">{paletteIcon(item.id)}</span>
                    <span className="min-w-0 flex-1 truncate">{t(item.labelKey)}</span>
                    <Plus size={11} aria-hidden className="shrink-0 text-dim" />
                  </button>
                ))}
              </div>
            </section>
          </aside>

          {/* Center: Interactive 12-Grid Layout Editor */}
          <div className="flex min-w-0 flex-col gap-4 bg-bg p-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <h3 className="m-0 text-sm font-semibold text-fg">{t('studio.gridEditorTitle')}</h3>
                <Badge tone="neutral" className="tabular-nums">
                  {t('studio.coverCount', { count: draft.cover.length, max: MAX_STUDIO_COVER })}
                </Badge>
              </div>
              <Button size="sm" variant="secondary" onClick={() => setWorkspaceTab('preview')}>
                <Eye size={13} aria-hidden />
                <span>{t('studio.openLivePreview')}</span>
              </Button>
            </div>

            <div className="grid grid-cols-12 gap-3" data-studio-grid="">
              {draft.blocks.map((blk, idx) => {
                const isCover = draft.cover.includes(blk.key);
                const typeLabel = t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.type });
                return (
                  <div
                    key={blk.key}
                    draggable
                    data-studio-block={blk.key}
                    onDragStart={() => setDraggingKey(blk.key)}
                    onDragEnd={() => setDraggingKey(null)}
                    onDragOver={e => e.preventDefault()}
                    onDrop={e => {
                      e.preventDefault();
                      if (draggingKey) {
                        reorderBlock(draggingKey, blk.key);
                        setDraggingKey(null);
                      }
                    }}
                    className={cx(
                      'motion-fast flex min-w-0 flex-col gap-2.5 rounded-lg border bg-panel p-3 transition-[border-color,box-shadow,opacity]',
                      blk.fold ? 'border-dashed border-line-strong' : 'border-line',
                      draggingKey === blk.key ? 'opacity-50 ring-2 ring-accent' : 'hover:border-line-strong',
                      colSpanMap[blk.width] ?? 'col-span-12',
                    )}
                  >
                    <div className="flex items-center gap-1.5">
                      <span
                        aria-hidden
                        className="inline-flex cursor-grab items-center text-dim hover:text-fg active:cursor-grabbing"
                      >
                        <GripVertical size={14} />
                      </span>
                      <input
                        type="text"
                        value={blk.title ?? ''}
                        maxLength={48}
                        onChange={e => updateBlock(blk.key, { title: e.target.value, title_key: undefined })}
                        aria-label={t('studio.blockTitleInput')}
                        placeholder={typeLabel}
                        className="min-w-0 flex-1 rounded border border-transparent bg-transparent px-1.5 py-0.5 text-[13px] font-semibold text-fg hover:border-line focus:border-accent focus:bg-field focus:outline-none"
                      />
                      <Badge tone="neutral">{typeLabel}</Badge>
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-1.5 border-t border-line/70 pt-2">
                      <div
                        role="group"
                        aria-label={t('canvasEdit.widthLabel')}
                        className="inline-flex items-center rounded border border-line bg-bg p-0.5"
                      >
                        {STUDIO_WIDTHS.map(w => {
                          const active = blk.width === w.value;
                          return (
                            <button
                              key={w.value}
                              type="button"
                              aria-pressed={active}
                              onClick={() => updateBlock(blk.key, { width: w.value })}
                              className={cx(
                                'motion-fast rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors',
                                active ? 'bg-accent text-on-accent' : 'text-muted hover:text-fg',
                              )}
                            >
                              {t(w.labelKey)}
                            </button>
                          );
                        })}
                      </div>

                      <div className="flex flex-wrap items-center gap-1">
                        {blk.type === 'chart' && (
                          <select
                            aria-label={t('canvasEdit.chartKindLabel')}
                            value={blk.kind ?? 'line'}
                            onChange={e => updateBlock(blk.key, { kind: e.target.value as ChartKind })}
                            className="h-6 rounded border border-line bg-field px-1.5 text-[11px] text-fg focus:border-accent focus:outline-none"
                          >
                            {STUDIO_CHART_KINDS.map(k => (
                              <option key={k} value={k}>
                                {t(`chart.kinds.${k}`, { defaultValue: k })}
                              </option>
                            ))}
                          </select>
                        )}

                        {draft.sections.length > 0 && (
                          <select
                            aria-label={t('studio.sectionAssignLabel')}
                            value={blk.sectionId ?? ''}
                            onChange={e => updateBlock(blk.key, { sectionId: e.target.value || undefined })}
                            className="h-6 max-w-[120px] rounded border border-line bg-field px-1.5 text-[11px] text-fg focus:border-accent focus:outline-none"
                          >
                            <option value="">{t('studio.noSection')}</option>
                            {draft.sections.map((sec, sIdx) => (
                              <option key={sec.id} value={sec.id}>
                                {`${sIdx + 1}. ${sec.title}`}
                              </option>
                            ))}
                          </select>
                        )}

                        <button
                          type="button"
                          aria-pressed={Boolean(blk.fold)}
                          onClick={() => updateBlock(blk.key, { fold: !blk.fold })}
                          className={cx(
                            'motion-fast rounded border px-1.5 py-0.5 text-[11px] font-medium transition-colors',
                            blk.fold
                              ? 'border-warn/50 bg-warn-soft text-warn'
                              : 'border-line bg-panel text-muted hover:text-fg',
                          )}
                        >
                          {t('templates.foldedBadge')}
                        </button>

                        <Tooltip content={t('studio.coverToggle')}>
                          <IconButton
                            label={t('studio.coverToggle')}
                            aria-pressed={isCover}
                            onClick={() => toggleCover(blk.key)}
                          >
                            <Star
                              size={13}
                              aria-hidden
                              className={isCover ? 'fill-accent-fg text-accent-fg' : 'text-dim'}
                            />
                          </IconButton>
                        </Tooltip>

                        <IconButton
                          label={t('canvasEdit.moveUp')}
                          disabled={idx <= 0}
                          onClick={() => moveBlock(blk.key, 'up')}
                        >
                          <ArrowUp size={12} aria-hidden />
                        </IconButton>
                        <IconButton
                          label={t('canvasEdit.moveDown')}
                          disabled={idx >= draft.blocks.length - 1}
                          onClick={() => moveBlock(blk.key, 'down')}
                        >
                          <ArrowDown size={12} aria-hidden />
                        </IconButton>
                        <IconButton
                          label={t('studio.removeBlock')}
                          disabled={draft.blocks.length <= 1}
                          onClick={() => removeBlock(blk.key)}
                        >
                          <Trash2 size={12} aria-hidden className="text-bad-text" />
                        </IconButton>
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </div>
      ) : (
        /* Live Dual-State Preview (Example / Skeleton x Canvas / Document / Deck) */
        <div className="flex min-h-full flex-col bg-bg" data-studio-preview="">
          <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line bg-panel/70 px-6 py-3">
            <div className="flex flex-wrap items-center gap-2">
              <Segmented
                label={t('templates.previewMode')}
                value={previewDataMode}
                onChange={setPreviewDataMode}
                options={[
                  {
                    value: 'example',
                    label: (
                      <span className="inline-flex items-center gap-1">
                        <Sparkles size={12} aria-hidden />
                        {t('templates.modeExample')}
                      </span>
                    ),
                  },
                  { value: 'empty', label: t('templates.modeEmpty') },
                ]}
              />
              <Segmented
                label={t('viewModes.label')}
                value={previewOutputMode}
                onChange={setPreviewOutputMode}
                options={[
                  {
                    value: 'canvas',
                    label: (
                      <span className="inline-flex items-center gap-1">
                        <LayoutGrid size={12} aria-hidden />
                        {t('viewModes.canvas')}
                      </span>
                    ),
                  },
                  {
                    value: 'document',
                    label: (
                      <span className="inline-flex items-center gap-1">
                        <FileText size={12} aria-hidden />
                        {t('viewModes.document')}
                      </span>
                    ),
                  },
                  {
                    value: 'deck',
                    label: (
                      <span className="inline-flex items-center gap-1">
                        <Presentation size={12} aria-hidden />
                        {t('viewModes.deck')}
                      </span>
                    ),
                  },
                ]}
              />
            </div>

            <Badge tone="accent">
              {t(`studio.themes.${draft.theme}`, { defaultValue: draft.theme })}
            </Badge>
          </div>

          <div className="p-6">
            {previewOutputMode === 'document' ? (
              <ReportInlineDocumentView
                snapshot={previewSnapshot}
                templateKey={draft.baseTemplateKey || 'general-analysis'}
                compact
              />
            ) : previewOutputMode === 'deck' ? (
              <ReportInlineDeckView
                snapshot={previewSnapshot}
                templateKey={draft.baseTemplateKey || 'general-analysis'}
                theme={draft.theme}
                compact
              />
            ) : (
              <PageView snapshot={previewSnapshot} showHeader />
            )}
          </div>
        </div>
      )}
    </Drawer>
  );
}
