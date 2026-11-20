import { useTranslation } from 'react-i18next';
import { NavLink } from 'react-router';
import { useConversations } from './api';

const shown = 3;

/**
 * The latest few conversations, hung under the assistant's entry in the sidebar like its children.
 * Shown only when there is something to list.
 */
export function RecentConversations() {
  // The sidebar must not wait for this namespace: until it has loaded the section is simply absent.
  const { t, ready } = useTranslation('assistant', { useSuspense: false });
  const conversations = useConversations(shown);
  const items = conversations.data?.items ?? [];
  // A failed or empty list leaves the rest of the sidebar untouched; the assistant page reports its own errors.
  if (items.length === 0 || !ready) return null;
  return (
    <div className="ml-[17px] flex flex-col border-l border-line py-0.5 pl-2">
      {items.slice(0, shown).map(item => (
        <NavLink
          key={item.id}
          to={`/assistant/${item.id}`}
          title={item.title || t('newConversation')}
          className={({ isActive }) =>
            `relative flex min-h-[26px] items-center rounded-md px-2 text-[13px] motion-fast transition-colors before:absolute before:inset-y-1.5 before:-left-[9px] before:w-px before:rounded-full ${
              isActive ? 'font-medium text-fg before:bg-accent-fg' : 'text-dim before:bg-transparent hover:bg-panel hover:text-fg'
            }`
          }
        >
          <span className="truncate">{item.title || t('newConversation')}</span>
        </NavLink>
      ))}
    </div>
  );
}
