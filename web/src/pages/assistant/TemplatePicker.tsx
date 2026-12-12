import { useEffect, useRef } from 'react';
import type { TFunction } from 'i18next';
import { Check, LayoutTemplate, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { PageTemplate } from '../reports/types';

function templateTitle(tpl: PageTemplate, tReports: TFunction<'reports'>): string {
  return tReports(`templates.titles.${tpl.key}`, { defaultValue: tpl.title || tpl.key });
}

function templateSummary(tpl: PageTemplate, tReports: TFunction<'reports'>): string {
  return tReports(`templates.summaries.${tpl.key}`, { defaultValue: '' });
}

/** Removable template chip shown in the composer header when a report template is pre-selected. */
export function TemplateChip({
  template,
  onDismiss,
}: {
  template: PageTemplate | null;
  onDismiss?: () => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  if (!template) return null;
  const label = templateTitle(template, tReports);

  return (
    <div className="inline-flex max-w-full items-center gap-1.5 rounded-lg border border-accent/35 bg-accent-soft px-2.5 py-1 text-xs text-accent-fg">
      <LayoutTemplate size={12} className="shrink-0" aria-hidden />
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

/** Filters templates for slash command `/query` in Composer. */
export function filterTemplates(templates: PageTemplate[], query: string, tReports: TFunction<'reports'>): PageTemplate[] {
  const q = query.trim().toLowerCase();
  if (!q) return templates;
  return templates.filter(tpl =>
    tpl.key.toLowerCase().includes(q)
    || tpl.title.toLowerCase().includes(q)
    || templateTitle(tpl, tReports).toLowerCase().includes(q)
    || templateSummary(tpl, tReports).toLowerCase().includes(q)
    || tpl.entrypoints?.some(entry => entry.toLowerCase().includes(q)
      || tReports(`templates.entrypoints.${entry}`, { defaultValue: entry }).toLowerCase().includes(q)),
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
  templates: PageTemplate[];
  activeIndex: number;
  selectedKey?: string;
  onSelect: (template: PageTemplate) => void;
  onHover: (index: number) => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => {
    list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [activeIndex, templates]);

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
        templates.map((tpl, idx) => {
          const active = idx === activeIndex;
          const selected = tpl.key === selectedKey;
          const name = templateTitle(tpl, tReports);
          const desc = templateSummary(tpl, tReports);
          const entrypoint = tpl.entrypoints?.[0];
          return (
            <button
              key={tpl.key}
              type="button"
              role="option"
              id={`${id}-${idx}`}
              tabIndex={-1}
              aria-selected={active}
              onMouseMove={() => { if (!active) onHover(idx); }}
              onMouseDown={event => event.preventDefault()}
              onClick={() => onSelect(tpl)}
              className={cx(
                'flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left text-xs motion-fast transition-colors',
                active ? 'bg-accent-soft text-accent-text' : 'text-muted hover:bg-panel-2/60',
              )}
            >
              <LayoutTemplate size={14} className="mt-0.5 shrink-0 text-accent-fg" aria-hidden />
              <span className="min-w-0 flex-1">
                <span className="flex items-center gap-1.5">
                  <span className="truncate font-medium text-fg">{name}</span>
                  {entrypoint && <Badge tone="neutral">{tReports(`templates.entrypoints.${entrypoint}`, { defaultValue: entrypoint })}</Badge>}
                </span>
                {desc && <span className="mt-0.5 block truncate text-xs text-dim">{desc}</span>}
              </span>
              {selected && <Check size={13} className="mt-0.5 shrink-0 text-accent-fg" aria-hidden />}
            </button>
          );
        })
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
  templates: PageTemplate[];
  selected: PageTemplate | null;
  disabled: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSelect: (template: PageTemplate | null) => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');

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
      <PopoverContent align="start" className="w-[min(340px,calc(100vw-24px))] p-1.5">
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
        <div className="max-h-64 overflow-y-auto">
          {templates.map(tpl => {
            const name = templateTitle(tpl, tReports);
            const desc = templateSummary(tpl, tReports);
            const entrypoint = tpl.entrypoints?.[0];
            const isSelected = selected?.key === tpl.key;
            return (
              <button
                key={tpl.key}
                type="button"
                onClick={() => {
                  onSelect(isSelected ? null : tpl);
                  onOpenChange(false);
                }}
                className={cx(
                  'flex w-full items-start gap-2 rounded-lg px-2.5 py-2 text-left text-xs motion-fast transition-colors hover:bg-panel-2',
                  isSelected && 'bg-panel-2 text-fg',
                )}
              >
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5">
                    <span className="truncate font-medium text-fg">{name}</span>
                    {entrypoint && <Badge tone="neutral">{tReports(`templates.entrypoints.${entrypoint}`, { defaultValue: entrypoint })}</Badge>}
                  </span>
                  {desc && <span className="mt-0.5 block truncate text-xs text-dim">{desc}</span>}
                </span>
                {isSelected && <Check size={13} className="mt-0.5 shrink-0 text-accent-fg" aria-hidden />}
              </button>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}
