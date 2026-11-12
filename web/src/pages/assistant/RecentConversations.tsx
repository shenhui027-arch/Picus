import { useTranslation } from 'react-i18next';
import { NavLink } from 'react-router';
import { useConversations } from './api';

/** The sidebar's conversations section: the latest few. Shown only when there is something to list. */
export function RecentConversations() {
  // The sidebar must not wait for this namespace: until it has loaded the section is simply absent.
  const { t, ready } = useTranslation('assistant', { useSuspense: false });
  const conversations = useConversations(5);
  const items = conversations.data?.items ?? [];
  // A failed or empty list leaves the rest of the sidebar untouched; the assistant page reports its own errors.
  if (items.length === 0 || !ready) return null;
  return (
    <div className="flex flex-col gap-px">
      <span className="px-2 pb-1 pt-3 text-[13px] font-semibold">{t('sidebar')}</span>
      {items.slice(0, 5).map(item => (
        <NavLink
          key={item.id}
          to={`/assistant/${item.id}`}
          title={item.title || t('newConversation')}
          className={({ isActive }) => `flex min-h-[30px] items-center rounded-lg px-2.5 text-sm motion-fast transition-colors ${isActive ? 'bg-bubble font-medium text-fg' : 'text-muted hover:bg-panel hover:text-fg'}`}
        >
          <span className="truncate">{item.title || t('newConversation')}</span>
        </NavLink>
      ))}
    </div>
  );
}
