import { LogOut } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { useLogout } from '../../lib/session';
import { Button, toast } from '../../ui';
import { AuthLayout } from '../login/AuthLayout';
import { PasswordForm } from './PasswordForm';

/**
 * Shown right after sign-in while the account still uses its initial password. The factory password
 * can be skipped (`onSkip` remembers that for this tab); a password an administrator set is `required`:
 * the server refuses everything else until it is changed. Either way, signing out returns to the
 * login page so the user can switch accounts.
 */
export function PasswordPrompt({ onSkip, required = false }: { onSkip?: () => void; required?: boolean }) {
  const { t } = useTranslation('auth', { keyPrefix: 'prompt' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  const navigate = useNavigate();
  const logout = useLogout();

  function handleBackToLogin() {
    void logout.mutateAsync().then(
      () => {
        void navigate('/login', { replace: true });
      },
      () => undefined,
    );
  }

  return (
    <AuthLayout>
      <h1 className="mb-7 text-2xl font-semibold leading-8 tracking-[-0.01em] text-fg">{t(required ? 'requiredTitle' : 'title')}</h1>
      {/* A successful change turns both flags off in the cached user, which is what leaves this page. */}
      <PasswordForm
        size="lg"
        onDone={() => toast({ title: tp('updated'), tone: 'ok' })}
        secondaryAction={
          !required && onSkip ? (
            <Button variant="ghost" size="lg" disabled={logout.isPending} onClick={onSkip}>{t('skip')}</Button>
          ) : undefined
        }
      />
      <div className="mt-6 border-t border-line pt-4">
        <Button
          variant="ghost"
          size="sm"
          loading={logout.isPending}
          className={logout.isPending ? '-ml-2.5' : '-ml-2.5 text-muted hover:text-fg'}
          onClick={handleBackToLogin}
        >
          <LogOut size={15} aria-hidden />
          <span>{t('backToLogin')}</span>
        </Button>
        {logout.isError && <p role="alert" className="ui-reveal mt-2 text-[13px] leading-5 text-bad-text">{logout.error.message}</p>}
      </div>
    </AuthLayout>
  );
}
