import type { NavItem } from '../app/nav';

/** Stands in for a page that a later milestone builds, and says so plainly. */
export function ComingPage({ item }: { item: NavItem }) {
  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <header>
        <h1 className="text-xl font-semibold leading-7">{item.label}</h1>
        <p className="mt-0.5 text-[13px] text-muted">{item.summary}</p>
      </header>
      <section className="flex items-start gap-3 rounded-[10px] border border-line bg-panel px-4 py-3.5">
        <item.icon size={18} strokeWidth={1.8} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
        <div>
          <h2 className="text-sm font-semibold">这个页面还没有实现</h2>
          <p className="mt-1 text-[13px] text-muted">它排在里程碑 {item.milestone}。界面长什么样，见 docs/原型 里对应的那一屏。</p>
        </div>
      </section>
    </div>
  );
}
