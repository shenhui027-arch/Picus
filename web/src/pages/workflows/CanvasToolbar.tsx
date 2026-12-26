import * as PopoverPrimitive from '@radix-ui/react-popover';
import { Copy, LayoutGrid, Redo2, Search, Sparkles, StickyNote, Undo2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, IconButton, Popover, PopoverContent, SearchBox, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { WfNode } from './model';
import { TypeMark } from './parts';

interface CanvasToolbarProps {
  nodes: WfNode[];
  canEdit: boolean;
  panelOpen?: boolean;
  canUndo: boolean;
  canRedo: boolean;
  selectedStepCount: number;
  noteCount: number;
  maxNotes: number;
  searchOpen: boolean;
  onSearchOpenChange: (open: boolean) => void;
  onUndo: () => void;
  onRedo: () => void;
  onAutoLayout: () => void;
  onDuplicate: () => void;
  onAddNote: () => void;
  onFocusNode: (id: string) => void;
  onOpenCopilot: () => void;
}

/** Floating canvas toolbar: Undo/Redo, Auto-Layout, Duplicate, Add Note, Node Search (Ctrl+K), and AI Copilot. */
export function CanvasToolbar({
  nodes,
  canEdit,
  panelOpen = false,
  canUndo,
  canRedo,
  selectedStepCount,
  noteCount,
  maxNotes,
  searchOpen,
  onSearchOpenChange,
  onUndo,
  onRedo,
  onAutoLayout,
  onDuplicate,
  onAddNote,
  onFocusNode,
  onOpenCopilot,
}: CanvasToolbarProps) {
  const { t } = useTranslation('workflows');
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const inputBoxRef = useRef<HTMLDivElement>(null);

  const items = useMemo(() => {
    const q = query.trim().toLowerCase();
    return nodes
      .map(node => {
        if (node.type === 'trigger') {
          const title = t(`trigger.type.${node.data.trigger.type}`);
          return {
            id: node.id,
            title,
            subtitle: t('trigger.title'),
            mark: <TypeMark type="trigger" trigger={node.data.trigger.type} size="sm" />,
            haystack: `${node.id} ${title} ${node.data.trigger.type} ${node.data.trigger.cron ?? ''}`.toLowerCase(),
          };
        }
        const { step } = node.data;
        const title = step.name || t(`type.${step.type}`);
        const extra = step.type === 'query' ? step.config.tool : step.type === 'page' ? step.config.template_key : '';
        return {
          id: node.id,
          title,
          subtitle: extra ? `${step.id} · ${extra}` : step.id,
          mark: <TypeMark type={step.type} size="sm" />,
          haystack: `${step.id} ${title} ${step.type} ${t(`type.${step.type}`)} ${extra}`.toLowerCase(),
        };
      })
      .filter(item => !q || item.haystack.includes(q));
  }, [nodes, query, t]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query, searchOpen]);

  const pick = (id: string) => {
    onFocusNode(id);
    onSearchOpenChange(false);
    setQuery('');
  };

  return (
    <div
      role="toolbar"
      aria-label={t('canvas.toolbar')}
      data-panel-open={panelOpen ? 'true' : undefined}
      data-can-edit={canEdit ? 'true' : undefined}
      className="wf-toolbar absolute z-10 flex items-center gap-1 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden rounded-xl border border-line-strong bg-panel/95 p-1 shadow-float backdrop-blur-sm"
    >
      {canEdit && (
        <>
          <Tooltip content={`${t('canvas.undo')} (Ctrl+Z)`}>
            <IconButton size="md" tooltip={false} label={t('canvas.undo')} disabled={!canUndo} onClick={onUndo} className="shrink-0">
              <Undo2 size={14} aria-hidden />
            </IconButton>
          </Tooltip>
          <Tooltip content={`${t('canvas.redo')} (Ctrl+Shift+Z)`}>
            <IconButton size="md" tooltip={false} label={t('canvas.redo')} disabled={!canRedo} onClick={onRedo} className="shrink-0">
              <Redo2 size={14} aria-hidden />
            </IconButton>
          </Tooltip>
          <span aria-hidden className="mx-0.5 h-4 w-px shrink-0 bg-line" />
          <Tooltip content={t('canvas.autoLayoutTip')}>
            <Button size="sm" variant="ghost" aria-label={t('canvas.autoLayout')} onClick={onAutoLayout} className="!h-7 shrink-0 gap-1.5 px-2 text-xs">
              <LayoutGrid size={13} aria-hidden />
              <span className="max-sm:hidden">{t('canvas.autoLayout')}</span>
            </Button>
          </Tooltip>
          <Tooltip content={`${t('canvas.duplicate')} (Ctrl+D)`}>
            <IconButton size="md" tooltip={false} label={t('canvas.duplicate')} disabled={selectedStepCount === 0} onClick={onDuplicate} className="shrink-0">
              <Copy size={14} aria-hidden />
            </IconButton>
          </Tooltip>
          <Tooltip content={noteCount >= maxNotes ? t('notes.limitReached', { max: maxNotes }) : t('notes.add')}>
            <IconButton size="md" tooltip={false} label={t('notes.add')} disabled={noteCount >= maxNotes} onClick={onAddNote} className="shrink-0">
              <StickyNote size={14} aria-hidden />
            </IconButton>
          </Tooltip>
          <span aria-hidden className="mx-0.5 h-4 w-px shrink-0 bg-line" />
        </>
      )}

      <Popover open={searchOpen} onOpenChange={open => { onSearchOpenChange(open); if (!open) setQuery(''); }}>
        <Tooltip content={`${t('canvas.searchNodes')} (Ctrl+K)`}>
          <PopoverPrimitive.Trigger asChild>
            <IconButton size="md" tooltip={false} label={t('canvas.searchNodes')} className="shrink-0">
              <Search size={14} aria-hidden />
            </IconButton>
          </PopoverPrimitive.Trigger>
        </Tooltip>
        <PopoverContent
          align="center"
          className="w-[min(320px,calc(100vw-2rem))] p-0"
          onOpenAutoFocus={event => {
            event.preventDefault();
            requestAnimationFrame(() => inputBoxRef.current?.querySelector('input')?.focus());
          }}
        >
          <div
            ref={inputBoxRef}
            className="border-b border-line p-2"
            onKeyDown={event => {
              if (event.key === 'ArrowDown') {
                event.preventDefault();
                setActiveIndex(i => (items.length ? (i + 1) % items.length : 0));
              } else if (event.key === 'ArrowUp') {
                event.preventDefault();
                setActiveIndex(i => (items.length ? (i - 1 + items.length) % items.length : 0));
              } else if (event.key === 'Enter' && items[activeIndex]) {
                event.preventDefault();
                pick(items[activeIndex].id);
              }
            }}
          >
            <SearchBox
              value={query}
              onChange={setQuery}
              label={t('canvas.searchPlaceholder')}
              placeholder={t('canvas.searchPlaceholder')}
              className="w-full"
            />
          </div>
          <div className="max-h-64 overflow-y-auto overscroll-contain p-1">
            {items.length === 0 ? (
              <p className="m-0 px-2.5 py-2 text-xs text-muted">{t('canvas.searchEmpty')}</p>
            ) : (
              items.map((item, idx) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => pick(item.id)}
                  onMouseEnter={() => setActiveIndex(idx)}
                  className={cx(
                    'motion-fast flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors',
                    idx === activeIndex ? 'bg-panel-2 text-fg' : 'text-muted hover:bg-panel-2/60',
                  )}
                >
                  {item.mark}
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-[13px] font-medium text-fg">{item.title}</span>
                    <span className="block truncate font-mono text-[11px] text-dim">{item.subtitle}</span>
                  </span>
                </button>
              ))
            )}
          </div>
        </PopoverContent>
      </Popover>

      {canEdit && (
        <>
          <span aria-hidden className="mx-0.5 h-4 w-px shrink-0 bg-line" />
          <Button
            size="sm"
            variant="ghost"
            aria-label={t('copilot.toolbarButton')}
            onClick={onOpenCopilot}
            className="!h-7 shrink-0 gap-1.5 px-2 text-xs text-accent-text hover:bg-accent-soft"
          >
            <Sparkles size={13} aria-hidden className="text-accent-fg" />
            <span className="max-md:hidden">{t('copilot.toolbarButton')}</span>
          </Button>
        </>
      )}
    </div>
  );
}
