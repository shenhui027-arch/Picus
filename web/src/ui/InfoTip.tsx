import { Info } from 'lucide-react';
import { Tooltip } from './Tooltip';

/**
 * Something worth knowing that is not worth a standing sentence: an info mark that says it on
 * hover or focus. Use it instead of helper text under a title or a field.
 */
export function InfoTip({ children, side }: { children: string; side?: 'top' | 'right' | 'bottom' | 'left' }) {
  return (
    <Tooltip content={children} side={side}>
      <button type="button" aria-label={children} className="motion-fast grid size-6 shrink-0 place-items-center rounded-md text-dim transition-colors hover:text-fg">
        <Info size={15} aria-hidden />
      </button>
    </Tooltip>
  );
}
