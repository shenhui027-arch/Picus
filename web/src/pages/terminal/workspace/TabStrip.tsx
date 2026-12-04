import { Check, ChevronDown, Plus, RadioTower, Server, X } from 'lucide-react';
import { useRef, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { BarButton } from './bits';
import type { Tab } from './tabs';

interface Drag {
  id: string;
  pointer: number;
  startX: number;
  dx: number;
  started: boolean;
  from: number;
  to: number;
  lefts: number[];
  widths: number[];
  gap: number;
}

interface TabMarks { activity: boolean; ended: boolean; broadcast: boolean }

function RenameField({ initial, onDone }: { initial: string; onDone: (value: string | null, byKey: boolean) => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const done = useRef(false);
  const finish = (value: string | null, byKey = false) => {
    if (done.current) return;
    done.current = true;
    onDone(value, byKey);
  };
  return (
    <input
      autoFocus
      aria-label={t('tabs.renameLabel')}
      defaultValue={initial}
      maxLength={60}
      onFocus={event => event.currentTarget.select()}
      onPointerDown={event => event.stopPropagation()}
      onKeyDown={event => {
        event.stopPropagation();
        if (event.key === 'Enter') finish(event.currentTarget.value, true);
        if (event.key === 'Escape') finish(null, true);
      }}
      onBlur={event => finish(event.currentTarget.value)}
      className="h-5 min-w-0 flex-1 rounded border border-accent-fg bg-bg px-1 text-xs text-fg outline-none"
      data-quiet-focus
    />
  );
}

export function TabStrip({ tabs, active, title, marks, canOpen, onActivate, onClose, onCloseOthers, onDuplicate, onRename, onReorder, onNew, hosts, onNewOn, onAddHost, onMenuClosed }: {
  tabs: Tab[];
  active: string;
  title: (tab: Tab) => string;
  marks: (tab: Tab) => TabMarks;
  canOpen: boolean;
  onActivate: (id: string) => void;
  onClose: (id: string) => void;
  onCloseOthers: (id: string) => void;
  onDuplicate: (id: string) => void;
  onRename: (id: string, title: string | null) => void;
  onReorder: (from: number, to: number) => void;
  onNew: () => void;
  /** The hosts whose windows the workspace holds; `current` is the one a plain new tab opens in. */
  hosts: { id: number; name: string; root: boolean; canOpen: boolean; current: boolean }[];
  onNewOn: (windowId: number) => void;
  onAddHost: () => void;
  onMenuClosed: () => void;
}) {
  const { t } = useTranslation('terminalWorkspace');
  const refs = useRef(new Map<string, HTMLDivElement>());
  const [drag, setDrag] = useState<Drag | null>(null);
  const [editing, setEditing] = useState<string | null>(null);
  const renameAfterMenu = useRef<string | null>(null);
  const [menu, setMenu] = useState<{ id: string; x: number; y: number } | null>(null);

  function offset(index: number): number {
    if (!drag?.started) return 0;
    if (index === drag.from) return drag.dx;
    const shift = drag.widths[drag.from] + drag.gap;
    if (drag.from < drag.to && index > drag.from && index <= drag.to) return -shift;
    if (drag.to < drag.from && index >= drag.to && index < drag.from) return shift;
    return 0;
  }

  function move(event: React.PointerEvent, current: Drag) {
    const dx = event.clientX - current.startX;
    if (!current.started && Math.abs(dx) < 5) return;
    let { lefts, widths, gap } = current;
    if (!current.started) {
      const rects = tabs.map(tab => refs.current.get(tab.id)?.getBoundingClientRect());
      lefts = rects.map(rect => rect?.left ?? 0);
      widths = rects.map(rect => rect?.width ?? 0);
      gap = rects.length > 1 && rects[0] && rects[1] ? Math.max(0, rects[1].left - rects[0].right) : 0;
    }
    const center = lefts[current.from] + widths[current.from] / 2 + dx;
    let to = 0;
    lefts.forEach((left, index) => { if (index !== current.from && left + widths[index] / 2 < center) to += 1; });
    setDrag({ ...current, started: true, dx, to, lefts, widths, gap });
  }

  const menuTab = menu ? tabs.find(tab => tab.id === menu.id) : undefined;

  return (
    <div className="flex h-9 shrink-0 items-end gap-1 border-b border-panel-2 bg-sidebar pl-1.5 pr-2">
      <div
        role="tablist"
        aria-label={t('tabs.label')}
        className="flex min-w-0 flex-1 items-end gap-0.5 overflow-x-auto pt-1 [scrollbar-width:none]"
        onKeyDown={event => {
          // Only a tab takes these keys (not the new-tab button beside them, the one thing left when every tab is closed).
          if (!(event.target as Element).closest('[role="tab"]')) return;
          const index = tabs.findIndex(tab => tab.id === active);
          let next = -1;
          if (event.key === 'ArrowRight') next = (index + 1) % tabs.length;
          else if (event.key === 'ArrowLeft') next = (index - 1 + tabs.length) % tabs.length;
          else if (event.key === 'Home') next = 0;
          else if (event.key === 'End') next = tabs.length - 1;
          else if (event.key === 'F2') { event.preventDefault(); setEditing(active); return; }
          else if (event.key === 'Delete') { event.preventDefault(); onClose(active); return; }
          if (next < 0) return;
          event.preventDefault();
          onActivate(tabs[next].id);
          refs.current.get(tabs[next].id)?.focus();
        }}
      >
        {tabs.map((tab, index) => {
          const selected = tab.id === active;
          const mark = marks(tab);
          const name = title(tab);
          const dragged = drag?.started && drag.id === tab.id;
          const style: CSSProperties = { transform: `translateX(${offset(index)}px)` };
          return (
            <div
              key={tab.id}
              ref={element => { if (element) refs.current.set(tab.id, element); else refs.current.delete(tab.id); }}
              role="tab"
              id={`tab-${tab.id}`}
              aria-selected={selected}
              aria-controls={`panel-${tab.id}`}
              tabIndex={selected ? 0 : -1}
              style={style}
              className={cx(
                'term-tab-in group relative flex h-8 w-[180px] min-w-[96px] shrink cursor-default select-none items-center gap-1.5 rounded-t-md pl-2.5 pr-1 text-xs',
                dragged ? 'z-10 shadow-lg shadow-black/40' : 'motion-base transition-[transform,background-color,color]',
                selected ? 'bg-panel font-medium text-fg shadow-[inset_0_2px_0_var(--color-accent-fg)]' : 'text-muted hover:bg-panel/60 hover:text-fg',
              )}
              onPointerDown={event => {
                if (event.button !== 0 || editing === tab.id) return;
                onActivate(tab.id);
                event.currentTarget.setPointerCapture(event.pointerId);
                setDrag({ id: tab.id, pointer: event.pointerId, startX: event.clientX, dx: 0, started: false, from: index, to: index, lefts: [], widths: [], gap: 0 });
              }}
              onPointerMove={event => { if (drag && drag.id === tab.id && drag.pointer === event.pointerId) move(event, drag); }}
              onPointerUp={() => {
                if (drag?.started && drag.from !== drag.to) onReorder(drag.from, drag.to);
                setDrag(null);
              }}
              onPointerCancel={() => setDrag(null)}
              onMouseDown={event => { if (event.button === 1) event.preventDefault(); }}
              onAuxClick={event => { if (event.button === 1) { event.preventDefault(); onClose(tab.id); } }}
              onDoubleClick={() => setEditing(tab.id)}
              onContextMenu={event => {
                event.preventDefault();
                onActivate(tab.id);
                setMenu({ id: tab.id, x: event.clientX, y: event.clientY });
              }}
            >
              <span aria-hidden className="grid size-2 shrink-0 place-items-center">
                {mark.ended ? (
                  <span className="size-2 rounded-full border border-dim" />
                ) : mark.activity && !selected ? (
                  <span className="term-in size-1.5 rounded-full bg-accent-fg" />
                ) : null}
              </span>
              {editing === tab.id ? (
                <RenameField initial={name} onDone={(value, byKey) => { setEditing(null); if (value !== null) onRename(tab.id, value.trim() || null); if (byKey) onMenuClosed(); }} />
              ) : (
                <Tooltip content={name}>
                  <span className="min-w-0 flex-1 truncate">{name}</span>
                </Tooltip>
              )}
              {mark.broadcast && <RadioTower size={12} aria-label={t('broadcast.on')} className="term-in shrink-0 text-warn" />}
              {(mark.ended || (mark.activity && !selected)) && <span className="sr-only">{t(mark.ended ? 'tabs.ended' : 'tabs.activity')}</span>}
              <button
                type="button"
                aria-label={t('tabs.close', { name })}
                tabIndex={-1}
                onPointerDown={event => event.stopPropagation()}
                onClick={() => onClose(tab.id)}
                className={cx(
                  'motion-fast grid size-5 shrink-0 place-items-center rounded transition-[opacity,background-color] hover:bg-panel-2 hover:text-fg',
                  selected ? 'opacity-70 hover:opacity-100' : 'opacity-0 group-hover:opacity-70 focus-visible:opacity-100',
                )}
              >
                <X size={12} aria-hidden />
              </button>
            </div>
          );
        })}
        <div className="flex h-8 shrink-0 items-center pl-0.5">
          <BarButton label={t('cmd.newTab')} shortcut="T" disabled={!canOpen} onClick={onNew}><Plus size={14} aria-hidden /></BarButton>
          <DropdownMenu>
            <Tooltip content={t('hosts.menu')}>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={t('hosts.menu')}
                  className="motion-fast grid h-7 w-4 shrink-0 place-items-center rounded text-dim transition-colors hover:bg-panel-2 hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
                >
                  <ChevronDown size={12} aria-hidden />
                </button>
              </DropdownMenuTrigger>
            </Tooltip>
            <DropdownMenuContent align="start" className="w-60" onCloseAutoFocus={event => { event.preventDefault(); onMenuClosed(); }}>
              <DropdownMenuLabel>{t('hosts.newTabIn')}</DropdownMenuLabel>
              {hosts.map(host => (
                <DropdownMenuItem key={host.id} disabled={!host.canOpen} onSelect={() => onNewOn(host.id)}>
                  <span aria-hidden className={cx('size-1.5 shrink-0 rounded-full', host.canOpen ? 'bg-ok' : 'bg-dim')} />
                  <span className={cx('min-w-0 flex-1 truncate font-mono text-xs', host.root && 'text-bad-text')}>{host.name}</span>
                  {host.current && <Check size={13} aria-hidden className="shrink-0 text-muted" />}
                </DropdownMenuItem>
              ))}
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={onAddHost}><Server size={14} aria-hidden className="text-muted" />{t('hosts.add')}</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>

      <DropdownMenu open={!!menu} onOpenChange={open => { if (!open) setMenu(null); }}>
        <DropdownMenuTrigger asChild>
          <span aria-hidden style={{ position: 'fixed', left: menu?.x ?? 0, top: menu?.y ?? 0, width: 0, height: 0 }} />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="w-48" onCloseAutoFocus={event => {
          event.preventDefault();
          // Rename opens once the menu is gone, so its focus handling cannot take the field's focus away.
          const rename = renameAfterMenu.current;
          renameAfterMenu.current = null;
          if (rename) setEditing(rename);
          else onMenuClosed();
        }}>
          {menuTab && (
            <>
              <DropdownMenuItem onSelect={() => { renameAfterMenu.current = menuTab.id; }}>{t('tabs.rename')}</DropdownMenuItem>
              <DropdownMenuItem disabled={!canOpen} onSelect={() => onDuplicate(menuTab.id)}>{t('tabs.duplicate')}</DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={() => onClose(menuTab.id)}>{t('tabs.closeTab')}</DropdownMenuItem>
              <DropdownMenuItem disabled={tabs.length < 2} onSelect={() => onCloseOthers(menuTab.id)}>{t('tabs.closeOthers')}</DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
