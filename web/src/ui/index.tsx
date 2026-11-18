import type { ReactNode } from 'react';
import { Badge, type Tone } from './Badge';

/**
 * The shared interface parts. Pages build from these so the console reads as one product;
 * add a part here the second time a page needs it, not the first.
 * Parts that wrap a Radix primitive (behavior) live in their own files; styling is ours.
 */

export { AskAssistant } from './AskAssistant';
export { Badge, type Tone } from './Badge';
export { Button, buttonClass } from './Button';
export { ToggleChips, type ChipOption } from './Chips';
export { Count } from './Count';
export { ConfirmDialog, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger } from './Dialog';
export { Drawer, useKept } from './Drawer';
export { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from './DropdownMenu';
export { IconButton } from './IconButton';
export { InfoTip } from './InfoTip';
export { Labels } from './Labels';
export { Field, Input, Textarea } from './Input';
export { Monogram } from './Monogram';
export { useArrivals, useLeaving } from './motion';
export { Pagination } from './Pagination';
export { Popover, PopoverContent, PopoverTrigger } from './Popover';
export { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectSeparator, SelectTrigger, SelectValue } from './Select';
export { Spinner } from './Spinner';
export { Switch } from './Switch';
export { Table, TBody, Td, Th, THead, Tr } from './Table';
export { Tabs, TabsContent, TabsList, TabsTrigger } from './Tabs';
export { TagInput } from './TagInput';
export { Ago, Swap } from './Time';
export { toast, Toaster } from './Toast';
export { Tooltip, TooltipProvider } from './Tooltip';

/** The top of a page: its name and the page's actions on the right. `description` is for the rare page whose name cannot say what it is; the default is none. */
export function PageHeader({ title, description, actions, className = '' }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; className?: string }) {
  return (
    <header className={`flex flex-wrap items-center gap-x-3 gap-y-2.5 ${className}`}>
      <div className="min-w-0 flex-[1_1_240px]">
        <h1 className="text-xl font-semibold leading-7">{title}</h1>
        {description && <p className="mt-0.5 text-[13px] leading-5 text-muted">{description}</p>}
      </div>
      {actions}
    </header>
  );
}

/** The standard page body: padding and vertical rhythm under the shell. */
export function Page({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`flex flex-col gap-4 px-4 py-5 md:px-7 ${className}`}>{children}</div>;
}

/** A bordered surface, optionally with a title row. Panels do not nest. */
export function Panel({ title, actions, children, className = '' }: { title?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={`rounded-[10px] border border-line bg-panel ${className}`}>
      {title && (
        <div className="flex items-center gap-3 border-b border-panel-2 px-4 py-3">
          <h2 className="min-w-0 flex-1 text-sm font-semibold">{title}</h2>
          {actions}
        </div>
      )}
      {children}
    </section>
  );
}

/** A status label: a Badge under the name the pages already use. */
export function StatusPill({ tone, children }: { tone: Tone; children: ReactNode }) {
  return <Badge tone={tone}>{children}</Badge>;
}

/** Shown in place of content that is empty, loading or failed: say why, and what to do next. */
export function EmptyState({ title, children, action, tone = 'neutral' }: { title: string; children?: ReactNode; action?: ReactNode; tone?: 'neutral' | 'bad' }) {
  return (
    <div role={tone === 'bad' ? 'alert' : 'status'} className="flex flex-col items-start gap-2 px-4 py-6">
      <p className={`text-sm font-semibold ${tone === 'bad' ? 'text-bad' : ''}`}>{title}</p>
      {children && <p className="text-[13px] leading-5 text-muted">{children}</p>}
      {action}
    </div>
  );
}

/** A labelled value in a filter bar, such as 时间 / 最近 1 小时. */
export function FilterBox({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="inline-flex h-8 items-center gap-2 rounded-lg border border-line bg-panel px-3 text-[13px]">
      <span className="shrink-0 whitespace-nowrap text-dim">{label}</span>
      {children}
    </span>
  );
}

/** A prominent warning above the content it affects; for a state the user must fix, not a passing error. */
export function WarningBanner({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-[10px] border border-warn/40 bg-warn-soft px-4 py-3">
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <p className="text-sm font-semibold text-warn">{title}</p>
        {children && <p className="text-[13px] leading-5 text-fg">{children}</p>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
