import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { formatDateTime, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, ConfirmDialog, EmptyState, Input, Monogram, Panel, SkeletonRows, Spinner, toast, Tooltip, useArrivals } from '../../ui';
import { useBind, useLookupCode, useMyBindings, useUnbind, type Binding, type BindingCandidate } from './api';

const codeLength = 8;
const clean = (value: string) => value.replace(/\s+/g, '').toUpperCase().slice(0, codeLength);

/** Account → bind IM: the chat accounts that act as this user, and the way to add one with the code the bot gives. */
export function BindPanel() {
  const { t } = useTranslation('imbot');
  const timezone = useTimezone();
  const mine = useMyBindings();
  const lookup = useLookupCode();
  const bind = useBind();
  const unbind = useUnbind();
  const [params, setParams] = useSearchParams();
  const [code, setCode] = useState('');
  const [candidate, setCandidate] = useState<BindingCandidate | null>(null);
  const [error, setError] = useState('');
  const [removing, setRemoving] = useState<Binding | null>(null);
  // The dialog keeps its subject while it closes, so its text does not vanish mid-animation.
  const [subject, setSubject] = useState<Binding | null>(null);
  const field = useRef<HTMLDivElement>(null);
  const autoLooked = useRef(false);
  const items = mine.data?.items ?? [];
  // The code stays put while it is being looked up or bound, so the account shown is the one the code binds.
  const busy = lookup.isPending || bind.isPending;
  const isNew = useArrivals(items.map(item => item.id));

  const fail = (message: string) => {
    setError(message);
    setCandidate(null);
    // The class has to leave and come back for the animation to replay.
    field.current?.classList.remove('ui-shake');
    void field.current?.offsetWidth;
    field.current?.classList.add('ui-shake');
  };

  const find = (value: string) => {
    setError('');
    lookup.mutate(value, { onSuccess: setCandidate, onError: failure => fail(failure.message) });
  };

  // The bot's link carries the code: fill it in and look it up at once, then take it off the address.
  useEffect(() => {
    const wanted = params.get('bind');
    if (!wanted || autoLooked.current) return;
    autoLooked.current = true;
    const value = clean(wanted);
    setCode(value);
    setParams(previous => { previous.delete('bind'); return previous; }, { replace: true });
    if (value.length === codeLength) find(value);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const edit = (value: string) => {
    setCode(clean(value));
    setCandidate(null);
    setError('');
  };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (code.length === codeLength && !busy) find(code);
  };

  const confirm = () =>
    bind.mutate(code, {
      onSuccess: () => {
        setCode('');
        setCandidate(null);
        toast({ title: t('bind.done'), tone: 'ok' });
      },
      onError: failure => fail(failure.message),
    });

  const remove = () =>
    removing && unbind.mutate(removing.id, {
      onSuccess: () => { setRemoving(null); toast({ title: t('bind.removed'), tone: 'ok' }); },
      onError: failure => toast({ title: failure.message, tone: 'bad' }),
    });

  return (
    <Panel title={t('bind.title')}>
      {mine.isError && !mine.data ? (
        <EmptyState compact tone="bad" title={t('bind.failed')} action={<Button size="sm" onClick={() => void mine.refetch()}>{t('retry')}</Button>}>{mine.error.message}</EmptyState>
      ) : mine.isPending ? (
        <SkeletonRows rows={2} label={t('bind.loading')} />
      ) : items.length === 0 ? null : (
        <ul className="flex flex-col">
          {items.map(item => (
            <li key={item.id} className={`flex h-11 items-center gap-3 border-b border-panel-2 px-4 ${isNew(item.id) ? 'ui-reveal' : ''}`}>
              <Monogram name={t(`platform.${item.platform}`)} size="sm" />
              <span className="min-w-0 flex-1 truncate text-[13px]">
                <span className="font-medium">{t(`platform.${item.platform}`)}</span>
                {item.im_name && <span className="text-muted"> · {item.im_name}</span>}
              </span>
              <Tooltip content={formatDateTime(item.created_at, timezone)}>
                <span tabIndex={0} className="shrink-0 whitespace-nowrap rounded-sm text-xs text-dim">{formatRecent(item.created_at, timezone)}</span>
              </Tooltip>
              <Button size="sm" variant="ghost" onClick={() => { setSubject(item); setRemoving(item); }}>{t('bind.remove')}</Button>
            </li>
          ))}
        </ul>
      )}

      {(!mine.isError || !!mine.data) && (
        <form onSubmit={submit} className="flex flex-col gap-3 px-[var(--panel-gutter)] py-3.5">
          {mine.data && items.length === 0 && <p className="text-[13px] leading-5 text-muted">{t('bind.empty')}</p>}
          <div className="flex flex-wrap items-center gap-2">
            <div ref={field} className="min-w-0 flex-1 sm:max-w-48">
              <Input
                aria-label={t('bind.code')}
                aria-invalid={error ? true : undefined}
                value={code}
                readOnly={busy}
                onChange={event => edit(event.target.value)}
                maxLength={codeLength}
                placeholder={t('bind.codePlaceholder')}
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                className="w-full font-mono tracking-[0.18em] placeholder:font-sans placeholder:tracking-normal"
              />
            </div>
            <Button type="submit" disabled={code.length !== codeLength || busy}>
              {lookup.isPending && <Spinner />}
              {t('bind.lookup')}
            </Button>
          </div>
          <div role="status" className="empty:hidden">
            {error && <p className="ui-reveal text-[13px] leading-5 text-bad">{error}</p>}
            {candidate && (
              <div className="ui-reveal flex flex-col gap-3 rounded-lg border border-line-strong bg-bg px-3.5 py-3">
                <div className="flex flex-col gap-0.5">
                  <span className="text-[13px] font-semibold">{t(`platform.${candidate.platform}`)} · {candidate.im_name}</span>
                  <span className="text-xs leading-5 text-muted">{t('bind.effect')}</span>
                </div>
                <div className="flex gap-2">
                  <Button type="button" variant="primary" size="sm" disabled={bind.isPending} onClick={confirm}>
                    {bind.isPending && <Spinner />}
                    {t('bind.confirm')}
                  </Button>
                  <Button type="button" size="sm" disabled={bind.isPending} onClick={() => setCandidate(null)}>{t('bind.cancel')}</Button>
                </div>
              </div>
            )}
          </div>
        </form>
      )}

      <ConfirmDialog
        open={removing !== null}
        onOpenChange={next => { if (!next) setRemoving(null); }}
        title={subject ? t('bind.removeTitle', { platform: t(`platform.${subject.platform}`), name: subject.im_name }) : ''}
        confirm={t('bind.remove')}
        pending={unbind.isPending}
        onConfirm={remove}
      >
        {t('bind.removeBody')}
      </ConfirmDialog>
    </Panel>
  );
}
