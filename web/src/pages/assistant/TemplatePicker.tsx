import { useEffect, useMemo, useRef } from 'react';
import type { TFunction } from 'i18next';
import { Check, LayoutTemplate, Sparkles, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { PageTemplate } from '../reports/types';
import { TemplateMiniLayout } from './TemplateMiniLayout';
import {
  isCustomTemplate,
  resolveTemplateSummary,
  resolveTemplateTitle,
  type AssistantTemplateOption,
} from './templates';

type TemplateLike = PageTemplate | AssistantTemplateOption;

function templateCategoryLabel(tpl: TemplateLike, tReports: TFunction<'reports'>): string {
  if (!tpl.category) return '';
  return tReports(`templates.categories.${tpl.category}`, { defaultValue: tpl.category });
}

/** Partition templates into custom first, then built-in, preserving relative order in each group. */
export function partitionTemplates<T extends TemplateLike>(templates: readonly T[]): { custom: T[]; builtin: T[]; ordered: T[] } {
  const custom: T[] = [];
  const builtin: T[] = [];
  for (const tpl of templates) {
    if (isCustomTemplate(tpl)) custom.push(tpl);
    else builtin.push(tpl);
  }
  return { custom, builtin, ordered: [...custom, ...builtin] };
}

/** Removable template chip shown in the composer header when a report template is pre-selected. */
export function TemplateChip({
  template,
  onDismiss,
}: {
  template: TemplateLike | null;
  onDismiss?: () => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  if (!template) return null;
  const label = resolveTemplateTitle(template, tReports);
  const custom = isCustomTemplate(template);

  return (
    <div className="inline-flex max-w-full items-center gap-1.5 rounded-lg border border-accent/35 bg-accent-soft px-2.5 py-1 text-xs text-accent-fg">
      {custom ? <Sparkles size={12} className="shrink-0" aria-hidden /> : <LayoutTemplate size={12} className="shrink-0" aria-hidden />}
      <span className="truncate font-medium">{t('templates.selectedChip', { name: label })}</span>
      {onDismiss && (
        <button
          type="button"
          onClick={onDismiss}
          aria-label={t('templates.clear')}
          className="ml-0.5 rounded p-0.5 text-accent-fg/80 motion-fast transition-colors hover:bg-accent/20 hover:text-accent-fg"
        >
          <X size={11} aria-hidden />
        </button>
      )}
    </div>
  );
}

/** Filters templates for slash command `/query` in Composer, stably keeping custom templates first. */
export function filterTemplates<T extends TemplateLike>(templates: readonly T[], query: string, tReports: TFunction<'reports'>): T[] {
  const q = query.trim().toLowerCase();
  const { ordered } = partitionTemplates(templates);
  if (!q) return ordered;
  return ordered.filter(tpl =>
    tpl.key.toLowerCase().includes(q)
    || tpl.title.toLowerCase().includes(q)
    || resolveTemplateTitle(tpl, tReports).toLowerCase().includes(q)
    || resolveTemplateSummary(tpl, tReports).toLowerCase().includes(q)
    || templateCategoryLabel(tpl, tReports).toLowerCase().includes(q)
    || (tpl.category?.toLowerCase().includes(q) ?? false)
    || (isCustomTemplate(tpl) && (tpl.scope?.toLowerCase().includes(q) ?? false))
    || tpl.entrypoints?.some(entry => entry.toLowerCase().includes(q)
      || tReports(`templates.entrypoints.${entry}`, { defaultValue: entry }).toLowerCase().includes(q)),
  );
}

function TemplatePickerGroupLabel({ label, count }: { label: string; count: number }) {
  return (
    <div className="flex items-center gap-1.5 px-2.5 pb-1 pt-2 first:pt-1 text-[11px] font-semibold text-dim">
      <span>{label}</span>
      <span className="tabular-nums opacity-75">{count}</span>
    </div>
  );
}

/** Floating `/` slash command palette anchored above the composer textarea. */
export function SlashTemplateMenu({
  id,
  templates,
  activeIndex,
  selectedKey,
  onSelect,
  onHover,
}: {
  id: string;
  templates: TemplateLike[];
  activeIndex: number;
  selectedKey?: string;
  onSelect: (template: PageTemplate) => void;
  onHover: (index: number) => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const list = useRef<HTMLDivElement>(null);
  const { custom, builtin } = useMemo(() => partitionTemplates(templates), [templates]);
  const showGroups = custom.length > 0 && builtin.length > 0;

  useEffect(() => {
    list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [activeIndex, templates]);

  function renderOption(tpl: TemplateLike, flatIdx: number) {
    const active = flatIdx === activeIndex;
    const selected = tpl.key === selectedKey;
    const name = resolveTemplateTitle(tpl, tReports);
    const desc = resolveTemplateSummary(tpl, tReports);
    const categoryLabel = templateCategoryLabel(tpl, tReports);
    const customEntry = isCustomTemplate(tpl);
    const blockCount = tpl.blocks?.length ?? 0;

    return (
      <button
        key={tpl.key}
        type="button"
        role="option"
        id={`${id}-${flatIdx}`}
        tabIndex={-1}
        aria-selected={active}
        title={desc ? `${name} — ${desc}` : name}
        onMouseMove={() => { if (!active) onHover(flatIdx); }}
        onMouseDown={event => event.preventDefault()}
        onClick={() => onSelect(tpl)}
        className={cx(
          'flex w-full items-center gap-2.5 rounded-lg px-2 py-2 text-left text-xs motion-fast transition-colors',
          active ? 'bg-accent-soft text-accent-text' : 'text-muted hover:bg-panel-2/60',
        )}
      >
        <TemplateMiniLayout template={tpl} variant="icon" active={active || selected} />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="truncate font-medium text-fg">{name}</span>
            {customEntry && (
              <Badge tone="accent">
                {tpl.scope === 'platform' ? t('templates.scopePlatform') : t('templates.scopePersonal')}
              </Badge>
            )}
            {categoryLabel && <Badge tone="neutral">{categoryLabel}</Badge>}
            {blockCount > 0 && (
              <span className="ml-auto shrink-0 text-[10.5px] tabular-nums text-dim">
                {t('templates.blocksCount', { count: blockCount })}
              </span>
            )}
          </span>
          {desc && <span className="mt-0.5 block truncate text-[11px] text-dim">{desc}</span>}
        </span>
        {selected && <Check size={13} className="shrink-0 text-accent-fg" aria-hidden />}
      </button>
    );
  }

  return (
    <PopoverContent
      ref={list}
      id={id}
      side="top"
      sideOffset={10}
      align="start"
      role="listbox"
      aria-label={t('templates.menuLabel')}
      onOpenAutoFocus={event => event.preventDefault()}
      onCloseAutoFocus={event => event.preventDefault()}
      className="assistant-slash"
    >
      <p className="m-0 px-2.5 py-1 text-xs font-medium text-dim">{t('templates.slashHint')}</p>
      {templates.length === 0 ? (
        <p className="m-0 px-2.5 py-2 text-xs text-dim">{t('templates.noMatch')}</p>
      ) : (
        <>
          {custom.length > 0 && (
            <div role="group" aria-label={t('templates.groupCustom')}>
              <TemplatePickerGroupLabel label={t('templates.groupCustom')} count={custom.length} />
              {custom.map((tpl, idx) => renderOption(tpl, idx))}
            </div>
          )}
          {builtin.length > 0 && (
            <div role="group" aria-label={t('templates.groupBuiltin')}>
              {showGroups && <TemplatePickerGroupLabel label={t('templates.groupBuiltin')} count={builtin.length} />}
              {builtin.map((tpl, idx) => renderOption(tpl, custom.length + idx))}
            </div>
          )}
        </>
      )}
    </PopoverContent>
  );
}

/** Composer toolbar button opening a popover to pick or clear a report template. */
export function TemplateToolbarButton({
  templates,
  selected,
  disabled,
  open,
  onOpenChange,
  onSelect,
}: {
  templates: TemplateLike[];
  selected: TemplateLike | null;
  disabled: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSelect: (template: PageTemplate | null) => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const { custom, builtin } = useMemo(() => partitionTemplates(templates), [templates]);
  const showGroups = custom.length > 0 && builtin.length > 0;

  function renderRow(tpl: TemplateLike) {
    const name = resolveTemplateTitle(tpl, tReports);
    const desc = resolveTemplateSummary(tpl, tReports);
    const categoryLabel = templateCategoryLabel(tpl, tReports);
    const customEntry = isCustomTemplate(tpl);
    const blockCount = tpl.blocks?.length ?? 0;
    const isSelected = selected?.key === tpl.key;

    const row = (
      <button
        key={tpl.key}
        type="button"
        onClick={() => {
          onSelect(isSelected ? null : tpl);
          onOpenChange(false);
        }}
        className={cx(
          'flex w-full items-center gap-2.5 rounded-lg px-2 py-2 text-left text-xs motion-fast transition-colors hover:bg-panel-2',
          isSelected && 'bg-accent-soft/50 text-fg',
        )}
      >
        <TemplateMiniLayout template={tpl} variant="icon" active={isSelected} />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="truncate font-medium text-fg">{name}</span>
            {customEntry && (
              <Badge tone="accent">
                {tpl.scope === 'platform' ? t('templates.scopePlatform') : t('templates.scopePersonal')}
              </Badge>
            )}
            {categoryLabel && <Badge tone="neutral">{categoryLabel}</Badge>}
            {blockCount > 0 && (
              <span className="ml-auto shrink-0 text-[10.5px] tabular-nums text-dim">
                {t('templates.blocksCount', { count: blockCount })}
              </span>
            )}
          </span>
          {desc && <span className="mt-0.5 block truncate text-[11px] text-dim">{desc}</span>}
        </span>
        {isSelected && <Check size={13} className="shrink-0 text-accent-fg" aria-hidden />}
      </button>
    );

    if (!desc) return row;
    return (
      <Tooltip
        key={tpl.key}
        side="right"
        content={
          <span className="flex max-w-[240px] flex-col gap-0.5">
            <span className="font-medium">{name}</span>
            <span className="text-muted">{desc}</span>
          </span>
        }
      >
        {row}
      </Tooltip>
    );
  }

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <Tooltip content={t('templates.toolbarTooltip')}>
        <PopoverTrigger asChild>
          <button
            type="button"
            disabled={disabled}
            aria-label={t('templates.toolbarLabel')}
            aria-pressed={selected !== null}
            className={cx(
              'inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-[13px] font-medium motion-fast transition-colors disabled:pointer-events-none disabled:opacity-45',
              selected ? 'bg-accent-soft text-accent-fg' : 'text-muted hover:bg-panel-2 hover:text-fg',
            )}
          >
            <LayoutTemplate size={14} aria-hidden />
            <span className="@max-[560px]:hidden">{t('templates.toolbarLabel')}</span>
          </button>
        </PopoverTrigger>
      </Tooltip>
      <PopoverContent align="start" className="w-[min(380px,calc(100vw-24px))] p-1.5">
        <div className="flex items-center justify-between px-2.5 py-1">
          <span className="text-xs font-medium text-dim">{t('templates.menuLabel')}</span>
          {selected && (
            <button
              type="button"
              onClick={() => {
                onSelect(null);
                onOpenChange(false);
              }}
              className="text-xs text-accent-fg hover:underline"
            >
              {t('templates.clear')}
            </button>
          )}
        </div>
        <div className="max-h-72 overflow-y-auto overscroll-contain [scrollbar-width:thin]">
          {custom.length > 0 && (
            <div role="group" aria-label={t('templates.groupCustom')}>
              <TemplatePickerGroupLabel label={t('templates.groupCustom')} count={custom.length} />
              {custom.map(renderRow)}
            </div>
          )}
          {builtin.length > 0 && (
            <div role="group" aria-label={t('templates.groupBuiltin')}>
              {showGroups && <TemplatePickerGroupLabel label={t('templates.groupBuiltin')} count={builtin.length} />}
              {builtin.map(renderRow)}
            </div>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
