import { Link } from 'react-router';
import { allNavItems } from '../app/nav';
import { isBuilt } from '../app/pages';
import { useComponents, useSystemInfo, type ComponentStatus } from '../lib/session';

const statusLabel: Record<ComponentStatus['status'], string> = { ok: '正常', down: '不可用', not_configured: '未配置' };
const statusClass: Record<ComponentStatus['status'], string> = { ok: 'bg-[#0f2a1a] text-ok', down: 'bg-bad-soft text-[#fca5a5]', not_configured: 'bg-panel-2 text-muted' };

/** The home page of the skeleton: what this installation is, and which parts are not built yet. */
export function HomePage() {
  const info = useSystemInfo();
  const components = useComponents();
  const pending = allNavItems.filter(item => !isBuilt(item.path));
  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <header>
        <h1 className="text-xl font-semibold leading-7">首页</h1>
        <p className="mt-0.5 text-[13px] text-muted">
          {info.data ? `${info.data.site.name} · 时间按 ${info.data.site.timezone} 显示` : info.isError ? '系统信息读取失败' : '正在读取系统信息'}
        </p>
      </header>
      <section className="rounded-[10px] border border-line bg-panel px-4 py-3.5">
        <h2 className="text-sm font-semibold">还没有接入任何设备</h2>
        <p className="mt-1 text-[13px] text-muted">接入设备的功能在下一个里程碑（M2）里实现，届时这里会显示资产健康和进行中的事件。</p>
      </section>
      <section className="rounded-[10px] border border-line bg-panel">
        <h2 className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">平台组件</h2>
        {components.isPending && <p role="status" className="px-4 py-3 text-[13px] text-muted">正在检查各组件</p>}
        {components.isError && <p role="alert" className="px-4 py-3 text-[13px] text-bad">组件状态读取失败：{components.error.message}</p>}
        {components.data && (
          <ul className="text-[13px]">
            {components.data.map(component => (
              <li key={component.name} className="flex items-center gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
                <span className="w-28 shrink-0 font-medium">{component.name}</span>
                <span className="w-36 shrink-0 text-muted">{component.role}</span>
                <span className={`shrink-0 rounded px-1.5 text-xs font-semibold leading-5 ${statusClass[component.status]}`}>{statusLabel[component.status]}</span>
                <span className="min-w-0 flex-1 text-muted">{component.detail}</span>
              </li>
            ))}
          </ul>
        )}
      </section>
      <section className="rounded-[10px] border border-line bg-panel">
        <h2 className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">还没有实现的页面</h2>
        <ul className="text-[13px]">
          {pending.map(item => (
            <li key={item.path} className="flex items-center gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
              <item.icon size={16} strokeWidth={1.8} aria-hidden className="shrink-0 text-dim" />
              <Link to={item.path} className="w-24 shrink-0 font-medium text-fg">{item.label}</Link>
              <span className="min-w-0 flex-1 text-muted">{item.summary}</span>
              <span className="shrink-0 rounded bg-panel-2 px-1.5 font-mono text-xs text-muted">{item.milestone}</span>
            </li>
          ))}
        </ul>
      </section>
    </div>
  );
}
