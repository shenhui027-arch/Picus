import { CircleHelp, Info } from 'lucide-react';
import { useId } from 'react';

/**
 * An icon that explains something on hover or keyboard focus, in place of a line of text that would
 * always be on screen. The explanation is the button's description, so screen readers read it too.
 */
export function InfoTip({ label, text, align = 'start', icon = 'info', boxed = false }: { label: string; text: string; align?: 'start' | 'end'; icon?: 'info' | 'help'; boxed?: boolean }) {
  const id = useId();
  const Icon = icon === 'help' ? CircleHelp : Info;
  return (
    <span className="group relative inline-flex align-middle">
      <button type="button" aria-label={label} aria-describedby={id} className={`grid place-items-center text-dim transition-colors hover:text-fg focus-visible:text-fg ${boxed ? 'h-8 w-8 rounded-lg border border-line-strong bg-panel' : 'h-5 w-5 rounded'}`}>
        <Icon size={boxed ? 16 : 14} strokeWidth={1.8} aria-hidden />
      </button>
      <span
        role="tooltip"
        id={id}
        className={`topo-tip pointer-events-none absolute top-full z-30 mt-1.5 w-max max-w-[220px] rounded-lg border border-line-strong bg-panel-2 px-2.5 py-1.5 text-left text-xs font-normal leading-[18px] text-fg shadow-lg ${align === 'end' ? 'right-0' : 'left-0'}`}
      >
        {text}
      </span>
    </span>
  );
}
