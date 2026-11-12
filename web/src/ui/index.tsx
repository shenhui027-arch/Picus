import type { ButtonHTMLAttributes, ReactNode } from 'react';

/**
 * The shared interface parts. Pages build from these so the console reads as one product;
 * add a part here the second time a page needs it, not the first.
 */

const buttonStyles = {
  primary: 'bg-accent font-semibold text-white hover:brightness-110',
  secondary: 'border border-line-strong bg-panel font-medium text-fg hover:bg-panel-2',
  ghost: 'font-medium text-accent-fg hover:bg-panel',
  success: 'border border-ok-line bg-ok-soft font-medium text-ok hover:brightness-125',
  danger: 'border border-[#7f1d1d] bg-bad-soft font-medium text-[#fca5a5] hover:brightness-125',
};

/** One solid `primary` button per screen; everything else is `secondary` or `ghost`. */
export function Button({ variant = 'secondary', size = 'md', className = '', ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: keyof typeof buttonStyles; size?: 'sm' | 'md' }) {
  return (
    <button
      type="button"
      {...props}
      className={`inline-flex shrink-0 items-center justify-center gap-1.5 rounded-lg text-[13px] disabled:cursor-not-allowed disabled:opacity-60 ${size === 'sm' ? 'h-7 px-2.5' : 'h-[34px] px-3'} ${buttonStyles[variant]} ${className}`}
    />
  );
}

/** The top of a page: its name, one sentence on what it is for, and the page's actions on the right. */
export function PageHeader({ title, description, actions }: { title: string; description?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
      <div className="min-w-0 flex-[1_1_320px]">
        <h1 className="text-xl font-semibold leading-7">{title}</h1>
        {description && <p className="mt-0.5 text-[13px] leading-5 text-muted">{description}</p>}
      </div>
      {actions}
    </header>
  );
}

/** The standard page body: padding and vertical rhythm under the shell. */
export function Page({ children }: { children: ReactNode }) {
  return <div className="flex flex-col gap-4 px-7 py-5">{children}</div>;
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

export type Tone = 'ok' | 'warn' | 'bad' | 'info' | 'accent' | 'neutral';

const toneStyles: Record<Tone, string> = {
  ok: 'bg-[#0f2a1a] text-ok',
  warn: 'bg-[#2a1f0a] text-warn',
  bad: 'bg-bad-soft text-[#fca5a5]',
  info: 'bg-[#0f1f33] text-[#60a5fa]',
  accent: 'bg-accent-soft text-[#c4b5fd]',
  neutral: 'bg-panel-2 text-muted',
};

/** A status label. Pass the meaning (`tone`), never a color; the text carries the status itself. */
export function StatusPill({ tone, children }: { tone: Tone; children: ReactNode }) {
  return <span className={`inline-block shrink-0 whitespace-nowrap rounded px-1.5 text-xs font-semibold leading-5 ${toneStyles[tone]}`}>{children}</span>;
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
      <span className="text-dim">{label}</span>
      {children}
    </span>
  );
}

/** A prominent warning above the content it affects; for a state the user must fix, not a passing error. */
export function WarningBanner({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div role="alert" className="flex flex-col gap-0.5 rounded-[10px] border border-warn/40 bg-warn-soft px-4 py-3">
      <p className="text-sm font-semibold text-warn">{title}</p>
      {children && <p className="text-[13px] leading-5 text-fg">{children}</p>}
    </div>
  );
}

/** The footer of a paged table: which rows are showing, and the way to the other pages. */
export function Pagination({ page, pageSize, total, onPage }: { page: number; pageSize: number; total: number; onPage: (page: number) => void }) {
  const pages = Math.max(1, Math.ceil(total / pageSize));
  // A page past the end (a stale link) is shown as the last page, so the range never runs backwards.
  const current = Math.min(Math.max(1, page), pages);
  const from = total === 0 ? 0 : (current - 1) * pageSize + 1;
  return (
    <nav aria-label="分页" className="flex items-center gap-2 border-t border-panel-2 px-4 py-2.5 text-[13px] text-muted">
      <span className="flex-1">{total === 0 ? '共 0 条' : `第 ${from}–${Math.min(current * pageSize, total)} 条，共 ${total} 条`}</span>
      <Button size="sm" disabled={current <= 1} onClick={() => onPage(current - 1)}>上一页</Button>
      <Button size="sm" disabled={current >= pages} onClick={() => onPage(current + 1)}>下一页</Button>
    </nav>
  );
}
