import type { UseQueryResult } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatRecent } from '../../lib/format';
import { useTimezone, type ComponentStatus } from '../../lib/session';
import { Button, StatusDot, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { probeText } from '../settings/parts';
import { HomePanel } from './parts';

const tones: Record<ComponentStatus['status'], Tone> = { ok: 'ok', down: 'bad', not_configured: 'neutral' };

export function ComponentsStrip({ query, admin = false, id, className }: { query: UseQueryResult<ComponentStatus[]>; admin?: boolean; id?: string; className?: string }) {
  const { t } = useTranslation('home');
  const { data } = query;
  const timezone = useTimezone();
  const down = data?.filter(component => component.status === 'down').length ?? 0;
  return (
    <HomePanel
      id={id}
      title={down > 0 ? t('components.down', { count: down }) : t('components.title')}
      warning={query.isError && data ? t('coverage.staleSource', { time: formatRecent(query.dataUpdatedAt, timezone) }) : undefined}
      className={cx(down > 0 && 'border-bad-line', className)}
      action={admin && (
        <Link to="/settings/datasources" aria-label={t('components.details')} className={panelLinkQuiet}>
          <ChevronRight size={16} aria-hidden />
        </Link>
      )}
    >
      {data ? (
        <ul className="watch-components px-4 py-2.5 text-[13px]">
          {data.map(component => {
            const role = t(`components.role.${component.name}`, { defaultValue: component.role });
            const detail = `${role} · ${t(`components.status.${component.status}`)} · ${probeText(t, component)}`;
            return (
              <li key={component.name}>
                <Tooltip content={detail}>
                  <span tabIndex={0} aria-label={`${component.name}: ${detail}`} className={cx('inline-flex items-center gap-1.5 rounded-md bg-panel-2/60 px-2.5 py-1 text-xs outline-offset-2', component.status === 'down' && 'bg-bad-soft text-bad-text')}>
                    <StatusDot tone={query.isError ? 'neutral' : tones[component.status]} size="xs" />
                    <span className="truncate font-medium">{component.name}</span>
                    <span className="hidden truncate text-muted @[460px]:inline">{component.status === 'ok' ? role : t(`components.status.${component.status}`)}</span>
                  </span>
                </Tooltip>
              </li>
            );
          })}
        </ul>
      ) : query.isError ? (
        <span className="flex items-center gap-2 px-4 py-3 text-muted">
          {t('loadFailed')}
          <Button size="sm" variant="ghost" onClick={() => void query.refetch()}>{t('retry')}</Button>
        </span>
      ) : (
        <div aria-hidden className="watch-components gap-y-2 px-4 py-3">
          {[64, 72, 40, 44, 84, 56].map(width => <span key={width} className="ui-skeleton h-3" style={{ width }} />)}
        </div>
      )}
    </HomePanel>
  );
}

const panelLinkQuiet = 'motion-fast grid size-8 pointer-coarse:size-11 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg';
