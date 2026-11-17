import { useTranslation } from 'react-i18next';
import { useLogout } from '../../lib/session';
import { Button, toast } from '../../ui';
import { AuthLayout } from '../login/AuthLayout';
import { PasswordForm } from './PasswordForm';

/**
 * Shown right after sign-in while the account still uses its initial password. The factory password
 * can be skipped (`onSkip` remembers that for this tab); a password an administrator set is `required`:
 * the server refuses everything else until it is changed, so the only other way out is signing out.
 */
export function PasswordPrompt({ onSkip, required = false }: { onSkip?: () => void; required?: boolean }) {
  const { t } = useTranslation('auth', { keyPrefix: 'prompt' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  const { t: tc } = useTranslation();
  const logout = useLogout();
  return (
    <AuthLayout>
      <h1 className="mb-7 text-2xl font-semibold leading-8 tracking-[-0.01em] text-white">{t(required ? 'requiredTitle' : 'title')}</h1>
      {/* A successful change turns both flags off in the cached user, which is what leaves this page. */}
      <PasswordForm
        size="lg"
        onDone={() => toast({ title: tp('updated'), tone: 'ok' })}
        secondaryAction={
          required ? (
            <Button variant="ghost" size="lg" disabled={logout.isPending} onClick={() => logout.mutate()}>{tc('logout')}</Button>
          ) : (
            onSkip && <Button variant="ghost" size="lg" onClick={onSkip}>{t('skip')}</Button>
          )
        }
      />
    </AuthLayout>
  );
}
