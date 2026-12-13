import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { Button, FilterSelect, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Textarea } from '../../ui';
import { reviewInputsChanged } from './draft';
import { useActionOwners, type ActionItem, type Observation } from './api';

type Edit = { item: ActionItem; set: (patch: Partial<ActionItem>) => void };

function UserOwner({ item, set }: Edit) {
  const { t } = useTranslation('postmortem');
  const users = useActionOwners();
  const options = users.data?.items ?? [];
  const unavailable = item.owner_user_id && !options.some(user => user.id === item.owner_user_id);
  return (
    <>
      <Select value={String(item.owner_user_id ?? '')} onValueChange={id => {
        const user = options.find(option => option.id === Number(id));
        if (user) set({ owner_user_id: user.id, owner: user.username });
      }}>
        <SelectTrigger aria-label={t('items.owner')} aria-invalid={!item.owner_user_id} disabled={!options.length} className="h-8 w-32">
          <SelectValue placeholder={users.isPending ? t('effect.loading') : t('items.owner')} />
        </SelectTrigger>
        <SelectContent>
          {unavailable && <SelectItem disabled value={String(item.owner_user_id)}>{item.owner}</SelectItem>}
          {options.map(user => <SelectItem key={user.id} value={String(user.id)}>{user.username}</SelectItem>)}
        </SelectContent>
      </Select>
      {users.isError && <Button size="sm" onClick={() => void users.refetch()}>{t('effect.retry')}</Button>}
      {users.isSuccess && !options.length && <span className="text-xs text-muted">{t('effect.empty')}</span>}
    </>
  );
}

export function ActionOwner({ item, set }: Edit) {
  const { t } = useTranslation('postmortem');
  return (
    <div className="flex max-w-full flex-wrap items-center gap-1">
      <Select value={item.owner_kind || 'text'} onValueChange={kind => set({
        owner_kind: kind === 'text' ? '' : kind as 'user' | 'team',
        owner_user_id: undefined, owner: kind === 'user' || item.owner_kind === 'user' ? '' : item.owner,
      })}>
        <SelectTrigger aria-label={t('effect.ownerKind')} className="h-8 w-auto border-transparent bg-transparent px-2 text-xs hover:border-line-strong">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {(['text', 'user', 'team'] as const).map(kind => <SelectItem key={kind} value={kind}>{t(`effect.${kind}`)}</SelectItem>)}
        </SelectContent>
      </Select>
      {item.owner_kind === 'user' ? <UserOwner item={item} set={set} /> : (
        <Input value={item.owner} maxLength={100} aria-label={t('items.owner')}
          aria-invalid={item.owner_kind === 'team' && !item.owner.trim() || undefined}
          placeholder={t(item.owner_kind === 'team' ? 'effect.teamName' : 'items.owner')}
          onChange={event => set({ owner: event.target.value })}
          className="w-28 flex-none border-transparent bg-transparent hover:border-line-strong" />
      )}
    </div>
  );
}

type Facts = { item: ActionItem; observation?: Observation; timezone?: string };

export function ActionFacts({ item, observation, timezone, showReview = true }: Facts & { showReview?: boolean }) {
  const { t } = useTranslation('postmortem');
  const when = (at: string) => formatDateTime(at, timezone, { dateStyle: 'medium', timeStyle: 'short' });
  return (
    <div className="flex min-w-0 flex-col gap-0.5 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
      <div className="tabular-nums">
        {item.completed_at ? t('effect.completed', { when: when(item.completed_at) }) : t('effect.unknown')}
        {observation && <> · {t(observation.finished ? 'effect.finished' : 'effect.watching', {
          days: item.observation_days ?? 7, when: when(observation.ends_at),
        })}</>}
      </div>
      {observation ? (
        <div className={observation.count > 0 ? 'text-warn' : undefined}>
          {observation.count > 0 ? t('effect.clues', { count: observation.count }) : t('effect.none')}
          {observation.latest_at && <> · {t('effect.latest', { when: when(observation.latest_at) })}</>}
        </div>
      ) : item.completed_at && <div>{t('effect.noObservation')}</div>}
      {showReview && (item.effect ? (
        <div className="whitespace-pre-wrap text-fg">
          {t('effect.review')} · {t(`effect.${item.effect}`)} · {item.effect_note}
        </div>
      ) : <div>{t('effect.pending')}</div>)}
      {item.effect && item.reviewed_by && item.reviewed_at && (
        <div>{t('effect.reviewer', { name: item.reviewed_by, when: when(item.reviewed_at) })}</div>
      )}
    </div>
  );
}

export function EffectEditor({ item, set, observation, saved, timezone, confirmed, editable }: Facts & Edit & {
  saved?: ActionItem; editable: boolean; confirmed: boolean;
}) {
  const { t } = useTranslation('postmortem');
  const days = item.observation_days ?? 7;
  const justDone = editable && saved?.status !== 'done';
  const changed = reviewInputsChanged(item, saved);
  const reviewable = editable && confirmed && !changed && !!observation && !!item.completed_at;
  const modified = item.effect !== saved?.effect || item.effect_note !== saved?.effect_note;
  return (
    <div className="ms-9 flex min-w-0 basis-full flex-col gap-2 pb-2">
      {justDone || changed ? <span className="text-xs text-muted">{t(justDone ? 'effect.onSave' : 'effect.changed')}</span> : (
        <ActionFacts item={modified ? { ...item, reviewed_by: undefined } : item} observation={observation} timezone={timezone} showReview={!reviewable} />
      )}
      {editable && (justDone || item.completed_at) && (
        <div className="flex flex-wrap items-center gap-2">
          <FilterSelect label={t('effect.window')} value={String(days)}
            onChange={value => set({ observation_days: Number(value) })}
            options={[7, 14, 30].map(n => ({ value: String(n), label: t('effect.days', { count: n }) }))} />
          {reviewable && (
            <FilterSelect label={t('effect.review')} value={item.effect || ''}
              onChange={value => set({ effect: value as ActionItem['effect'], effect_note: value ? item.effect_note : '' })}
              options={(['', 'effective', 'ineffective', 'inconclusive'] as const).map(value => ({
                value, label: value ? t(`effect.${value}`) : t('effect.pending'),
              }))} />
          )}
        </div>
      )}
      {reviewable && item.effect && (
        <Textarea aria-label={t('effect.note')} placeholder={t('effect.missingNote')} rows={1}
          required aria-invalid={!item.effect_note?.trim()} value={item.effect_note ?? ''} maxLength={500}
          onChange={event => set({ effect_note: event.target.value })}
          className="ui-reveal min-h-8 resize-y text-[13px] [field-sizing:content]" />
      )}
    </div>
  );
}
