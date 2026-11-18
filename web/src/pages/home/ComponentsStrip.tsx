import type { UseQueryResult } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { ComponentStatus } from '../../lib/session';
import { Button, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { probeText } from '../settings/parts';
import { Dot } from './parts';

const tones: Record<ComponentStatus['status'], Tone> = { ok: 'ok', down: 'bad', not_configured: 'neutral' };

/** The platform's own components on one line: quiet while all is well, loud only when one is down. */
export function ComponentsStrip({ query, admin = false, id, className }: { query: UseQueryResult<ComponentStatus[]>; admin?: boolean; id?: string; className?: string }) {
  const { t } = useTranslation('home');
  const { data } = query;
  const down = data?.filter(component => component.status === 'down').length ?? 0;
  return (
    <section
      id={id}
      aria-label={t('components.title')}
      className={cx(
        'motion-base flex min-h-11 scroll-mt-4 items-center gap-3 rounded-[10px] border py-2 pl-4 pr-2 text-xs transition-colors',
        down > 0 ? 'border-bad-line bg-bad-soft' : 'border-line bg-panel',
        className,
      )}
    >
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-1.5">
        <h2 className={cx('font-semibold', down > 0 ? 'text-bad-text' : 'text-dim')}>
          {down > 0 ? t('components.down', { count: down }) : t('components.title')}
        </h2>
        {data ? (
          <ul className="flex flex-wrap items-center gap-x-3.5 gap-y-1">
            {data.map(component => {
              const detail = `${t(`components.role.${component.name}`, { defaultValue: component.role })} · ${t(`components.status.${component.status}`)} · ${probeText(t, component)}`;
              return (
                <li key={component.name}>
                  <Tooltip content={detail}>
                    <span tabIndex={0} aria-label={`${component.name}: ${detail}`} className={cx('inline-flex items-center gap-1.5 rounded-sm outline-offset-2', component.status === 'down' ? 'font-medium text-bad-text' : component.status === 'ok' ? 'text-muted' : 'text-dim')}>
                      <Dot tone={tones[component.status]} />
                      {component.name}
                    </span>
                  </Tooltip>
                </li>
              );
            })}
          </ul>
        ) : query.isError ? (
          <span className="flex items-center gap-2 text-muted">
            {t('loadFailed')}
            <Button size="sm" variant="ghost" onClick={() => void query.refetch()}>{t('retry')}</Button>
          </span>
        ) : (
          <span aria-hidden className="flex gap-3.5">
            {[64, 72, 40, 44, 84, 56].map(width => <span key={width} className="ui-skeleton h-3 rounded" style={{ width }} />)}
          </span>
        )}
      </div>
      {admin && (
        <Link to="/settings/datasources" aria-label={t('components.details')} className={cx(panelLinkQuiet, 'shrink-0')}>
          <ChevronRight size={14} aria-hidden />
        </Link>
      )}
    </section>
  );
}

const panelLinkQuiet = 'motion-fast grid size-6 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg';
