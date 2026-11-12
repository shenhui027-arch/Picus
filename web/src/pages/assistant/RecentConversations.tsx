import { NavLink } from 'react-router';
import { useConversations } from './api';

/** The sidebar's 会话 section: the latest few conversations. Shown only when there is something to list. */
export function RecentConversations() {
  const conversations = useConversations(5);
  const items = conversations.data?.items ?? [];
  // A failed or empty list leaves the rest of the sidebar untouched; the assistant page reports its own errors.
  if (items.length === 0) return null;
  return (
    <div className="flex flex-col gap-px">
      <span className="px-2 pb-1 pt-3 text-[13px] font-semibold">会话</span>
      {items.slice(0, 5).map(item => (
        <NavLink
          key={item.id}
          to={`/assistant/${item.id}`}
          title={item.title || '新会话'}
          className={({ isActive }) => `flex min-h-[30px] items-center rounded-lg px-2.5 text-sm ${isActive ? 'bg-[#1f1f29] font-medium text-white' : 'text-muted hover:bg-panel hover:text-fg'}`}
        >
          <span className="truncate">{item.title || '新会话'}</span>
        </NavLink>
      ))}
    </div>
  );
}
