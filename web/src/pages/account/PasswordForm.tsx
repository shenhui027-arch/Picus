import { useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useChangePassword } from '../../lib/session';
import { Button, Field, Input } from '../../ui';

/**
 * Current / new / confirm password. The only check made here is that the two new passwords match;
 * every other rule is the server's, and its translated message is shown as is.
 */
export function PasswordForm({ onDone, size = 'md', secondaryAction }: { onDone: () => void; size?: 'md' | 'lg'; secondaryAction?: ReactNode }) {
  const { t } = useTranslation('auth', { keyPrefix: 'password' });
  const change = useChangePassword();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [mismatch, setMismatch] = useState(false);

  function submit(event: FormEvent) {
    event.preventDefault();
    if (next !== confirm) {
      setMismatch(true);
      change.reset();
      return;
    }
    setMismatch(false);
    change.mutate(
      { current_password: current, new_password: next },
      {
        onSuccess: () => {
          setCurrent('');
          setNext('');
          setConfirm('');
          onDone();
        },
      },
    );
  }

  return (
    <form onSubmit={submit} className={size === 'lg' ? 'flex flex-col gap-4' : 'flex flex-col gap-3.5'}>
      <Field label={t('current')}>
        {control => <Input {...control} size={size} type="password" autoComplete="current-password" required value={current} onChange={event => { setCurrent(event.target.value); change.reset(); }} />}
      </Field>
      <Field label={t('new')}>
        {control => <Input {...control} size={size} type="password" autoComplete="new-password" required placeholder={t('newHint')} value={next} onChange={event => { setNext(event.target.value); setMismatch(false); change.reset(); }} />}
      </Field>
      <Field label={t('confirm')} error={mismatch ? t('mismatch') : undefined}>
        {control => (
          <Input
            {...control}
            size={size}
            type="password"
            autoComplete="new-password"
            required
            value={confirm}
            onChange={event => {
              setConfirm(event.target.value);
              setMismatch(false);
              change.reset();
            }}
          />
        )}
      </Field>
      {change.isError && <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad-text">{change.error.message}</p>}
      <div className="flex items-center gap-2">
        <Button type="submit" variant="primary" size={size} disabled={change.isPending}>{change.isPending ? t('submitting') : t('submit')}</Button>
        {secondaryAction}
      </div>
    </form>
  );
}
