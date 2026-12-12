import { ArrowRight, Eye, EyeOff } from 'lucide-react';
import { useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useLogin, usePublicInfo } from '../../lib/session';
import { Button, Field, IconButton, Input } from '../../ui';
import { AuthLayout } from './AuthLayout';

export function LoginPage() {
  const { t } = useTranslation('auth', { keyPrefix: 'login' });
  const login = useLogin();
  const info = usePublicInfo();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [visible, setVisible] = useState(false);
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
        setVisible(false);
        passwordField.current?.focus();
      },
    });
  }

  return (
    <AuthLayout>
      <h1>{t('title')}</h1>
      {/* Which installation this is: people who run several sites check it before typing a password. */}
      {info.data?.site.name && <p className="signin-site">{info.data.site.name}</p>}
      <form ref={form} onSubmit={submit} className="signin-form">
        <Field label={t('username')}>
          {control => <Input {...control} size="lg" name="username" autoComplete="username" autoFocus required value={username} onChange={event => setUsername(event.target.value)} />}
        </Field>
        <Field label={t('password')}>
          {control => (
            <div className="signin-secret">
              <Input {...control} ref={passwordField} name="password" size="lg" type={visible ? 'text' : 'password'}
                autoComplete="current-password" required value={password} onChange={event => setPassword(event.target.value)} />
              <IconButton label={t(visible ? 'hidePassword' : 'showPassword')}
                onClick={() => setVisible(!visible)} onMouseDown={event => event.preventDefault()}>
                {visible ? <EyeOff size={17} aria-hidden /> : <Eye size={17} aria-hidden />}
              </IconButton>
            </div>
          )}
        </Field>
        {login.error && <p role="alert" className="ui-reveal rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] leading-5 text-bad-text">{login.error.message}</p>}
        <Button type="submit" variant="primary" size="lg" loading={login.isPending} className="mt-1 w-full">
          {login.isPending ? t('submitting') : <>{t('submit')}<ArrowRight size={16} aria-hidden /></>}
        </Button>
      </form>
    </AuthLayout>
  );
}
