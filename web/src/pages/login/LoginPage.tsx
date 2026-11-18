import { useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useLogin, usePublicInfo } from '../../lib/session';
import { Button, Field, Input } from '../../ui';
import { AuthLayout } from './AuthLayout';

export function LoginPage() {
  const { t } = useTranslation('auth', { keyPrefix: 'login' });
  const login = useLogin();
  const info = usePublicInfo();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const form = useRef<HTMLFormElement>(null);
  const passwordField = useRef<HTMLInputElement>(null);

  function submit(event: FormEvent) {
    event.preventDefault();
    login.mutate({ username: username.trim(), password }, {
      // Refused: shake again (the class has to leave and come back for the animation to replay) and
      // put the cursor where the retry starts.
      onError: () => {
        form.current?.classList.remove('ui-shake');
        void form.current?.offsetWidth;
        form.current?.classList.add('ui-shake');
        passwordField.current?.focus();
      },
    });
  }

  return (
    <AuthLayout>
      <h1 className="text-2xl font-semibold leading-8 tracking-[-0.01em] text-white">{t('title')}</h1>
      {/* Which installation this is: people who run several sites check it before typing a password. */}
      {info.data?.site.name && <p className="mt-1 text-[13px] leading-5 text-muted">{info.data.site.name}</p>}
      <form ref={form} onSubmit={submit} className="mt-7 flex flex-col gap-4">
        <Field label={t('username')}>
          {control => <Input {...control} size="lg" autoComplete="username" autoFocus required value={username} onChange={event => setUsername(event.target.value)} />}
        </Field>
        <Field label={t('password')}>
          {control => <Input {...control} ref={passwordField} size="lg" type="password" autoComplete="current-password" required value={password} onChange={event => setPassword(event.target.value)} />}
        </Field>
        {login.error && <p role="alert" className="ui-reveal rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] leading-5 text-bad-text">{login.error.message}</p>}
        <Button type="submit" variant="primary" size="lg" disabled={login.isPending} className="mt-1 w-full">
          {login.isPending ? t('submitting') : t('submit')}
        </Button>
      </form>
    </AuthLayout>
  );
}
