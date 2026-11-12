import { LogOut } from 'lucide-react';
import { NavLink, Outlet } from 'react-router';
import { RecentConversations } from '../pages/assistant/RecentConversations';
import { useLogout, useSystemInfo, type User } from '../lib/session';
import { navGroups, settingsItem, type NavItem } from './nav';

const roleLabel: Record<User['role'], string> = { admin: '管理员', operator: '运维', viewer: '只读' };

function NavEntry({ item }: { item: NavItem }) {
  return (
    <NavLink
      to={item.path}
      end={item.path === '/'}
      className={({ isActive }) =>
        `flex min-h-[30px] items-center gap-2.5 rounded-lg px-2.5 text-sm ${isActive ? 'bg-[#1f1f29] font-medium text-white' : 'text-muted hover:bg-panel hover:text-fg'}`
      }
    >
      <item.icon size={16} strokeWidth={1.8} aria-hidden />
      <span className="flex-1">{item.label}</span>
    </NavLink>
  );
}

/** The console frame: the grouped sidebar on the left, the current page on the right. */
export function AppShell({ user }: { user: User }) {
  const info = useSystemInfo();
  const logout = useLogout();
  return (
    <div className="flex h-full">
      <nav aria-label="主导航" className="flex w-[232px] shrink-0 flex-col gap-3 overflow-y-auto border-r border-panel-2 bg-sidebar px-3 py-3.5">
        <div className="flex items-center gap-2.5 px-2 pb-1 pt-1">
          <svg aria-hidden width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="var(--color-accent-fg)" strokeWidth="1.8" strokeLinecap="round">
            <circle cx="6" cy="6" r="2.5" /><circle cx="18" cy="9" r="2.5" /><circle cx="9" cy="18" r="2.5" />
            <path d="M8.3 7 15.6 8.4M7 8.3 8.4 15.6M16.4 11 10.8 16.4" />
          </svg>
          <span className="text-base font-semibold text-white">Picus</span>
          {info.data && <span className="ml-auto font-mono text-[11px] text-dim">{info.data.version}</span>}
        </div>
        <div className="flex items-center gap-2.5 px-2">
          <span aria-hidden className="grid size-7 place-items-center rounded-full bg-line text-[11px] font-semibold">
            {user.username.slice(0, 2).toUpperCase()}
          </span>
          <span className="flex min-w-0 flex-1 flex-col leading-[17px]">
            <span className="truncate text-[13px] font-semibold">{user.display_name || user.username}</span>
            <span className="truncate text-xs text-dim">{info.data ? info.data.site.name : roleLabel[user.role]}</span>
          </span>
          <button type="button" aria-label="退出登录" title="退出登录" onClick={() => logout.mutate()} className="grid size-7 place-items-center rounded-md text-dim hover:bg-panel hover:text-fg">
            <LogOut size={15} aria-hidden />
          </button>
        </div>
        <div className="flex flex-col gap-px">
          {navGroups.map(group => (
            <div key={group.label ?? 'top'} className="flex flex-col gap-px">
              {group.label && <span className="px-2 pb-1 pt-3 text-[13px] font-semibold">{group.label}</span>}
              {group.items.map(item => <NavEntry key={item.path} item={item} />)}
            </div>
          ))}
        </div>
        <RecentConversations />
        <div className="mt-auto border-t border-panel-2 pt-2">
          <NavEntry item={settingsItem} />
        </div>
      </nav>
      <main className="min-w-0 flex-1 overflow-y-auto">
        <Outlet />
      </main>
    </div>
  );
}
