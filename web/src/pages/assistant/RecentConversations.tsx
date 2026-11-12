import { Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import { NavLink } from 'react-router';
import { Tooltip } from '../../ui';
import { useConversations } from './api';

function Recent() {
  const { t } = useTranslation('assistant');
  const conversations = useConversations(5);
  const items = conversations.data?.items ?? [];
  // A failed or empty list leaves the rest of the sidebar untouched; the assistant page reports its own errors.
  if (items.length === 0) return null;
  return (
    <div className="flex flex-col gap-px">
      <span className="px-2 pb-1 pt-3 text-[13px] font-semibold">{t('conversations')}</span>
      {items.slice(0, 5).map(item => {
        const title = item.title || t('newConversation');
        return (
          <Tooltip key={item.id} content={title} side="right">
            <NavLink
              to={`/assistant/${item.id}`}
              className={({ isActive }) => `motion-fast flex min-h-[30px] items-center rounded-lg px-2.5 text-sm transition-colors ${isActive ? 'bg-panel-2 font-medium text-white' : 'text-muted hover:bg-panel hover:text-fg'}`}
            >
              <span className="truncate">{title}</span>
            </NavLink>
          </Tooltip>
        );
      })}
    </div>
  );
}

/** The sidebar's conversations section: the latest few conversations. Shown only when there is something to list. */
export function RecentConversations() {
  // The namespace loads on demand; without its own boundary the whole sidebar would wait for it.
  return (
    <Suspense fallback={null}>
      <Recent />
    </Suspense>
  );
}
