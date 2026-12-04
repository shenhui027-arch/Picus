import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../../ui/cx';
import { boxes, paneIds, type Divider } from './layout';
import type { TerminalPane } from './pane';
import { PaneView } from './PaneView';
import type { Tab } from './tabs';

/** The smallest a pane may be dragged to, in pixels. */
const minPane = 90;

function DividerHandle({ divider, area, onRatio }: { divider: Divider; area: React.RefObject<HTMLDivElement | null>; onRatio: (ratio: number) => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const [dragging, setDragging] = useState(false);
  const row = divider.dir === 'row';
  const { parent } = divider;
  const style = row
    ? { left: `${divider.at * 100}%`, top: `${parent.y * 100}%`, height: `${parent.h * 100}%` }
    : { top: `${divider.at * 100}%`, left: `${parent.x * 100}%`, width: `${parent.w * 100}%` };

  const ratioAt = (event: React.PointerEvent) => {
    const rect = area.current?.getBoundingClientRect();
    if (!rect) return null;
    const size = row ? rect.width * parent.w : rect.height * parent.h;
    const offset = row ? event.clientX - rect.left - parent.x * rect.width : event.clientY - rect.top - parent.y * rect.height;
    const min = Math.min(0.45, minPane / Math.max(size, 1));
    return Math.min(1 - min, Math.max(min, offset / size));
  };

  return (
    <div
      role="separator"
      aria-orientation={row ? 'vertical' : 'horizontal'}
      aria-label={t('pane.divider')}
      style={style}
      className={cx('group absolute z-10 touch-none', row ? '-ml-[3px] w-[7px] cursor-col-resize' : '-mt-[3px] h-[7px] cursor-row-resize')}
      onPointerDown={event => {
        if (event.button !== 0) return;
        event.preventDefault();
        event.currentTarget.setPointerCapture(event.pointerId);
        setDragging(true);
      }}
      onPointerMove={event => {
        if (!dragging) return;
        const ratio = ratioAt(event);
        if (ratio !== null) onRatio(ratio);
      }}
      onPointerUp={() => setDragging(false)}
      onPointerCancel={() => setDragging(false)}
    >
      <span
        aria-hidden
        className={cx(
          'motion-fast absolute bg-line transition-colors group-hover:bg-accent-fg/60',
          row ? 'inset-y-0 left-[3px] w-px' : 'inset-x-0 top-[3px] h-px',
          dragging && 'bg-accent-fg',
        )}
      />
    </div>
  );
}

/** One tab's panes, laid out from its tree; every tab stays mounted so its terminals keep their size and scrollback. */
export function TabView({ tab, active, panes, info, onFocusPane, onClosePane, onToggleMaximize, onRatio }: {
  tab: Tab;
  active: boolean;
  panes: (id: string) => TerminalPane;
  /** What a pane shows of the window its shell is in; `host` only when the workspace holds several. */
  info: (paneId: string) => { over: boolean; recorded: boolean; host?: string; root: boolean };
  onFocusPane: (paneId: string) => void;
  onClosePane: (paneId: string) => void;
  onToggleMaximize: (paneId: string) => void;
  onRatio: (splitId: string, ratio: number) => void;
}) {
  const area = useRef<HTMLDivElement>(null);
  const { panes: layout, dividers } = boxes(tab.layout);
  const ids = paneIds(tab.layout);
  const multiple = ids.length > 1;
  const full = { x: 0, y: 0, w: 1, h: 1 };

  return (
    <div
      ref={area}
      role="tabpanel"
      id={`panel-${tab.id}`}
      aria-labelledby={`tab-${tab.id}`}
      inert={!active || undefined}
      className={cx('motion-fast absolute inset-0 transition-[opacity,visibility]', active ? 'visible opacity-100' : 'invisible opacity-0')}
    >
      {ids.map((id, index) => {
        const own = info(id);
        return (
        <PaneView
          key={id}
          pane={panes(id)}
          box={tab.maximized ? (tab.maximized === id ? full : layout.get(id)!) : layout.get(id)!}
          index={index + 1}
          multiple={multiple}
          focused={tab.focused === id}
          maximized={tab.maximized === id}
          hidden={!!tab.maximized && tab.maximized !== id}
          windowOver={own.over}
          recorded={own.recorded}
          host={own.host}
          root={own.root}
          onFocus={() => onFocusPane(id)}
          onClose={() => onClosePane(id)}
          onToggleMaximize={() => onToggleMaximize(id)}
        />
        );
      })}
      {!tab.maximized && dividers.map(divider => <DividerHandle key={divider.splitId} divider={divider} area={area} onRatio={ratio => onRatio(divider.splitId, ratio)} />)}
    </div>
  );
}
