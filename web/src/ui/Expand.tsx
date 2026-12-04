import { useState, type ReactNode } from 'react';
import { cx } from './cx';

/**
 * A region that opens and closes by animating its height (the grid-rows technique), fading its
 * content with it. The content mounts on first open and stays, so closing can animate.
 */
export function Expand({ open, id, children, className }: { open: boolean; id?: string; children: ReactNode; className?: string }) {
  const [opened, setOpened] = useState(open);
  if (open && !opened) setOpened(true);
  return (
    <div
      id={id}
      inert={!open}
      className={cx(
        'motion-base grid transition-[grid-template-rows,opacity]',
        open ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0',
        className,
      )}
    >
      <div className="min-h-0 overflow-hidden">{opened && children}</div>
    </div>
  );
}
