import { forwardRef, type ComponentProps, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { keyLabel } from './shortcuts';

/** A key combination as printed in tooltips and the help. */
export function Kbd({ children }: { children: ReactNode }) {
  return <kbd className="rounded border border-line-strong bg-bg px-1 py-px font-mono text-[11px] leading-4 text-muted">{children}</kbd>;
}

/**
 * A small icon button of the workspace's bars. `label` is its accessible name; the tooltip adds the
 * shortcut when there is one. It forwards its ref, so it can be a popover trigger.
 */
export const BarButton = forwardRef<HTMLButtonElement, ComponentProps<'button'> & { label: string; shortcut?: string; active?: boolean }>(
  function BarButton({ label, shortcut, active, className, ...props }, ref) {
    const button = (
      <button
        ref={ref}
        type="button"
        aria-label={label}
        aria-keyshortcuts={shortcut ? `Alt+Shift+${shortcut}` : undefined}
        aria-pressed={active}
        {...props}
        className={cx(
          'motion-fast grid size-7 shrink-0 place-items-center rounded-md transition-[background-color,color,transform] active:scale-95 disabled:pointer-events-none disabled:opacity-40 data-[state=open]:bg-panel-2 data-[state=open]:text-fg',
          active ? 'bg-accent-soft text-accent-text hover:bg-accent-soft' : 'text-dim hover:bg-panel-2 hover:text-fg',
          className,
        )}
      />
    );
    const tip = shortcut ? <span className="flex items-center gap-2">{label}<Kbd>{keyLabel(shortcut)}</Kbd></span> : label;
    return <Tooltip content={tip} side="bottom">{props.disabled ? <span tabIndex={0} className="inline-flex rounded-md">{button}</span> : button}</Tooltip>;
  },
);

/** Whether the window's shells are recorded: a quiet dot and word; the tooltip says what it means. */
export function RecordingMark({ recorded, className = '' }: { recorded: boolean; className?: string }) {
  const { t } = useTranslation('terminalWorkspace');
  return (
    <Tooltip content={t(recorded ? 'recording.onHint' : 'recording.offHint')}>
      <span tabIndex={0} className={cx('inline-flex shrink-0 items-center gap-1.5 rounded text-xs', recorded ? 'text-muted' : 'text-dim', className)}>
        {recorded && <span aria-hidden className="size-1.5 rounded-full bg-bad" />}
        {t(recorded ? 'recording.on' : 'recording.off')}
      </span>
    </Tooltip>
  );
}

/** The reason a shell ended or was refused, in words; a code nobody translated shows as it came. */
export function useEndText() {
  const { t } = useTranslation('terminalWorkspace');
  return ({ reason, detail }: { reason: string; detail: string }) => {
    const title = t(`end.${reason}`, { defaultValue: reason });
    let note = '';
    if (reason === 'exit' && detail) note = t('endDetail.exit', { code: detail });
    else if (reason === 'window_ended' && detail) note = t(`windowEnd.${detail}`, { defaultValue: detail });
    else if (detail && reason !== 'exit') note = t(`end.${detail}`, { defaultValue: detail });
    return { title, note };
  };
}

/** Reasons after which this pane cannot start a new shell: the window is over, or the shell exited (its pane closes, and the server ends the window with its last shell). */
export const windowOverReasons = new Set(['exit', 'window_expired', 'window_ended', 'window_not_active', 'not_found', 'terminal_not_requester', 'user_revoked', 'scope_changed']);
