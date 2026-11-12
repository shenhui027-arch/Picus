import { useTranslation } from 'react-i18next';
import { Button, toast } from '../../ui';
import { AuthLayout } from '../login/AuthLayout';
import { PasswordForm } from './PasswordForm';

/** Shown right after sign-in while the account still uses its initial password. Skippable; `onSkip` remembers that for this tab. */
export function PasswordPrompt({ onSkip }: { onSkip: () => void }) {
  const { t } = useTranslation('auth', { keyPrefix: 'prompt' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  return (
    <AuthLayout>
      <h1 className="mb-7 text-2xl font-semibold leading-8 tracking-[-0.01em] text-white">{t('title')}</h1>
      {/* A successful change turns `initial_password` off in the cached user, which is what leaves this page. */}
      <PasswordForm
        size="lg"
        onDone={() => toast({ title: tp('updated'), tone: 'ok' })}
        secondaryAction={<Button variant="ghost" size="lg" onClick={onSkip}>{t('skip')}</Button>}
      />
    </AuthLayout>
  );
}
