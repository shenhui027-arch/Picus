import { BellOff, Plus } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Button, buttonClass, ConfirmDialog, EmptyState, StatusPill, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { isLive, useExpireSilence, useSilences, type Matcher, type Silence } from './api';
import { SilenceDialog } from './SilenceDialog';

const statusTone: Record<Silence['status'], Tone> = { active: 'accent', pending: 'info', expired: 'neutral' };
const wide = 'max-md:hidden';

/** One condition as people read it: `host = web-01`, `severity ≠ info`, a regex one with its operator. */
export function MatcherChip({ matcher }: { matcher: Matcher }) {
  const op = matcher.is_regex ? (matcher.is_equal ? '=~' : '!~') : matcher.is_equal ? '=' : '≠';
  return (
    <span className="max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-[11.5px] leading-5 text-code-fg" title={`${matcher.name} ${op} ${matcher.value}`}>
      {matcher.name}<span className={cx('px-0.5', matcher.is_equal ? 'text-dim' : 'text-warn')}>{op}</span>{matcher.value}
    </span>
  );
}

/** The silences Alertmanager keeps: the ones in force or due first, ended ones on their own tab. */
export function SilencesView() {
  const { t } = useTranslation('silences');
  const me = useMe();
  const timezone = useTimezone();
  const list = useSilences();
  const expire = useExpireSilence();
  const [show, setShow] = useState<'live' | 'expired'>('live');
  const [creating, setCreating] = useState(false);
  const [ending, setEnding] = useState<Silence | null>(null);
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';

  if (list.isPending) {
    return (
      <div role="status" aria-label={t('list.loading')} className="flex flex-col gap-3 px-4 py-4">
        {[0, 1, 2].map(line => <div key={line} className="ui-skeleton h-5 rounded-md" />)}
      </div>
    );
  }
  if (list.isError) {
    return <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void list.refetch()}>{t('list.retry')}</Button>}>{list.error.message}</EmptyState>;
  }
  if (!list.data.configured) {
    return (
      <EmptyState title={t('notConfigured.title')} action={me.data?.role === 'admin' && <Link to="/settings/datasources" className={buttonClass({ size: 'sm' })}>{t('notConfigured.action')}</Link>}>
        {t('notConfigured.body')}
      </EmptyState>
    );
  }

  const live = list.data.silences.filter(isLive);
  const expired = list.data.silences.filter(silence => !isLive(silence));
  const rows = show === 'live' ? live : expired;
  const forbidden = canOperate ? null : t('forbidden');

  return (
    <>
      <div className="flex flex-wrap items-center gap-3 border-b border-panel-2 px-4 py-2.5">
        <ToggleChips
          single aria-label={t('list.show')} value={[show]} onChange={([value]) => setShow(value)}
          options={[
            { value: 'live', label: <>{t('list.live')}<span className="tabular-nums text-dim">{live.length}</span></> },
            { value: 'expired', label: <>{t('list.expired')}<span className="tabular-nums text-dim">{expired.length}</span></> },
          ]}
        />
        <span className="flex-1" />
        <Tooltip content={forbidden ?? t('list.createHint')}>
          <span tabIndex={forbidden ? 0 : -1} className="inline-flex rounded-lg">
            <Button size="sm" variant="primary" disabled={!!forbidden} onClick={() => setCreating(true)}><Plus size={14} aria-hidden />{t('list.create')}</Button>
          </span>
        </Tooltip>
      </div>

      {rows.length === 0 ? (
        <div className="flex flex-col items-center gap-2 px-4 py-12 text-center">
          <BellOff size={22} aria-hidden className="text-dim" />
          <p className="text-sm font-medium">{show === 'live' ? t('list.emptyLive') : t('list.emptyExpired')}</p>
          {show === 'live' && <p className="max-w-[420px] text-[13px] leading-5 text-muted">{t('list.emptyLiveHint')}</p>}
        </div>
      ) : (
        <Table className="md:min-w-[760px]">
          <THead>
            <Tr>
              <Th>{t('list.columns.conditions')}</Th>
              <Th className={wide}>{t('list.columns.status')}</Th>
              <Th className={wide}>{t('list.columns.time')}</Th>
              <Th className={wide}>{t('list.columns.comment')}</Th>
              <Th className="w-0" />
            </Tr>
          </THead>
          <TBody>
            {rows.map(silence => {
              const until = silence.status === 'pending'
                ? t('list.startsIn', { at: formatDateTime(silence.starts_at, timezone, { dateStyle: 'short', timeStyle: 'short' }) })
                : silence.status === 'active' ? t('list.endsAt', { at: formatDateTime(silence.ends_at, timezone, { dateStyle: 'short', timeStyle: 'short' }) })
                  : t('list.endedAt', { at: formatDateTime(silence.ends_at, timezone, { dateStyle: 'short', timeStyle: 'short' }) });
              return (
                <Tr key={silence.id} className="motion-fast transition-colors hover:bg-panel-2">
                  <Td className="max-md:pr-2">
                    <span className="flex flex-wrap gap-1">{silence.matchers.map(m => <MatcherChip key={`${m.name}:${m.value}:${m.is_equal}:${m.is_regex}`} matcher={m} />)}</span>
                    <span className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted md:hidden">
                      <StatusPill tone={statusTone[silence.status]}>{t(`status.${silence.status}`)}</StatusPill>
                      <span>{until}</span>
                    </span>
                    <span className="mt-0.5 block truncate text-xs text-muted md:hidden">{silence.comment}</span>
                  </Td>
                  <Td className={cx(wide, 'whitespace-nowrap')}><StatusPill tone={statusTone[silence.status]}>{t(`status.${silence.status}`)}</StatusPill></Td>
                  <Td className={cx(wide, 'whitespace-nowrap text-muted tabular-nums')}>{until}</Td>
                  <Td className={cx(wide, 'max-w-[320px]')}>
                    <span className="block truncate" title={silence.comment}>{silence.comment}</span>
                    <span className="block text-xs text-dim">{silence.created_by}</span>
                  </Td>
                  <Td className="whitespace-nowrap text-right">
                    {isLive(silence) && (
                      <Tooltip content={forbidden ?? t('list.endHint')}>
                        <span tabIndex={forbidden ? 0 : -1} className="inline-flex rounded-lg">
                          <Button size="sm" variant="ghost" disabled={!!forbidden} onClick={() => setEnding(silence)}>{t('list.end')}</Button>
                        </span>
                      </Tooltip>
                    )}
                  </Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
      )}

      <SilenceDialog open={creating} onOpenChange={setCreating} />
      <ConfirmDialog
        open={ending !== null} onOpenChange={open => { if (!open) { setEnding(null); expire.reset(); } }}
        title={t('end.title')} confirm={t('end.confirm')} pending={expire.isPending}
        error={expire.isError ? expire.error.message : undefined}
        onConfirm={() => ending && expire.mutate(ending.id, { onSuccess: () => setEnding(null) })}
      >
        {ending && (
          <span className="flex flex-col gap-2">
            <span>{t('end.body')}</span>
            <span className="flex flex-wrap gap-1">{ending.matchers.map(m => <MatcherChip key={`${m.name}:${m.value}`} matcher={m} />)}</span>
          </span>
        )}
      </ConfirmDialog>
    </>
  );
}
